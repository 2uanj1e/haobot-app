import AVFAudio
import HandoffKit
import Observation
import Synchronization
import UIKit

// Resample each 20 ms packet before queuing it. The render callback only copies
// samples and carries the remainder across hardware buffers of arbitrary size.
private nonisolated final class Playout: Sendable {
    private let jitter = JitterBuffer()
    private let converter: Resampler
    private let silence: Data
    private let remainder = Mutex(Data())

    init(rate: Double) {
        converter = Resampler(from: PCM.rate, to: rate)
        silence = Data(count: Int(rate / 50) * MemoryLayout<Float>.size)
    }

    func receive(_ packet: Data) {
        guard packet.count == PCM.frameBytes else { return }
        let output = converter.convert(PCM.floats(packet))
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
                    if bytes.isEmpty {
                        let next = jitter.pull()
                        // JitterBuffer supplies an 8 kHz Int16 silence packet on underrun.
                        // Even at 8 kHz a full Float packet is twice that size.
                        bytes = next.count == PCM.frameBytes ? silence : next
                    }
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
    private let converter: Resampler
    private let remainder = Mutex(Data())
    let packets = AsyncStream<Data>.makeStream(bufferingPolicy: .bufferingNewest(10))

    init(rate: Double) { converter = Resampler(from: rate, to: PCM.rate) }

    func install(on input: AVAudioInputNode, format: AVAudioFormat) {
        input.installTap(onBus: 0, bufferSize: AVAudioFrameCount(format.sampleRate / 50), format: format) { [self] buffer, _ in
            consume(buffer)
        }
    }

    func consume(_ buffer: AVAudioPCMBuffer) {
        let mono = PCM.microphoneChannel(buffer)
        let data = PCM.int16(converter.convert(mono))
        remainder.withLock { bytes in
            bytes.append(data)
            while bytes.count >= PCM.frameBytes {
                packets.continuation.yield(bytes.prefix(PCM.frameBytes))
                bytes = bytes.dropFirst(PCM.frameBytes)
            }
        }
    }
}

@MainActor @Observable final class VoiceEngine: CallAudio {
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
    var audioNotice: String? { link?.notice ?? io.failure }
    private var route = SpeakerRoute()
    var speaker: Bool { route.speaker }
    private var scope: CallScope?
    var expectsMedia = false {
        didSet { link?.expectsMedia = expectsMedia }
    }

    func toggleSpeaker() {
        if Self.simulatedIO {
            route.observe(speaker ? .receiver : .speaker)
            return
        }
        guard engine != nil else { return }
        do {
            try AVAudioSession.sharedInstance().overrideOutputAudioPort(speaker ? .none : .speaker)
            failure = nil
        } catch { failure = "切换免提失败，请再试一次" }
        updateRoute()
    }

    func bind(_ scope: CallScope) { self.scope = scope }

    func restoreListening() {
        guard link != nil, !invalidated, !Self.simulatedIO else { return }
        microphone = false
        do { try prepareAppCall() }
        catch { failure = "声音没能打开，请检查麦克风和耳机" }
    }

    @ObservationIgnored private var engine: AVAudioEngine?
    @ObservationIgnored private var tones: AVAudioPlayerNode?
    @ObservationIgnored private var playout: Playout?
    @ObservationIgnored private var sender: Task<Void, Never>?
    @ObservationIgnored private var observers: [NSObjectProtocol] = []
    @ObservationIgnored private var microphone = false
    @ObservationIgnored private var interrupted = false
    @ObservationIgnored private var appSessionActive = false
    @ObservationIgnored private var invalidated = false

    init(api: API) { self.api = api }

    func invalidate() {
        invalidated = true
        stop()
    }

    func start(cardID: String, mic: Bool) async throws {
        guard !invalidated else { throw CancellationError() }
        if link != nil { stop() }
        try Task.checkCancellation()
        microphone = mic
        guard let scope else { throw APIError.badData }
        let link = AudioLink(connect: AudioLink.live(api: api, cardID: cardID, call: scope), watchNetwork: true)
        self.link = link
        link.expectsMedia = expectsMedia
        if !Self.simulatedIO {
            if !mic { try prepareAppCall() }
            observeAudio()
        }
        io.start(link: link, onFrame: { [weak self] packet in
            // AudioLink delivers frames on MainActor.
            MainActor.assumeIsolated { self?.playout?.receive(packet) }
        }) { [weak self] processing in
            guard let self else { return }
            do {
                if self.appSessionActive { try AVAudioSession.sharedInstance().setActive(true) }
                try self.startEngine(processing: processing)
            } catch {
                self.stopEngine()
                throw error
            }
        }
    }

    private func configureSession() throws {
        try AVAudioSession.sharedInstance().setCategory(.playAndRecord, mode: .voiceChat, options: [.allowBluetoothHFP])
    }

    private func endAppSession() {
        guard appSessionActive else { return }
        io.deactivate()
        stopEngine()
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
            endAppSession()
            throw APIError.rejected("声音没能打开，请检查麦克风和耳机")
        }
    }

    func prepareSystemCall() throws {
        failure = nil
        guard !Self.simulatedIO else { return }
        endAppSession()
        try configureSession()
    }

    func didActivate() {
        guard !invalidated, !Self.simulatedIO, !appSessionActive else { return }
        interrupted = false
        io.activate()
    }

    func didDeactivate() {
        guard !appSessionActive else { return }
        io.deactivate()
        stopEngine()
    }

    private func startEngine(processing: Bool) throws {
        guard !interrupted, link != nil, engine == nil else { return }
        let audio = AVAudioEngine()
        // Listening never touches inputNode. Voice processing enables input
        // on both I/O nodes, so only enable it once the owner takes the call.
        if microphone && processing { try audio.inputNode.setVoiceProcessingEnabled(true) }
        let output = audio.outputNode.inputFormat(forBus: 0)
        guard output.channelCount > 0, output.sampleRate >= PCM.rate,
              let format = AVAudioFormat(standardFormatWithSampleRate: output.sampleRate, channels: 1)
        else { throw APIError.badData }
        let playout = Playout(rate: format.sampleRate)
        let source = AVAudioSourceNode(format: format, renderBlock: playout.render)
        let tones = AVAudioPlayerNode()
        for node in [source, tones] as [AVAudioNode] {
            audio.attach(node)
            audio.connect(node, to: audio.mainMixerNode, format: format)
        }
        self.playout = playout
        self.tones = tones
        engine = audio
        if microphone { try installTap() }
        audio.prepare()
        try audio.start()
        updateRoute()
        failure = nil
    }

    private func updateRoute() {
        let outputs = AVAudioSession.sharedInstance().currentRoute.outputs
        if engine == nil || interrupted { route.observe(.interrupted) }
        else if outputs.contains(where: { $0.portType == .builtInSpeaker }) { route.observe(.speaker) }
        else if outputs.contains(where: { $0.portType == .builtInReceiver }) { route.observe(.receiver) }
        else { route.observe(.accessory) }
        UIDevice.current.isProximityMonitoringEnabled = route.monitorProximity
    }

    private func installTap() throws {
        guard let input = engine?.inputNode, let link, sender == nil else { return }
        let format = input.outputFormat(forBus: 0)
        guard format.channelCount > 0, format.sampleRate > 0,
              format.commonFormat == .pcmFormatFloat32 else { throw APIError.badData }
        let capture = Capture(rate: format.sampleRate)
        capture.install(on: input, format: format)
        io.expectInput(processing: input.isVoiceProcessingEnabled) { [weak self] in self?.stopEngine() }
        sender = Task { [io] in
            var first = true
            for await frame in capture.packets.stream {
                guard !Task.isCancelled else { return }
                if first {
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
        engine?.inputNode.removeTap(onBus: 0)
    }

    func setMic(_ on: Bool) {
        guard on != microphone, link != nil else { return }
        // Takeover keeps the existing AudioLink and session. Rebuild the
        // listening graph with voice processing once the gateway confirms.
        microphone = on
        guard let engine else { return }
        if !on {
            removeTap()
        } else if engine.outputNode.isVoiceProcessingEnabled {
            do { try installTap() }
            catch { restartEngine() }
        } else {
            restartEngine()
        }
    }

    func playKey(_ key: String) {
        guard let tones, engine?.isRunning == true,
              let index = ["1","2","3","4","5","6","7","8","9","*","0","#"].firstIndex(of: key) else { return }
        let format = tones.outputFormat(forBus: 0)
        let count = Int(format.sampleRate * 0.10)
        guard let tone = AVAudioPCMBuffer(pcmFormat: format, frameCapacity: AVAudioFrameCount(count)),
              let samples = tone.floatChannelData?[0] else { return }
        let low = [697.0, 770, 852, 941][index / 3], high = [1209.0, 1336, 1477][index % 3]
        for i in 0..<count {
            let angle = 2 * Double.pi * Double(i) / format.sampleRate
            let fade = min(1, Double(min(i, count - i)) / (format.sampleRate * 0.005))
            samples[i] = Float(0.1 * fade * (sin(angle * low) + sin(angle * high)))
        }
        tone.frameLength = AVAudioFrameCount(count)
        tones.scheduleBuffer(tone)
        if !tones.isPlaying { tones.play() }
    }

    private func observeAudio() {
        let center = NotificationCenter.default
        observers.append(center.addObserver(forName: AVAudioSession.interruptionNotification, object: nil, queue: .main) {
            [weak self] note in
            guard let raw = note.userInfo?[AVAudioSessionInterruptionTypeKey] as? UInt else { return }
            MainActor.assumeIsolated {
                guard let self, self.link != nil else { return }
                if raw == AVAudioSession.InterruptionType.began.rawValue {
                    self.interrupted = true
                    self.stopEngine()
                } else if self.interrupted {
                    self.interrupted = false
                    self.restartEngine()
                }
            }
        })
        observers.append(center.addObserver(forName: AVAudioSession.routeChangeNotification, object: nil, queue: .main) {
            [weak self] _ in MainActor.assumeIsolated { self?.updateRoute() }
        })
        observers.append(center.addObserver(forName: .AVAudioEngineConfigurationChange, object: nil, queue: nil) {
            [weak self] note in
            let changed = (note.object as? AVAudioEngine).map(ObjectIdentifier.init)
            // Do not tear the graph down synchronously on the engine's notification thread.
            Task { @MainActor in
                guard let self, let engine = self.engine, ObjectIdentifier(engine) == changed,
                      !self.interrupted, !engine.isRunning else { return }
                self.restartEngine()
            }
        })
    }

    func restartEngine() {
        stopEngine()
        io.restart()
    }

    private func stopEngine() {
        removeTap()
        tones?.stop()
        tones = nil
        engine?.stop()
        engine = nil
        playout = nil
        route.observe(.interrupted)
        if !Self.simulatedIO { UIDevice.current.isProximityMonitoringEnabled = false }
    }

    func stop() {
        for token in observers { NotificationCenter.default.removeObserver(token) }
        observers.removeAll()
        io.stop()
        link?.stop()
        link = nil
        endAppSession()
        didDeactivate()
        microphone = false
        interrupted = false
        route = SpeakerRoute()
        failure = nil
    }
}
