import AVFAudio
import CallKit
import HandoffKit
import os
import UIKit

/// What the bridge needs from the app around it.
protocol SystemCallHost: AnyObject {
    /// What rings, or which calls the system shows, changed.
    func systemCallsChanged()
    /// The system is answering a call: the app's own ringer and recordings stop.
    func systemAnswering()
    /// The system would not answer the call the app asked it to: answer as in phase 3.
    func answerRefused()
    /// A call answered on the system's screen can't wait for a permission prompt.
    var microphoneAllowed: Bool { get }
    /// A call answered on the system's screen ended for want of the microphone.
    func microphoneMissing()
}

/// The app's one CallKit provider. It lives as long as the app, because an
/// incoming-call push has to reach it before any pairing is loaded; each
/// pairing's CallCenter attaches to it while it lasts. The provider's delegate
/// queue is the main queue, shared with CallCenter.
final class CallKitBridge: NSObject, @preconcurrency CXProviderDelegate {
    private static let log = Logger(subsystem: Bundle.main.bundleIdentifier ?? "app.phonehandoff.ios", category: "callkit")
    /// The owner's call ringtone, kept here so a push on the lock screen can read it.
    static let ringtoneKey = "callRingtone"
    /// A ringing call no live status ended stops this long after its deadline,
    /// so an AI pickup right at the deadline still shows as answered elsewhere.
    private static let expiryGrace: TimeInterval = 5
    /// How long an answer or decline on the system's screen waits for the live status.
    private static let pendingLimit: Duration = .seconds(15)

    private let provider: CXProvider
    private let controller = CXCallController(queue: .main)
    private let names: NameBook
    weak var host: (any SystemCallHost)?
    private var center: CallCenter?
    private var voice: VoiceEngine?

    private struct Call {
        let id: UUID
        let name: String
        var started = false
        var connectedAt: Date?
        var muted = false
        var muteRequest: UUID?
        var obsoleteMutes: Set<UUID> = []
        let start = SystemCallStart()
    }
    /// The call the app and the system share once it is started or answered.
    private var call: Call?
    /// Incoming calls the system shows and still rings.
    private var ringing: Set<UUID> = []
    /// An answer or decline on the system's screen, waiting for the live status to show the call.
    private enum Action { case answer, decline }
    private var pending: (id: UUID, action: Action)?
    private var pendingTimer: Task<Void, Never>?
    private var expiry: Task<Void, Never>?
    private var expiryDate: Date?
    private var background = UIBackgroundTaskIdentifier.invalid
    /// The ringtone a push asked for, while its call is being reported.
    private var pushedSound: String?
    /// Focus or a block list kept the system from ringing the last call: the app doesn't ring it either.
    private(set) var refusedQuietly = false

    /// A call ringing on the system's screen, or answered or declined there
    /// and not yet sent home, needs live status even in the background.
    /// Calls under way keep it by their phase.
    var holdsCall: Bool { !ringing.isEmpty || pending != nil }

    init(names: NameBook) {
        self.names = names
        let config = CXProviderConfiguration()
        config.supportsVideo = false
        config.maximumCallGroups = 1
        config.maximumCallsPerCallGroup = 1
        config.includesCallsInRecents = true
        config.supportedHandleTypes = [.phoneNumber]
        config.iconTemplateImageData = Self.icon()
        provider = CXProvider(configuration: config)
        super.init()
        provider.setDelegate(self, queue: .main)
    }

    // A 40 pt mask of the AppIcon's SIM card with the handset cut out.
    private static func icon() -> Data {
        UIGraphicsImageRenderer(size: CGSize(width: 40, height: 40)).pngData { context in
            let path = UIBezierPath(roundedRect: CGRect(x: 8, y: 4, width: 24, height: 32), cornerRadius: 3)
            path.fill()
            context.cgContext.setBlendMode(.clear)
            let corner = UIBezierPath()
            corner.move(to: CGPoint(x: 23, y: 4))
            corner.addLine(to: CGPoint(x: 32, y: 4))
            corner.addLine(to: CGPoint(x: 32, y: 13))
            corner.fill()
            UIImage(systemName: "phone.fill")?.draw(in: CGRect(x: 11.5, y: 14, width: 17, height: 17),
                                                    blendMode: .destinationOut, alpha: 1)
        }
    }

    func attach(center: CallCenter, voice: VoiceEngine) {
        self.center = center
        self.voice = voice
    }

    /// The pairing changed: nothing it showed on the system can go on.
    func detach() {
        for id in ringing { provider.reportCall(with: id, endedAt: Date(), reason: .failed) }
        ringing.removeAll()
        if let call { end(call.id, reason: .failed) }
        dropPending()
        center = nil
        voice = nil
        settle(notify: false)
    }

    // MARK: Incoming calls

    /// An incoming-call push. Called inside PushKit's callback: the call must
    /// reach the system before it returns, or iOS stops waking the app.
    func receive(_ pushed: PushedCall) {
        var number = "", name = SystemCalls.unreadableName
        if case let .call(push) = pushed {
            number = push.number
            name = push.name
            pushedSound = push.sound
            // Calls the live status reports first ring with the copy kept here.
            UserDefaults.standard.set(push.sound, forKey: Self.ringtoneKey)
        }
        defer { pushedSound = nil }
        guard let center else {
            // Nothing paired to ring for: report it and end it at once.
            let extra = UUID()
            apply([.incoming(extra, number: number, name: name), .end(extra, reason: .unanswered)])
            return
        }
        let commands = center.systemCalls.pushed(pushed, now: Date())
        // Naming a call reported from an unreadable push is only an update.
        if !commands.reportsCall, let current = center.systemCalls.currentID {
            if ringing.contains(current) || call?.id == current && call?.started == true {
                // Already on the system's screen. Reporting it again is refused as a
                // duplicate, and that still counts as reporting this push.
                report(current, number: number, name: name, again: true)
            } else {
                // Declined there or not shown there: report another one and end it at once.
                let extra = UUID()
                apply([.incoming(extra, number: number, name: name), .end(extra, reason: .unanswered)])
            }
        }
        apply(commands)
    }

    private func update(number: String, name: String) -> CXCallUpdate {
        let update = CXCallUpdate()
        if !number.isEmpty { update.remoteHandle = CXHandle(type: .phoneNumber, value: number) }
        update.localizedCallerName = number.isEmpty ? name : names.name(number, server: name)
        update.hasVideo = false
        update.supportsDTMF = true
        update.supportsHolding = false
        update.supportsGrouping = false
        update.supportsUngrouping = false
        return update
    }

    private func report(_ id: UUID, number: String, name: String, again: Bool = false) {
        if !again {
            useRingtone(pushedSound)
            ringing.insert(id)
            refusedQuietly = false
        }
        #if targetEnvironment(simulator)
        // The simulator has no incoming-call screen: iOS ends every call reported
        // to it two seconds later, which would read as a decline. There the app
        // rings and answers by itself, as when the system refuses a call.
        let failure = NSError(domain: CXErrorCodeIncomingCallError.errorDomain,
                              code: CXErrorCodeIncomingCallError.Code.unknown.rawValue)
        Task { @MainActor [weak self] in self?.reported(id, failure: failure, again: again) }
        #else
        provider.reportNewIncomingCall(with: id, update: update(number: number, name: name)) { [weak self] error in
            let failure = error as NSError?
            Task { @MainActor in self?.reported(id, failure: failure, again: again) }
        }
        #endif
    }

    private func reported(_ id: UUID, failure: NSError?, again: Bool) {
        let code = failure.flatMap { $0.domain == CXErrorCodeIncomingCallError.errorDomain
            ? CXErrorCodeIncomingCallError.Code(rawValue: $0.code) : nil }
        guard let failure else {
            if again { Self.log.error("repeated incoming call was new to the system") }
            return
        }
        guard !again, code != .callUUIDAlreadyExists else { return }
        Self.log.error("incoming refused domain=\(failure.domain, privacy: .public) code=\(failure.code)")
        guard ringing.remove(id) != nil else { return }
        refusedQuietly = code == .filteredByDoNotDisturb || code == .filteredByBlockList
        dropPending(id)
        center?.systemCalls.reportFailed(id)
        settle()
    }

    /// The push's ringtone, else the owner's setting. A sound missing from the
    /// app leaves the iPhone's own ringtone.
    private func useRingtone(_ pushed: String?) {
        let setting = pushed ?? UserDefaults.standard.string(forKey: Self.ringtoneKey) ?? ""
        let file = Ringtone.callFile(setting).flatMap { Bundle.main.url(forResource: $0, withExtension: nil) != nil ? $0 : nil }
        let config = provider.configuration
        guard config.ringtoneSound != file else { return }
        config.ringtoneSound = file
        provider.configuration = config
    }

    /// The app's own decline button, for a call the system is ringing.
    func requestDecline(_ id: UUID) async -> Bool {
        guard ringing.contains(id) else { return false }
        do {
            try await controller.request(CXTransaction(action: CXEndCallAction(call: id)))
            return true
        } catch {
            Self.log.error("decline request refused code=\((error as NSError).code)")
            return false
        }
    }

    private func requestAnswer(_ id: UUID) {
        controller.request(CXTransaction(action: CXAnswerCallAction(call: id))) { [weak self] error in
            guard let error else { return }
            let code = (error as NSError).code
            Task { @MainActor in
                Self.log.error("answer request refused code=\(code)")
                self?.answerRefused(id)
            }
        }
    }

    private func answerRefused(_ id: UUID) {
        guard ringing.remove(id) != nil else { return }
        provider.reportCall(with: id, endedAt: Date(), reason: .failed)
        center?.systemCalls.reportFailed(id)
        settle()
        host?.answerRefused()
    }

    /// Home could not answer: the system's call ends and the app rings it as in phase 3.
    private func answerFailed(_ id: UUID) {
        if call?.id == id { end(id, reason: .failed) }
        center?.systemCalls.reportFailed(id)
        settle()
    }

    func provider(_ provider: CXProvider, perform action: CXAnswerCallAction) {
        let id = action.callUUID
        guard ringing.contains(id), let center, let voice, center.systemCalls.systemAnswered(id) else {
            action.fail()
            return
        }
        ringing.remove(id)
        let microphone = host?.microphoneAllowed == true
        do {
            guard microphone else { throw APIError.rejected("没有麦克风权限") }
            try voice.prepareSystemCall()
        } catch {
            Self.log.error("system answer failed before reaching home microphone=\(microphone)")
            action.fail()
            provider.reportCall(with: id, endedAt: Date(), reason: .failed)
            center.systemCalls.reportFailed(id)
            settle()
            if !microphone { host?.microphoneMissing() }
            return
        }
        call = Call(id: id, name: "", started: true)
        action.fulfill()
        call?.start.accept()
        host?.systemAnswering()
        wait(id, .answer)
    }

    private func wait(_ id: UUID, _ action: Action) {
        pending = (id, action)
        pendingTimer?.cancel()
        pendingTimer = Task { [weak self] in
            do { try await Task.sleep(for: Self.pendingLimit) } catch { return }
            guard let self, let pending = self.pending, pending.id == id else { return }
            Self.log.notice("no live status for a system \(pending.action == .answer ? "answer" : "decline", privacy: .public)")
            self.dropPending()
            if pending.action == .answer { self.answerFailed(id) } else { self.settle() }
        }
        resumePending()
        settle()
    }

    private func dropPending(_ id: UUID? = nil) {
        guard let pending, id == nil || pending.id == id else { return }
        self.pending = nil
        pendingTimer?.cancel()
        pendingTimer = nil
    }

    /// Sends an answer or decline from the system's screen home once the live
    /// status shows that call ringing. A push can wake the app well before that.
    private func resumePending() {
        guard let pending, let center else { return }
        guard center.systemCalls.currentID == pending.id else {
            dropPending()
            if call?.id == pending.id { end(pending.id, reason: .failed) }
            return
        }
        guard case .ringing = center.phase else { return }
        dropPending()
        switch pending.action {
        case .answer:
            let id = pending.id
            let task = center.beginAnswer { [weak self] in
                guard let self else { throw CancellationError() }
                try await self.waitForStart()
            }
            guard let task else {
                answerFailed(id)
                return
            }
            Task { [weak self] in
                await task.value
                // Home refused the answer and the call still rings there.
                guard let self, self.center === center, case .ringing = center.phase,
                      center.systemCalls.currentID == id else { return }
                self.answerFailed(id)
            }
        case .decline:
            // The declined call no longer holds background time for the app.
            // Hold some until home has heard, or iOS may suspend the app with
            // the request unsent and home keeps ringing.
            let awake = BackgroundTime(name: "system-decline")
            Task {
                await center.decline()
                awake.end()
            }
        }
    }

    private func armExpiry() {
        let until = center?.systemCalls.ringingUntil
        guard until != expiryDate else { return }
        expiry?.cancel()
        expiry = nil
        expiryDate = until
        guard let until else { return }
        expiry = Task { [weak self] in
            let wait = until.timeIntervalSinceNow + Self.expiryGrace
            if wait > 0 { do { try await Task.sleep(for: .seconds(wait)) } catch { return } }
            guard let self, let center = self.center else { return }
            self.expiryDate = nil
            self.apply(center.systemCalls.expire(now: Date()))
        }
    }

    // A woken app has about half a minute before iOS suspends it; ask for
    // that time while the system rings, so the live status can arrive.
    private func updateBackgroundTask() {
        guard !holdsCall else {
            guard background == .invalid else { return }
            background = UIApplication.shared.beginBackgroundTask(withName: "system-call") { [weak self] in
                self?.endBackgroundTask()
            }
            return
        }
        endBackgroundTask()
    }

    private func endBackgroundTask() {
        guard background != .invalid else { return }
        UIApplication.shared.endBackgroundTask(background)
        background = .invalid
    }

    private func settle(notify: Bool = true) {
        armExpiry()
        updateBackgroundTask()
        if notify { host?.systemCallsChanged() }
    }

    // MARK: Commands

    func apply(_ commands: [SystemCallCommand]) {
        for command in commands {
            switch command {
            case let .incoming(id, number, name):
                report(id, number: number, name: name)
            case let .update(id, number, name):
                provider.reportCall(with: id, updated: update(number: number, name: name))
            case let .answer(id):
                requestAnswer(id)
            case let .start(id, number, name, _):
                // Even a call answered in the app after the system refused it is
                // registered as a start. The provider never initiates a second
                // dial or answer at the gateway.
                call = Call(id: id, name: names.name(number, server: name))
                #if targetEnvironment(simulator)
                // With the voip background mode the simulator tries to open a
                // system call screen it doesn't have, then ends the call. Calls the
                // app starts use the app's own audio there.
                failed(id)
                #else
                let handle = CXHandle(type: .phoneNumber, value: number.isEmpty ? "未知号码" : number)
                let action = CXStartCallAction(call: id, handle: handle)
                controller.request(CXTransaction(action: action)) { [weak self] error in
                    guard let error else { return }
                    let code = (error as NSError).code
                    Task { @MainActor in
                        Self.log.error("start refused code=\(code)")
                        self?.failed(id)
                    }
                }
                #endif
            case let .connected(id):
                guard call?.id == id else { continue }
                let date = Date()
                call?.connectedAt = date
                if call?.started == true { provider.reportOutgoingCall(with: id, connectedAt: date) }
            case let .end(id, reason):
                // CXCallEndedReason has no local case. The gateway is already
                // done here, so don't submit a second hangup transaction.
                let ended: CXCallEndedReason = switch reason {
                case .local, .remote: .remoteEnded
                case .unanswered: .unanswered
                case .elsewhere: .answeredElsewhere
                }
                dropPending(id)
                if ringing.remove(id) != nil {
                    provider.reportCall(with: id, endedAt: Date(), reason: ended)
                } else {
                    end(id, reason: ended)
                }
            }
        }
        syncMute()
        resumePending()
        settle()
    }

    // Keep the decision even when CallKit refuses before permission returns.
    func waitForStart() async throws {
        guard let call, let center else { throw CancellationError() }
        try await center.prepareAudio(using: call.start) {
            // Retire a call that never activated system audio. SystemCalls
            // retains the UUID until end, so .active cannot submit another start.
            Self.log.notice("call fell back to app audio started=\(self.call?.started == true)")
            self.end(call.id, reason: .failed)
        }
        guard call.start.route == .app || owns(call.id) else { throw CancellationError() }
    }

    private func owns(_ id: UUID) -> Bool {
        guard call?.id == id, call?.start.route != .app else { return false }
        switch center?.phase {
        case .connecting, .active: return true
        default: return false
        }
    }

    private func end(_ id: UUID, reason: CXCallEndedReason) {
        guard let call, call.id == id else { return }
        self.call = nil
        call.start.cancel()
        voice?.didDeactivate()
        if call.started { provider.reportCall(with: id, endedAt: Date(), reason: reason) }
    }

    private func failed(_ id: UUID) {
        guard let call, call.id == id else { return }
        call.start.refuse()
    }

    func providerDidReset(_ provider: CXProvider) {
        let lost = ringing
        ringing.removeAll()
        for id in lost { center?.systemCalls.reportFailed(id) }
        if let pending, pending.action == .answer { center?.systemCalls.reportFailed(pending.id) }
        dropPending()
        defer { settle() }
        guard let call else { return }
        guard call.start.providerReset() else {
            self.call?.started = false
            return
        }
        call.start.cancel()
        self.call = nil
        voice?.didDeactivate()
        if let center { Task { await center.providerReset(call.id) } }
    }

    func provider(_ provider: CXProvider, timedOutPerforming action: CXAction) {
        if let start = action as? CXStartCallAction { failed(start.callUUID) }
        if let mute = action as? CXSetMutedCallAction { rejectMute(mute.uuid) }
    }

    func provider(_ provider: CXProvider, perform action: CXStartCallAction) {
        let id = action.callUUID
        guard let call, let voice, owns(id), !call.started else { action.fail(); return }
        do { try voice.prepareSystemCall() }
        catch {
            action.fail()
            failed(id)
            return
        }
        self.call?.started = true
        action.fulfill()
        call.start.accept()
        let update = CXCallUpdate()
        update.localizedCallerName = call.name
        update.supportsDTMF = true
        update.supportsHolding = false
        update.supportsGrouping = false
        update.supportsUngrouping = false
        provider.reportCall(with: id, updated: update)
        provider.reportOutgoingCall(with: id, startedConnectingAt: call.connectedAt)
        // Taking over from the assistant can produce start + connected in one update.
        if let date = call.connectedAt { provider.reportOutgoingCall(with: id, connectedAt: date) }
        syncMute()
    }

    func provider(_ provider: CXProvider, perform action: CXEndCallAction) {
        let id = action.callUUID
        if ringing.remove(id) != nil {
            // Declined on the system's screen. Home hands it to the AI or hangs up.
            action.fulfill()
            if center?.systemCalls.systemDeclined(id) == true { wait(id, .decline) } else { settle() }
            return
        }
        if let pending, pending.id == id, pending.action == .answer, let call, call.id == id {
            // Hung up before the answer reached home: decline it there instead.
            self.call = nil
            call.start.cancel()
            voice?.didDeactivate()
            action.fulfill()
            wait(id, .decline)
            return
        }
        guard let center, owns(id) else { action.fail(); return }
        let result = center.endCall()
        Task {
            let success = await result.value
            guard !action.isComplete else { return }
            if success { action.fulfill() } else { action.fail() }
        }
    }

    private func rejectMute(_ request: UUID) {
        guard call?.muteRequest == request else { return }
        call?.muteRequest = nil
        call?.obsoleteMutes.insert(request)
        center?.rejectSystemMute()
    }

    private func syncMute() {
        guard let center, let call, call.start.route == .system, call.muteRequest == nil else { return }
        if call.muted == center.requestedMute {
            if center.muted != call.muted { center.confirmSystemMute(call.muted) }
            return
        }
        let action = CXSetMutedCallAction(call: call.id, muted: center.requestedMute)
        let request = action.uuid
        self.call?.muteRequest = request
        Task { [weak self] in
            try? await Task.sleep(for: .seconds(5))
            self?.rejectMute(request)
        }
        controller.request(CXTransaction(action: action)) { [weak self] error in
            if error != nil {
                Task { @MainActor in
                    self?.rejectMute(request)
                }
            }
        }
    }

    func provider(_ provider: CXProvider, perform action: CXSetMutedCallAction) {
        guard let center, owns(action.callUUID) else { action.fail(); return }
        guard call?.obsoleteMutes.contains(action.uuid) != true else { action.fail(); return }
        let external = call?.muteRequest != action.uuid
        if external, let previous = call?.muteRequest { call?.obsoleteMutes.insert(previous) }
        call?.muteRequest = nil
        call?.muted = action.isMuted
        center.confirmSystemMute(action.isMuted, external: external)
        action.fulfill()
        syncMute()
    }

    func provider(_ provider: CXProvider, perform action: CXPlayDTMFCallAction) {
        guard let center, owns(action.callUUID), !action.digits.isEmpty,
              action.digits.allSatisfy({ "0123456789*#".contains($0) }) else { action.fail(); return }
        let result = center.sendDigits(action.digits)
        Task {
            let success = await result.value
            guard !action.isComplete else { return }
            if success { action.fulfill() } else { action.fail() }
        }
    }

    // An answered call activates audio before home has answered, while the
    // app still shows it ringing. Only a fallback to app audio ignores it.
    func provider(_ provider: CXProvider, didActivate audioSession: AVAudioSession) {
        guard let call, call.started, call.start.route != .app else { return }
        call.start.activate()
        guard call.start.route == .system else { return }
        voice?.didActivate()
        syncMute()
    }

    func provider(_ provider: CXProvider, didDeactivate audioSession: AVAudioSession) {
        guard call?.start.route == .system else { return }
        voice?.didDeactivate()
    }
}

/// Background time held for one piece of work, given back when it is done
/// or when iOS says the time is up.
private final class BackgroundTime {
    private var id = UIBackgroundTaskIdentifier.invalid

    init(name: String) {
        id = UIApplication.shared.beginBackgroundTask(withName: name) { [weak self] in self?.end() }
    }

    func end() {
        guard id != .invalid else { return }
        UIApplication.shared.endBackgroundTask(id)
        id = .invalid
    }
}
