import AVFAudio
import CallKit
import HandoffKit
import Observation
import os
import Synchronization
import UIKit

private extension AVAudioSessionRouteDescription {
    // Log port types only. Port names and UIDs can identify the owner or device.
    var outputTypes: String { outputs.map(\.portType.rawValue).joined(separator: ",") }
    var inputTypes: String { inputs.map(\.portType.rawValue).joined(separator: ",") }

    var callOutput: SpeakerRoute.Output {
        guard outputs.count == 1 else { return .accessory }
        switch outputs[0].portType {
        case .builtInSpeaker: return .speaker
        case .builtInReceiver: return .receiver
        default: return .accessory
        }
    }
}

private extension AVAudioSession {
    // While the sound comes from the iPhone itself, a connected headset or car
    // is only listed among the inputs.
    var hasAccessory: Bool {
        currentRoute.outputs.contains { ![.builtInSpeaker, .builtInReceiver].contains($0.portType) }
            || (availableInputs ?? []).contains { $0.portType != .builtInMic }
    }
}

private extension AVAudioFormat {
    var available: Bool { channelCount > 0 && sampleRate.isFinite && sampleRate > 0 }
    var channelRate: String { "\(channelCount)ch@\(sampleRate)Hz" }
}

// Resample each 20 ms packet before queuing it. The render callback only copies
// samples and carries the remainder across hardware buffers of arbitrary size.
private nonisolated final class Playout: Sendable {
    private let jitter: JitterBuffer
    private let decoder: FrameDecoder
    private let remainder = Mutex(Data())

    init(rate: Double) {
        decoder = FrameDecoder(output: rate)
        jitter = JitterBuffer(silence: Data(count: Int(rate / 50) * MemoryLayout<Float>.size))
    }

    func receive(_ packet: Data) {
        let output = decoder.samples(packet)
        if !output.isEmpty { jitter.push(output.withUnsafeBytes { Data($0) }) }
    }

    var render: AVAudioSourceNodeRenderBlock {
        { [self] _, _, count, buffers in
            let mono = buffers.pointee.mBuffers
            let size = Int(count) * MemoryLayout<Float>.size
            guard let address = mono.mData, size <= mono.mDataByteSize else { return kAudio_ParamError }
            remainder.withLock { bytes in
                var offset = 0
                while offset < size {
                    if bytes.isEmpty { bytes = jitter.pull() }
                    let n = min(size - offset, bytes.count)
                    bytes.withUnsafeBytes { address.advanced(by: offset).copyMemory(from: $0.baseAddress!, byteCount: n) }
                    offset += n
                    bytes = bytes.dropFirst(n)
                }
            }
            return noErr
        }
    }
}

// Construct both callbacks outside MainActor. Each tap owns its own converter
// and bounded stream, so muting drops any partial packet and queued samples.
private nonisolated final class Capture: Sendable {
    private static let log = Logger(subsystem: Bundle.main.bundleIdentifier ?? "app.phonehandoff.ios", category: "audio")

    let encoder: FrameEncoder
    let packets = AsyncStream<Data>.makeStream(bufferingPolicy: .bufferingNewest(AudioLink.backlog))
    private let largest = Mutex<AVAudioFrameCount>(0)

    init(rate: Double, call: PCM.Rate) { encoder = FrameEncoder(input: rate, rate: call) }

    func install(on input: AVAudioInputNode, format: AVAudioFormat) {
        // 100 ms is the least a tap can be asked for. With a headset it may still give more.
        input.installTap(onBus: 0, bufferSize: AVAudioFrameCount(format.sampleRate / 10), format: format) { [self] buffer, _ in
            consume(buffer)
        }
    }

    func consume(_ buffer: AVAudioPCMBuffer) {
        let count = buffer.frameLength
        let larger = largest.withLock { largest in
            defer { largest = max(largest, count) }
            return count > largest
        }
        if larger { Self.log.notice("microphone buffer frames=\(count) rate=\(buffer.format.sampleRate)") }
        for frame in encoder.frames(PCM.microphoneChannel(buffer)) { packets.continuation.yield(frame) }
    }
}

@MainActor @Observable final class VoiceEngine: CallAudio {
    private static let log = Logger(subsystem: Bundle.main.bundleIdentifier ?? "app.phonehandoff.ios", category: "audio")

    // The UI walk uses the simulated gateway and real AudioLink without opening
    // the Mac's audio devices. Normal simulator launches still exercise audio.
    static var simulatedIO: Bool {
        #if DEBUG && targetEnvironment(simulator)
        ProcessInfo.processInfo.environment["HANDOFF_CALL_WALK"] == "1"
        #else
        false
        #endif
    }

    static func requestMicrophone() async -> Bool {
        if simulatedIO { return true }
        return await AVAudioApplication.requestRecordPermission()
    }

    private let api: API
    private(set) var link: AudioLink?
    private(set) var failure: String?
    private let io = VoiceIO()
    // The link's reason waits like its trouble does: a call ending at home refuses the retry.
    var audioNotice: String? { (link?.showsTrouble == true ? link?.notice : nil) ?? io.failure }
    private var route = SpeakerRoute()
    var speaker: Bool { route.speaker }
    /// Whether there is a headset, car or other device to choose besides the iPhone.
    private(set) var hasAccessory = false
    private(set) var output = SpeakerRoute.Output.receiver
    private var scope: CallScope?
    let queueSuggestion = QueueSuggestion()
    private(set) var connectedScope: CallScope?
    var expectsMedia = false {
        didSet { link?.expectsMedia = expectsMedia }
    }

    func toggleSpeaker() {
        if Self.simulatedIO {
            route.observe(speaker ? .receiver : .speaker)
            return
        }
        let current = AVAudioSession.sharedInstance().currentRoute
        let ready = engine?.isRunning == true && !interrupted
        Self.log.notice("toggleSpeaker selected=\(self.speaker) before=\(current.outputTypes, privacy: .public) ready=\(ready)")
        guard ready else { return }
        guard current.callOutput != .accessory else {
            updateRoute(current, change: .external)
            return
        }
        // A second tap on a lit button releases the override even if iOS has
        // already fallen back to the receiver since our last observation.
        let enable = route.beginToggle()
        route.observe(current.callOutput)
        applySpeaker(enable, retry: false)
    }

    private func applySpeaker(_ enabled: Bool, retry: Bool) {
        let session = AVAudioSession.sharedInstance()
        do {
            try session.overrideOutputAudioPort(enabled ? .speaker : .none)
            failure = nil
            let current = session.currentRoute
            Self.log.notice("override speaker=\(enabled) retry=\(retry) success output=\(current.outputTypes, privacy: .public)")
            updateRoute(current)
        } catch {
            route.cancelRequest()
            failure = "切换免提失败，请再试一次"
            Self.log.error("override speaker=\(enabled) retry=\(retry) failed code=\((error as NSError).code)")
            updateRoute()
        }
    }

    func bind(_ scope: CallScope) { self.scope = scope }

    func restoreListening() {
        guard link != nil, !invalidated, !Self.simulatedIO else { return }
        microphone = .listening
        do { try prepareAppCall() }
        catch { failure = operationErrorText(error) ?? Self.audioFailed }
    }

    private static let audioFailed = "声音没能打开，请检查麦克风和耳机"
    // A carrier call that is still dialing can't be held, so it keeps the
    // phone audio from CallKit and from our own session alike.
    @ObservationIgnored private let phoneCalls = CXCallObserver()

    // One engine per AudioLink. A stopped graph still owns its I/O unit.
    // A rapid new call must wait if AVFAudio still holds the previous engine.
    private static weak var lastEngine: AVAudioEngine?
    @ObservationIgnored private var engine: AVAudioEngine?
    private var engineID: Int { engine.map { ObjectIdentifier($0).hashValue } ?? 0 }
    @ObservationIgnored private var source: AVAudioSourceNode?
    @ObservationIgnored private var tones: AVAudioPlayerNode?
    @ObservationIgnored private var replayPlayer: AVAudioPlayerNode?
    @ObservationIgnored private var replayID = UUID()
    private(set) var replayPlaying = false
    @ObservationIgnored private var playout: Playout?
    @ObservationIgnored private var capture: Capture?
    // We speak at the rate the gateway last spoke to us.
    @ObservationIgnored private var callRate = PCM.Rate.narrow
    @ObservationIgnored private var sender: Task<Void, Never>?
    @ObservationIgnored private var routeCheck: Task<Void, Never>?
    @ObservationIgnored private var audioWatchdog: Task<Void, Never>?
    @ObservationIgnored private var observers: [NSObjectProtocol] = []
    private enum Microphone { case listening, muted, enabled }
    @ObservationIgnored private var microphone = Microphone.listening
    private var interrupted: Bool { io.interrupted }
    @ObservationIgnored private var appSessionActive = false
    @ObservationIgnored private var systemSessionActive = false
    @ObservationIgnored private var invalidated = false

    init(api: API) { self.api = api }

    func invalidate() {
        invalidated = true
        stop()
    }

    func start(cardID: String, mic: Bool) async throws {
        try await start(cardID: cardID, mic: mic, initiallyMuted: false)
    }

    func startMuted(cardID: String) async throws {
        try await start(cardID: cardID, mic: true, initiallyMuted: true)
    }

    private func start(cardID: String, mic: Bool, initiallyMuted: Bool) async throws {
        guard !invalidated else { throw CancellationError() }
        let keepSystem = systemSessionActive && !appSessionActive
        if link != nil { stop() }
        if keepSystem { systemSessionActive = true }
        try Task.checkCancellation()
        microphone = mic ? (initiallyMuted ? .muted : .enabled) : .listening
        guard let scope else { throw APIError.badData }
        let link = AudioLink(connect: AudioLink.live(api: api, cardID: cardID, call: scope), watchNetwork: true)
        self.link = link
        connectedScope = scope
        link.expectsMedia = expectsMedia
        if !Self.simulatedIO {
            if !mic { try prepareAppCall() }
            observeAudio()
        }
        io.start(link: link, onFrame: { [weak self] packet in
            // AudioLink delivers frames on MainActor.
            MainActor.assumeIsolated { self?.received(packet) }
        }) { [weak self] processing in
            guard let self else { return }
            let wantsVP = self.microphone != .listening && processing
            do {
                if self.appSessionActive { try AVAudioSession.sharedInstance().setActive(true) }
                try self.startEngine(processing: wantsVP)
            } catch {
                Self.log.error("engine open failed code=\((error as NSError).code) id=\(self.engineID) requestedVP=\(wantsVP)")
                self.stopGraph(rebuilding: true)
                throw error
            }
        }
        if keepSystem && !Self.simulatedIO {
            io.activate()
        }
        if mic && !appSessionActive && !Self.simulatedIO {
            // Safety net: if CallKit transiently deactivated during a hold/swap and did not
            // emit a fresh didActivate after the resumed call's WebSocket opened, reactivate
            // audio so the call can never sit silent with an open socket.
            scheduleAudioWatchdog(for: link)
        }
    }

    private func scheduleAudioWatchdog(for link: AudioLink) {
        audioWatchdog?.cancel()
        audioWatchdog = Task { [weak self, weak link] in
            do { try await Task.sleep(for: .milliseconds(800)) } catch { return }
            guard !Task.isCancelled, let self, let link, self.link === link,
                  self.source == nil, !self.interrupted, !self.invalidated,
                  !self.appSessionActive, self.microphone != .listening else { return }
            Self.log.notice("system audio still inactive 800ms after link start/deactivate; reactivating session")
            do {
                try self.configureSession()
                try AVAudioSession.sharedInstance().setActive(true)
            } catch {
                Self.log.error("watchdog session reactivate failed code=\((error as NSError).code)")
            }
            self.systemSessionActive = true
            self.io.activate()
        }
    }

    private func received(_ packet: Data) {
        if let rate = PCM.Rate(frame: packet), rate != callRate {
            Self.log.notice("call audio rate=\(rate.hertz)")
            callRate = rate
            capture?.encoder.use(rate)
        }
        playout?.receive(packet)
        queueSuggestion.receive(packet)
    }

    private func configureSession() throws {
        let session = AVAudioSession.sharedInstance()
        try session.setCategory(.playAndRecord, mode: .voiceChat, options: [.allowBluetoothHFP])
        // Off by default while a microphone is in use, which would silence the
        // vibration that says a person answered the queue.
        try? session.setAllowHapticsAndSystemSoundsDuringRecording(true)
    }

    private func endAppSession() {
        guard appSessionActive else { return }
        io.deactivate()
        stopGraph()
        appSessionActive = false
        try? AVAudioSession.sharedInstance().setActive(false, options: .notifyOthersOnDeactivation)
    }

    // Listening and calls without CallKit own their session. A takeover can
    // reuse the listening graph or rebuild it if CallKit already released it.
    // Only gateway confirmation enables the microphone.
    func prepareAppCall() throws {
        guard !invalidated else { throw CancellationError() }
        guard !Self.simulatedIO else { return }
        do {
            if !appSessionActive {
                try configureSession()
                try AVAudioSession.sharedInstance().setActive(true)
                appSessionActive = true
            }
            io.activate()
        } catch {
            let code = (error as NSError).code
            endAppSession()
            let busy = code == AVAudioSession.ErrorCode.insufficientPriority.rawValue
                || phoneCalls.calls.contains { !$0.hasEnded }
            Self.log.error("app session failed code=\(code) phoneBusy=\(busy)")
            throw APIError.rejected(busy ? "手机正在打电话，挂断后才能用 App 通话" : Self.audioFailed)
        }
    }

    func prepareSystemCall() throws {
        failure = nil
        guard !Self.simulatedIO else { return }
        if systemSessionActive && !appSessionActive { return }
        endAppSession()
        try configureSession()
    }

    func didActivate() {
        audioWatchdog?.cancel()
        audioWatchdog = nil
        guard !invalidated, !Self.simulatedIO, !appSessionActive else { return }
        Self.log.notice("CallKit didActivate")
        systemSessionActive = true
        io.activate()
    }

    func ensureSystemActive() {
        audioWatchdog?.cancel()
        audioWatchdog = nil
        guard !invalidated, !Self.simulatedIO, !appSessionActive else { return }
        systemSessionActive = true
        io.activate()
    }

    func didDeactivate() {
        Self.log.notice("CallKit didDeactivate hasLink=\(self.link != nil) mic=\(self.microphone == .enabled)")
        audioWatchdog?.cancel()
        audioWatchdog = nil
        systemSessionActive = false
        guard !appSessionActive else { return }
        io.deactivate()
        stopGraph()
        if let link, microphone != .listening, !invalidated, !Self.simulatedIO {
            scheduleAudioWatchdog(for: link)
        }
    }

    private func callEngine() throws -> AVAudioEngine {
        if let engine { return engine }
        guard Self.lastEngine == nil else {
            Self.log.error("engine waiting for previous call to release I/O")
            throw APIError.badData
        }
        let audio = AVAudioEngine()
        engine = audio
        Self.lastEngine = audio
        return audio
    }

    private func startEngine(processing: Bool) throws {
        defer { link?.heldUp() }
        audioWatchdog?.cancel()
        audioWatchdog = nil
        let audio = try callEngine()
        let id = ObjectIdentifier(audio).hashValue
        Self.log.notice("engine open appSession=\(self.appSessionActive) processing=\(processing) id=\(id)")
        // Only change I/O modes on a stopped engine. A route restart usually
        // needs no change at all. Listening never touches the input node.
        if microphone != .listening && audio.inputNode.isVoiceProcessingEnabled != processing {
            try audio.inputNode.setVoiceProcessingEnabled(processing)
        }
        let hardware = audio.outputNode.outputFormat(forBus: 0)
        let output = audio.outputNode.inputFormat(forBus: 0)
        guard audio.outputNode.isVoiceProcessingEnabled == processing,
              hardware.available, output.available, output.sampleRate >= PCM.Rate.narrow.hertz,
              let format = AVAudioFormat(standardFormatWithSampleRate: output.sampleRate, channels: 1)
        else {
            let formats = "hardware=\(hardware.channelRate) outputIn=\(output.channelRate)"
            Self.log.error("engine invalid output id=\(id) processing=\(audio.outputNode.isVoiceProcessingEnabled) \(formats, privacy: .public)")
            throw APIError.badData
        }
        let playout = Playout(rate: format.sampleRate)
        let source = AVAudioSourceNode(format: format, renderBlock: playout.render)
        let tones = AVAudioPlayerNode()
        let replay = AVAudioPlayerNode()
        // Leave mainMixer -> output implicit so AVFAudio tracks the new route
        // on start. Only the upstream mono nodes and converters are rate-bound.
        for node in [source, tones, replay] as [AVAudioNode] {
            audio.attach(node)
            audio.connect(node, to: audio.mainMixerNode, format: format)
        }
        self.source = source
        self.playout = playout
        self.tones = tones
        replayPlayer = replay
        if microphone == .enabled { try installTap() }
        audio.prepare()
        try audio.start()
        let current = AVAudioSession.sharedInstance().currentRoute
        let actualVP = audio.outputNode.isVoiceProcessingEnabled
        let mixer = audio.mainMixerNode.outputFormat(forBus: 0)
        let sink = audio.outputNode.inputFormat(forBus: 0)
        let device = audio.outputNode.outputFormat(forBus: 0)
        let formats = "hardware=\(device.channelRate) mixerOut=\(mixer.channelRate) outputIn=\(sink.channelRate)"
        Self.log.notice("engine started output=\(current.outputTypes, privacy: .public) rate=\(sink.sampleRate) id=\(id) processing=\(actualVP) running=\(audio.isRunning) \(formats, privacy: .public)")
        guard actualVP == processing, device.available, mixer.available, sink.available else { throw APIError.badData }
        if microphone != .listening && !actualVP {
            Self.log.error("voice processing fallback id=\(id) processing=false output=\(current.outputTypes, privacy: .public)")
        }
        updateRoute(current, change: .configuration)
        failure = nil
    }

    private func observeRoute(_ current: AVAudioSessionRouteDescription, change: SpeakerRoute.Change) {
        // During VoiceIO's retry delay, still process device and CallKit changes.
        route.observe(interrupted ? .interrupted : current.callOutput, change: change)
        if source == nil { route.graphStopped() }
        observeAccessory()
        if output != current.callOutput { output = current.callOutput }
        UIDevice.current.isProximityMonitoringEnabled = route.monitorProximity
    }

    private func observeAccessory() {
        let accessory = AVAudioSession.sharedInstance().hasAccessory
        if hasAccessory != accessory { hasAccessory = accessory }
    }

    private func updateRoute(_ current: AVAudioSessionRouteDescription = AVAudioSession.sharedInstance().currentRoute,
                             change: SpeakerRoute.Change = .snapshot) {
        observeRoute(current, change: change)
        routeCheck?.cancel()
        guard source != nil, !interrupted else { return }
        // A successful override and even audio.start() can precede the final
        // route. Coalesce notifications, then sample both early and late.
        routeCheck = Task { [weak self] in
            for delay in [Duration.milliseconds(150), .milliseconds(500)] {
                do { try await Task.sleep(for: delay) } catch { return }
                guard !Task.isCancelled, let self, source != nil, !interrupted else { return }
                let current = AVAudioSession.sharedInstance().currentRoute
                observeRoute(current, change: .snapshot)
                let running = engine?.isRunning == true
                let processing = engine?.outputNode.isVoiceProcessingEnabled == true
                Self.log.notice("route check output=\(current.outputTypes, privacy: .public) running=\(running) id=\(self.engineID) processing=\(processing)")
                // Never reassert an app override after a CallKit route decision.
                if appSessionActive && running && route.takeSpeakerRetry() {
                    applySpeaker(true, retry: true)
                    return
                }
            }
        }
    }

    private func installTap() throws {
        guard let engine, let link, sender == nil else { return }
        let input = engine.inputNode
        let hardware = input.inputFormat(forBus: 0)
        let format = input.outputFormat(forBus: 0)
        let processing = input.isVoiceProcessingEnabled
        let id = ObjectIdentifier(engine).hashValue
        guard processing == engine.outputNode.isVoiceProcessingEnabled,
              hardware.available, format.available, format.commonFormat == .pcmFormatFloat32 else {
            let formats = "hardware=\(hardware.channelRate) tap=\(format.channelRate)"
            Self.log.error("engine invalid input id=\(id) processing=\(processing) \(formats, privacy: .public)")
            throw APIError.badData
        }
        let microphone = AVAudioSession.sharedInstance().currentRoute.inputTypes
        let formats = "hardware=\(hardware.channelRate) tap=\(format.channelRate)"
        Self.log.notice("microphone tap id=\(id) input=\(microphone, privacy: .public) \(formats, privacy: .public)")
        let capture = Capture(rate: format.sampleRate, call: callRate)
        self.capture = capture
        capture.install(on: input, format: format)
        io.expectInput(processing: processing) { [weak self] in
            if processing { Self.log.error("engine no microphone PCM id=\(id) processing=true") }
            else { Self.log.notice("voice processing recovery id=\(id)") }
            self?.stopGraph(rebuilding: true)
        }
        sender = Task { [io] in
            var first = true
            for await frame in capture.packets.stream {
                guard !Task.isCancelled else { return }
                if first {
                    Self.log.notice("engine first microphone PCM id=\(id) processing=\(processing)")
                    io.inputArrived()
                    first = false
                }
                link.send(frame)
            }
        }
    }

    private func removeTap() {
        io.cancelInput()
        guard let sender else { return }
        sender.cancel()
        self.sender = nil
        capture = nil
        engine?.inputNode.removeTap(onBus: 0)
    }

    func setMic(_ on: Bool) {
        if on { stopQueueReplay() }
        let next: Microphone = on ? .enabled : .muted
        guard next != microphone, link != nil else { return }
        // Keep VP through mute and route changes. Only a confirmed takeover
        // promotes a listening engine to duplex I/O.
        let takeover = microphone == .listening
        microphone = next
        if takeover {
            restartEngine()
        } else if !on {
            removeTap()
        } else if engine?.isRunning == true && engine?.outputNode.isVoiceProcessingEnabled == true {
            do { try installTap() }
            catch { restartEngine() }
        } else if !interrupted {
            restartEngine()
        }
    }

    /// Mix into the current receiver/headset path only. The uplink remains
    /// blocked in the app and at the gateway throughout playback.
    @discardableResult func playQueueReplay(_ replay: QueueReplay) -> Bool {
        guard let audio = replay.audio, microphone == .muted, link?.state == .open else { return false }
        stopQueueReplay()
        if Self.simulatedIO { replayPlaying = true; return true }
        guard let player = replayPlayer, engine?.isRunning == true else { return false }
        let format = player.outputFormat(forBus: 0)
        guard format.channelCount == 1, format.available else { return false }
        let converter = Resampler(from: replay.rate, to: format.sampleRate)
        let decoded = converter.convert(PCM.floats(audio))
        guard !decoded.isEmpty, let buffer = AVAudioPCMBuffer(pcmFormat: format, frameCapacity: AVAudioFrameCount(decoded.count)),
              let output = buffer.floatChannelData?[0] else { return false }
        decoded.withUnsafeBufferPointer { output.update(from: $0.baseAddress!, count: $0.count) }
        buffer.frameLength = buffer.frameCapacity
        let id = replayID
        replayPlaying = true
        player.scheduleBuffer(buffer, completionCallbackType: .dataPlayedBack) { @Sendable [weak self] _ in
            Task { @MainActor in
                guard let self, self.replayID == id else { return }
                self.replayPlaying = false
            }
        }
        player.play()
        return true
    }

    func stopQueueReplay() {
        replayID = UUID()
        replayPlaying = false
        if replayPlayer?.isPlaying == true { replayPlayer?.stop() }
    }

    func playKey(_ key: String) {
        guard let index = ["1","2","3","4","5","6","7","8","9","*","0","#"].firstIndex(of: key) else { return }
        playTone(low: [697.0, 770, 852, 941][index / 3], high: [1209.0, 1336, 1477][index % 3], seconds: 0.10)
    }

    // Through the current call output (including a headset), never sent to
    // the far end. Don't change the audio session under CallKit.
    func playQueueAlert() {
        playTone(low: 880, high: 1100, seconds: 0.18)
    }

    private func playTone(low: Double, high: Double, seconds: Double) {
        guard let tones, engine?.isRunning == true else { return }
        let format = tones.outputFormat(forBus: 0)
        let count = Int(format.sampleRate * seconds)
        guard let tone = AVAudioPCMBuffer(pcmFormat: format, frameCapacity: AVAudioFrameCount(count)),
              let samples = tone.floatChannelData?[0] else { return }
        for i in 0..<count {
            let angle = 2 * Double.pi * Double(i) / format.sampleRate
            let fade = min(1, Double(min(i, count - i)) / (format.sampleRate * 0.005))
            samples[i] = Float(0.1 * fade * (sin(angle * low) + sin(angle * high)))
        }
        tone.frameLength = AVAudioFrameCount(count)
        tones.scheduleBuffer(tone)
        if !tones.isPlaying { tones.play() }
    }

    private func routeChanged(reason: UInt, previous: AVAudioSessionRouteDescription?) {
        guard link != nil else { return }
        let session = AVAudioSession.sharedInstance()
        let current = session.currentRoute
        let before = previous?.outputTypes ?? "unknown"
        Self.log.notice("routeChange reason=\(reason) before=\(before, privacy: .public) after=\(current.outputTypes, privacy: .public)")
        let change: SpeakerRoute.Change
        switch AVAudioSession.RouteChangeReason(rawValue: reason) {
        case .override: change = .override(previous: previous?.callOutput)
        case .routeConfigurationChange: change = .configuration
        case .categoryChange where session.category == .playAndRecord && session.mode == .voiceChat:
            // The same category may be reported during I/O setup. This alone
            // doesn't authorize a retry. A graph/configuration event must agree.
            change = .snapshot
        default: change = .external
        }
        updateRoute(current, change: previous?.callOutput == .accessory ? .external : change)
    }

    private func observeAudio() {
        let center = NotificationCenter.default
        observers.append(center.addObserver(forName: AVAudioSession.interruptionNotification, object: nil, queue: .main) {
            [weak self] note in
            guard let raw = note.userInfo?[AVAudioSessionInterruptionTypeKey] as? UInt else { return }
            MainActor.assumeIsolated {
                guard let self, self.link != nil else { return }
                let began = raw == AVAudioSession.InterruptionType.began.rawValue
                self.io.setInterrupted(began)
                if began { self.stopGraph() }
            }
        })
        observers.append(center.addObserver(forName: AVAudioSession.routeChangeNotification, object: nil, queue: .main) {
            [weak self] note in
            let raw = note.userInfo?[AVAudioSessionRouteChangeReasonKey] as? UInt ?? 0
            let previous = note.userInfo?[AVAudioSessionRouteChangePreviousRouteKey] as? AVAudioSessionRouteDescription
            MainActor.assumeIsolated { self?.routeChanged(reason: raw, previous: previous) }
        })
        // A headset can come or go without the sound moving, and AirPods put in
        // their case stay listed for seconds after it has moved.
        if #available(iOS 26, *) {
            observers.append(center.addObserver(forName: AVAudioSession.availableInputsChangeNotification, object: nil, queue: .main) {
                [weak self] _ in
                MainActor.assumeIsolated {
                    guard let self, self.link != nil else { return }
                    self.observeAccessory()
                }
            })
        }
        observers.append(center.addObserver(forName: .AVAudioEngineConfigurationChange, object: nil, queue: nil) {
            [weak self] note in
            let changed = (note.object as? AVAudioEngine).map(ObjectIdentifier.init)
            // Do not tear the graph down synchronously on the engine's notification thread.
            Task { @MainActor [weak self] in self?.configurationChanged(changed) }
        })
    }

    private func configurationChanged(_ changed: ObjectIdentifier?) {
        // A pending retry, interruption or deactivation already removed the
        // source. Ignore stale notifications even though the engine survives.
        guard let changed, engine.map(ObjectIdentifier.init) == changed,
              source != nil, !interrupted else { return }
        let running = engine?.isRunning == true
        let processing = engine?.outputNode.isVoiceProcessingEnabled == true
        Self.log.notice("engine configuration change running=\(running) id=\(changed.hashValue) processing=\(processing)")
        if running { updateRoute(change: .configuration) }
        else {
            stopGraph(rebuilding: true)
            io.configurationChanged()
        }
    }

    func restartEngine() {
        stopGraph(rebuilding: true)
        io.restart()
    }

    private func stopGraph(rebuilding: Bool = false) {
        routeCheck?.cancel()
        routeCheck = nil
        if engine != nil {
            Self.log.notice("engine stop rebuilding=\(rebuilding) interrupted=\(self.interrupted) id=\(self.engineID)")
        }
        removeTap()
        stopQueueReplay()
        tones?.stop()
        engine?.stop()
        if let source { engine?.detach(source) }
        if let tones { engine?.detach(tones) }
        if let replayPlayer { engine?.detach(replayPlayer) }
        replayPlayer = nil
        source = nil
        tones = nil
        playout = nil
        if rebuilding { route.graphStopped() }
        else { route.observe(.interrupted) }
        if !Self.simulatedIO { UIDevice.current.isProximityMonitoringEnabled = false }
    }

    func stop() {
        queueSuggestion.stop()
        connectedScope = nil
        audioWatchdog?.cancel()
        audioWatchdog = nil
        for token in observers { NotificationCenter.default.removeObserver(token) }
        observers.removeAll()
        io.stop()
        link?.stop()
        link = nil
        if appSessionActive { endAppSession() }
        else { stopGraph() }
        if invalidated { systemSessionActive = false }
        engine = nil
        callRate = .narrow
        microphone = .listening
        route = SpeakerRoute()
        hasAccessory = false
        output = .receiver
        failure = nil
    }
}
