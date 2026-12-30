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
        var startHeld = false
        var connectedAt: Date?
        var held = false
        var holdRequest: UUID?
        var obsoleteHolds: Set<UUID> = []
        var muted = false
        var muteRequest: UUID?
        var obsoleteMutes: Set<UUID> = []
        var ending: Task<Bool, Never>?
        let start = SystemCallStart()
    }
    /// Calls the app and the system share once started or answered (up to 2).
    private var calls: [UUID: Call] = [:]
    /// Incoming calls the system shows and still rings.
    private var ringing: Set<UUID> = []
    /// Answers or declines on the system's screen, waiting for live status.
    private enum Action { case answer, decline }
    private var pending: [UUID: Action] = [:]
    private var pendingHoldCurrent: [UUID: Bool] = [:]
    private var pendingTimers: [UUID: Task<Void, Never>] = [:]
    private var expiry: Task<Void, Never>?
    private var expiryDate: Date?
    private var background = UIBackgroundTaskIdentifier.invalid
    /// Calls whose name on the system's screen carries a text, with the name
    /// alone: the text is for the ringing screen, the call goes on without it.
    private var texted: [UUID: CXCallUpdate] = [:]
    /// The ringtone a push asked for, while its call is being reported.
    private var pushedSound: String?
    /// Focus or a block list kept the system from ringing the last call: the app doesn't ring it either.
    private(set) var refusedQuietly = false
    /// Whether CallKit currently holds an activated audio session.
    private var audioActivated = false

    private func shortID(_ id: UUID) -> String {
        String(id.uuidString.prefix(4))
    }

    private func trace(_ message: String, error: Bool = false) {
        if error {
            Self.log.error("\(message, privacy: .public)")
        } else {
            Self.log.notice("\(message, privacy: .public)")
        }
    }

    /// A call ringing on the system's screen, or answered or declined there
    /// and not yet sent home, needs live status even in the background.
    /// Calls under way keep it by their phase.
    var holdsCall: Bool { !ringing.isEmpty || !pending.isEmpty }

    init(names: NameBook) {
        self.names = names
        let config = CXProviderConfiguration()
        config.supportsVideo = false
        config.maximumCallGroups = 2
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
        for id in ringing {
            dropText(id)
            provider.reportCall(with: id, endedAt: Date(), reason: .failed)
        }
        ringing.removeAll()
        for id in Array(calls.keys) { end(id, reason: .failed) }
        dropPending()
        audioActivated = false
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
        let matched: UUID? = {
            if case let .call(push) = pushed {
                return center.systemCalls.systemID(cardID: push.cardID, recordID: push.recordID)
            }
            return center.systemCalls.currentID
        }()
        if !commands.reportsCall, let current = matched {
            if ringing.contains(current) || calls[current]?.started == true {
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

    private func update(number: String, name: String, text: String? = nil) -> CXCallUpdate {
        let update = CXCallUpdate()
        if !number.isEmpty { update.remoteHandle = CXHandle(type: .phoneNumber, value: number) }
        update.localizedCallerName = systemCallerName(number.isEmpty ? name : names.name(number, server: name), text: text)
        update.hasVideo = false
        update.supportsDTMF = true
        update.supportsHolding = true
        update.supportsGrouping = false
        update.supportsUngrouping = false
        return update
    }

    private func dropText(_ id: UUID) {
        if let plain = texted.removeValue(forKey: id) { provider.reportCall(with: id, updated: plain) }
    }

    private func observerSummary() -> String {
        let obs = controller.callObserver.calls
        let items = obs.map { "o:\($0.isOutgoing ? 1 : 0)/c:\($0.hasConnected ? 1 : 0)/h:\($0.isOnHold ? 1 : 0)/e:\($0.hasEnded ? 1 : 0)" }
        return "count=\(obs.count)[\(items.joined(separator: ","))]"
    }

    private func report(_ id: UUID, number: String, name: String, text: String? = nil, again: Bool = false) {
        if !again {
            useRingtone(pushedSound)
            ringing.insert(id)
            if text != nil { texted[id] = update(number: number, name: name) }
            refusedQuietly = false
        }
        trace("report incoming id=\(shortID(id)) again=\(again) calls=\(calls.count) ringing=\(ringing.count) observer=\(observerSummary())")
        #if targetEnvironment(simulator)
        // The simulator has no incoming-call screen: iOS ends every call reported
        // to it two seconds later, which would read as a decline. There the app
        // rings and answers by itself, as when the system refuses a call.
        let failure = NSError(domain: CXErrorCodeIncomingCallError.errorDomain,
                              code: CXErrorCodeIncomingCallError.Code.unknown.rawValue)
        Task { @MainActor [weak self] in self?.reported(id, failure: failure, again: again) }
        #else
        provider.reportNewIncomingCall(with: id, update: update(number: number, name: name, text: text)) { [weak self] error in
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
        trace("incoming refused id=\(shortID(id)) domain=\(failure.domain) code=\(failure.code)", error: true)
        guard ringing.remove(id) != nil else { return }
        texted[id] = nil
        refusedQuietly = code == .filteredByDoNotDisturb || code == .filteredByBlockList
        dropPending(id)
        center?.systemCalls.reportFailed(id)
        settle()
    }

    /// The push's ringtone, else the owner's setting. A sound missing from the
    /// app leaves the iPhone's own ringtone.
    private func useRingtone(_ pushed: String?) {
        guard calls.isEmpty else { return }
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

    func requestAnswer(_ id: UUID, holdCurrent: Bool = true) async -> Bool {
        guard ringing.contains(id) else { return false }
        pendingHoldCurrent[id] = holdCurrent
        do {
            try await controller.request(CXTransaction(action: CXAnswerCallAction(call: id)))
            return true
        } catch {
            pendingHoldCurrent.removeValue(forKey: id)
            Self.log.error("answer request refused code=\((error as NSError).code)")
            return false
        }
    }

    /// Whether the system has this call as one under way.
    func shows(_ id: UUID) -> Bool { calls[id]?.started == true }

    func requestHoldAndAccept(activeID: UUID, waitingID: UUID) async -> Bool {
        guard ringing.contains(waitingID), calls[activeID]?.started == true else { return false }
        let holdAction = CXSetHeldCallAction(call: activeID, onHold: true)
        registerHoldRequest(holdAction.uuid, callID: activeID)
        let tx = CXTransaction(actions: [
            holdAction,
            CXAnswerCallAction(call: waitingID),
        ])
        do {
            try await controller.request(tx)
            return true
        } catch {
            clearHoldRequest(holdAction.uuid, callID: activeID)
            trace("hold+accept refused active=\(shortID(activeID)) waiting=\(shortID(waitingID)) code=\((error as NSError).code)", error: true)
        }
        guard calls[activeID]?.started == true, ringing.contains(waitingID) else { return false }
        trace("hold+accept fallback sequential active=\(shortID(activeID)) waiting=\(shortID(waitingID))")
        let seqHold = CXSetHeldCallAction(call: activeID, onHold: true)
        registerHoldRequest(seqHold.uuid, callID: activeID)
        do {
            try await controller.request(CXTransaction(action: seqHold))
        } catch {
            clearHoldRequest(seqHold.uuid, callID: activeID)
            trace("hold+accept sequential hold refused active=\(shortID(activeID)) code=\((error as NSError).code)", error: true)
            return false
        }
        guard ringing.contains(waitingID) else { return false }
        do {
            try await controller.request(CXTransaction(action: CXAnswerCallAction(call: waitingID)))
            return true
        } catch {
            trace("hold+accept sequential answer refused waiting=\(shortID(waitingID)) code=\((error as NSError).code)", error: true)
            return false
        }
    }

    func requestEndAndAccept(activeID: UUID, waitingID: UUID) async -> Bool {
        guard ringing.contains(waitingID), calls[activeID]?.started == true else { return false }
        let tx = CXTransaction(actions: [
            CXEndCallAction(call: activeID),
            CXAnswerCallAction(call: waitingID),
        ])
        do {
            try await controller.request(tx)
            return true
        } catch {
            trace("end+accept refused active=\(shortID(activeID)) waiting=\(shortID(waitingID)) code=\((error as NSError).code)", error: true)
        }
        guard calls[activeID]?.started == true, ringing.contains(waitingID) else { return false }
        trace("end+accept fallback sequential active=\(shortID(activeID)) waiting=\(shortID(waitingID))")
        do {
            try await controller.request(CXTransaction(action: CXEndCallAction(call: activeID)))
        } catch {
            trace("end+accept sequential end refused active=\(shortID(activeID)) code=\((error as NSError).code)", error: true)
            return false
        }
        guard ringing.contains(waitingID) else { return false }
        do {
            try await controller.request(CXTransaction(action: CXAnswerCallAction(call: waitingID)))
            return true
        } catch {
            trace("end+accept sequential answer refused waiting=\(shortID(waitingID)) code=\((error as NSError).code)", error: true)
            return false
        }
    }

    func requestEnd(id: UUID) async -> Bool {
        guard calls[id]?.started == true else { return false }
        do {
            try await controller.request(CXTransaction(action: CXEndCallAction(call: id)))
            return true
        } catch {
            Self.log.error("end request refused code=\((error as NSError).code)")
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
        dropText(id)
        provider.reportCall(with: id, endedAt: Date(), reason: .failed)
        center?.systemCalls.reportFailed(id)
        settle()
        host?.answerRefused()
    }

    /// Home could not answer: the system's call ends and the app rings it as in phase 3.
    private func answerFailed(_ id: UUID) {
        if calls[id] != nil { end(id, reason: .failed) }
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
        dropText(id)
        let microphone = host?.microphoneAllowed == true
        do {
            guard microphone else { throw APIError.rejected("没有麦克风权限") }
            if !audioActivated { try voice.prepareSystemCall() }
        } catch {
            Self.log.error("system answer failed before reaching home microphone=\(microphone)")
            action.fail()
            provider.reportCall(with: id, endedAt: Date(), reason: .failed)
            center.systemCalls.reportFailed(id)
            settle()
            if !microphone { host?.microphoneMissing() }
            return
        }
        let entry = Call(id: id, name: "", started: true)
        calls[id] = entry
        action.fulfill()
        let update = CXCallUpdate()
        update.supportsHolding = true
        update.supportsDTMF = true
        update.supportsGrouping = false
        update.supportsUngrouping = false
        provider.reportCall(with: id, updated: update)
        trace("perform answer id=\(shortID(id)) calls=\(calls.count) ringing=\(ringing.count) audioActivated=\(audioActivated) observer=\(observerSummary())")
        entry.start.accept()
        if audioActivated { entry.start.activate() }
        host?.systemAnswering()
        wait(id, .answer)
    }

    private func wait(_ id: UUID, _ action: Action) {
        pending[id] = action
        pendingTimers[id]?.cancel()
        pendingTimers[id] = Task { [weak self] in
            do { try await Task.sleep(for: Self.pendingLimit) } catch { return }
            guard let self, let pendingAction = self.pending[id] else { return }
            Self.log.notice("no live status for a system \(pendingAction == .answer ? "answer" : "decline", privacy: .public)")
            self.dropPending(id)
            if pendingAction == .answer { self.answerFailed(id) } else { self.settle() }
        }
        resumePending()
        settle()
    }

    private func dropPending(_ id: UUID? = nil) {
        if let id {
            pending.removeValue(forKey: id)
            pendingHoldCurrent.removeValue(forKey: id)
            pendingTimers.removeValue(forKey: id)?.cancel()
            return
        }
        pending.removeAll()
        pendingHoldCurrent.removeAll()
        for timer in pendingTimers.values { timer.cancel() }
        pendingTimers.removeAll()
    }

    /// Sends an answer or decline from the system's screen home once the live
    /// status shows that call ringing. A push can wake the app well before that.
    private func resumePending() {
        guard let center else { return }
        for (id, action) in Array(pending) {
            let isWaiting: Bool = {
                guard let waiting = center.waitingCall else { return false }
                return center.systemCalls.systemID(cardID: waiting.cardID, recordID: waiting.call.recordId) == id
            }()
            let isPrimaryRinging: Bool = {
                guard case let .ringing(cardID, call, _, _) = center.phase else { return false }
                if let key = center.systemCalls.callKey(for: id) {
                    return key.cardID == cardID && key.recordID == call.recordId
                }
                return center.systemCalls.ringingID == id
            }()
            guard isWaiting || isPrimaryRinging else {
                if center.systemCalls.callKey(for: id) == nil && center.systemCalls.currentID != id {
                    dropPending(id)
                    if calls[id] != nil { end(id, reason: .failed) }
                }
                continue
            }
            let hold = pendingHoldCurrent.removeValue(forKey: id) ?? true
            dropPending(id)
            switch action {
            case .answer:
                let task: Task<Void, Never>?
                if isWaiting {
                    task = center.beginAnswerWaiting(holdCurrent: hold) { [weak self] in
                        guard let self else { throw CancellationError() }
                        try await self.waitForStart(id)
                    }
                } else {
                    task = center.beginAnswer { [weak self] in
                        guard let self else { throw CancellationError() }
                        try await self.waitForStart(id)
                    }
                }
                guard let task else {
                    answerFailed(id)
                    continue
                }
                Task { [weak self] in
                    await task.value
                    // Home refused the answer and the call still rings there.
                    guard let self, self.center === center else { return }
                    let stillRinging: Bool = {
                        if let waiting = center.waitingCall,
                           center.systemCalls.systemID(cardID: waiting.cardID, recordID: waiting.call.recordId) == id {
                            return true
                        }
                        if case let .ringing(cardID, call, _, _) = center.phase,
                           center.systemCalls.systemID(cardID: cardID, recordID: call.recordId) == id {
                            return true
                        }
                        return false
                    }()
                    if stillRinging { self.answerFailed(id) }
                }
            case .decline:
                // The declined call no longer holds background time for the app.
                // Hold some until home has heard, or iOS may suspend the app with
                // the request unsent and home keeps ringing.
                let awake = BackgroundTime(name: "system-decline")
                Task {
                    if isWaiting { await center.declineWaiting() }
                    else { await center.decline() }
                    awake.end()
                }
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
        var holdsFirst: [(UUID, Bool)] = []
        var holdsForStarting: [UUID] = []
        var unholdsAfter: [(UUID, Bool)] = []
        var rest: [SystemCallCommand] = []
        for command in commands {
            switch command {
            case let .setHeld(id, true):
                if calls[id]?.started == true {
                    holdsFirst.append((id, true))
                } else {
                    holdsForStarting.append(id)
                }
            case let .setHeld(id, false):
                unholdsAfter.append((id, false))
            default:
                rest.append(command)
            }
        }
        // Dispatch holds before any start/unhold commands so CallKit frees the active leg first.
        if !holdsFirst.isEmpty {
            syncHolds(holdsFirst)
        }
        for command in rest {
            switch command {
            case let .incoming(id, number, name, text):
                report(id, number: number, name: name, text: text)
            case let .update(id, number, name, text):
                // Some versions of iOS leave a ringing call's name as it was first
                // reported. The app's own page shows the text all the same.
                texted[id] = text == nil ? nil : update(number: number, name: name)
                provider.reportCall(with: id, updated: update(number: number, name: name, text: text))
            case let .answer(id):
                requestAnswer(id)
            case let .start(id, number, name, _):
                // Even a call answered in the app after the system refused it is
                // registered as a start. The provider never initiates a second
                // dial or answer at the gateway.
                calls[id] = Call(id: id, name: names.name(number, server: name))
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
                        self?.trace("start refused id=\(self?.shortID(id) ?? "?") code=\(code)", error: true)
                        self?.failed(id)
                    }
                }
                #endif
            case let .connected(id):
                guard calls[id] != nil else { continue }
                let date = Date()
                calls[id]?.connectedAt = date
                if calls[id]?.started == true { provider.reportOutgoingCall(with: id, connectedAt: date) }
            case .setHeld:
                break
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
                    dropText(id)
                    provider.reportCall(with: id, endedAt: Date(), reason: ended)
                } else {
                    end(id, reason: ended)
                }
            }
        }
        var lateHolds: [(UUID, Bool)] = []
        for id in holdsForStarting {
            if let entry = calls[id] {
                if entry.started {
                    lateHolds.append((id, true))
                } else {
                    calls[id]?.startHeld = true
                }
            }
        }
        if !lateHolds.isEmpty {
            syncHolds(lateHolds)
        }
        if !unholdsAfter.isEmpty {
            syncHolds(unholdsAfter)
        }
        syncMute()
        resumePending()
        settle()
    }

    // Keep the decision even when CallKit refuses before permission returns.
    func waitForStart(_ targetID: UUID? = nil) async throws {
        guard let center else { throw CancellationError() }
        let entry: Call? = targetID.flatMap { calls[$0] } ?? calls.values.first { $0.start.route == nil } ?? calls.values.first
        guard let entry else { throw CancellationError() }
        try await center.prepareAudio(using: entry.start) {
            // Retire a call that never activated system audio. SystemCalls
            // retains the UUID until end, so .active cannot submit another start.
            self.trace("waitForStart fallback id=\(self.shortID(entry.id)) started=\(self.calls[entry.id]?.started == true)")
            self.end(entry.id, reason: .failed)
        }
        guard entry.start.route == .app || owns(entry.id) else { throw CancellationError() }
    }

    private func owns(_ id: UUID) -> Bool {
        guard let entry = calls[id], entry.start.route != .app else { return false }
        return center?.systemCalls.contains(id) == true
    }

    private func end(_ id: UUID, reason: CXCallEndedReason) {
        guard let entry = calls.removeValue(forKey: id) else { return }
        entry.start.cancel()
        if calls.isEmpty {
            audioActivated = false
            voice?.didDeactivate()
        }
        if entry.started { provider.reportCall(with: id, endedAt: Date(), reason: reason) }
    }

    private func failed(_ id: UUID) {
        guard let entry = calls[id] else { return }
        entry.start.refuse()
    }

    func providerDidReset(_ provider: CXProvider) {
        center?.cancelContinuedRedial()
        trace("providerDidReset calls=\(calls.count) ringing=\(ringing.count) pending=\(pending.count)")
        let lost = ringing
        ringing.removeAll()
        texted.removeAll()
        for id in lost { center?.systemCalls.reportFailed(id) }
        for (id, action) in pending where action == .answer { center?.systemCalls.reportFailed(id) }
        dropPending()
        audioActivated = false
        defer { settle() }
        let existing = Array(calls.values)
        guard !existing.isEmpty else { return }
        var toEnd: [UUID] = []
        for entry in existing {
            guard entry.start.providerReset() else {
                calls[entry.id]?.started = false
                continue
            }
            entry.start.cancel()
            calls.removeValue(forKey: entry.id)
            toEnd.append(entry.id)
        }
        if calls.isEmpty { voice?.didDeactivate() }
        if let center {
            for id in toEnd { Task { await center.providerReset(id) } }
        }
    }

    func provider(_ provider: CXProvider, timedOutPerforming action: CXAction) {
        if let start = action as? CXStartCallAction { failed(start.callUUID) }
        if let mute = action as? CXSetMutedCallAction { rejectMute(mute.uuid, callID: mute.callUUID) }
        if let hold = action as? CXSetHeldCallAction { clearHoldRequest(hold.uuid, callID: hold.callUUID) }
    }

    func provider(_ provider: CXProvider, perform action: CXStartCallAction) {
        let id = action.callUUID
        guard let entry = calls[id], let voice, owns(id), !entry.started else { action.fail(); return }
        do { if !audioActivated { try voice.prepareSystemCall() } }
        catch {
            action.fail()
            failed(id)
            return
        }
        calls[id]?.started = true
        action.fulfill()
        trace("perform start id=\(shortID(id)) calls=\(calls.count) audioActivated=\(audioActivated) startHeld=\(calls[id]?.startHeld == true) observer=\(observerSummary())")
        entry.start.accept()
        if audioActivated { entry.start.activate() }
        let update = CXCallUpdate()
        update.localizedCallerName = entry.name
        update.supportsDTMF = true
        update.supportsHolding = true
        update.supportsGrouping = false
        update.supportsUngrouping = false
        provider.reportCall(with: id, updated: update)
        provider.reportOutgoingCall(with: id, startedConnectingAt: entry.connectedAt)
        // Taking over from the assistant can produce start + connected in one update.
        if let date = entry.connectedAt { provider.reportOutgoingCall(with: id, connectedAt: date) }
        if calls[id]?.startHeld == true {
            calls[id]?.startHeld = false
            syncHolds([(id, true)])
        }
        syncMute()
    }

    func provider(_ provider: CXProvider, perform action: CXEndCallAction) {
        center?.cancelContinuedRedial()
        let id = action.callUUID
        trace("perform end id=\(shortID(id)) calls=\(calls.count) ringing=\(ringing.count) isRinging=\(ringing.contains(id)) observer=\(observerSummary())")
        if ringing.remove(id) != nil {
            // Declined on the system's screen. Home hands it to the AI or hangs up.
            dropText(id)
            action.fulfill()
            if center?.systemCalls.systemDeclined(id) == true { wait(id, .decline) } else { settle() }
            return
        }
        if pending[id] == .answer, let entry = calls.removeValue(forKey: id) {
            // Hung up before the answer reached home: decline it there instead.
            entry.start.cancel()
            if calls.isEmpty {
                audioActivated = false
                voice?.didDeactivate()
            }
            action.fulfill()
            wait(id, .decline)
            return
        }
        guard let center, let entry = calls[id], entry.start.route != .app else { action.fail(); return }
        let result: Task<Bool, Never>
        if let ending = entry.ending {
            // Asked twice, it must not end the call that is being answered since.
            result = ending
        } else if let key = center.systemCalls.callKey(for: id),
           let live = center.liveCall(cardID: key.cardID, recordID: key.recordID) {
            result = center.endCall(cardID: key.cardID, generation: live.generation)
        } else if center.systemCalls.contains(id) && center.systemCalls.callKey(for: id) == nil {
            result = center.endCall()
        } else {
            trace("perform end stale id=\(shortID(id)) ignored")
            calls.removeValue(forKey: id)
            entry.start.cancel()
            if calls.isEmpty {
                audioActivated = false
                voice?.didDeactivate()
            }
            action.fulfill()
            return
        }
        calls[id]?.ending = result
        Task {
            let success = await result.value
            if !success { calls[id]?.ending = nil }
            guard !action.isComplete else { return }
            if success { action.fulfill() } else { action.fail() }
        }
    }

    private func clearHoldRequest(_ request: UUID, callID: UUID) {
        guard calls[callID]?.holdRequest == request else { return }
        calls[callID]?.holdRequest = nil
        calls[callID]?.obsoleteHolds.insert(request)
    }

    /// Syncs one or more hold transitions to CallKit with holds always preceding
    /// unholds. Bundled swaps run in a single transaction first and fall back to
    /// strict sequential hold-then-unhold if CallKit refuses the combined transaction.
    private func syncHolds(_ raw: [(UUID, Bool)]) {
        let ordered = raw.filter { $0.1 } + raw.filter { !$0.1 }
        var actions: [CXSetHeldCallAction] = []
        for (id, onHold) in ordered {
            guard let entry = calls[id], entry.started else { continue }
            if entry.held == onHold {
                center?.systemCalls.systemHeld(id, onHold: onHold)
                if !onHold && audioActivated { voice?.ensureSystemActive() }
                continue
            }
            let action = CXSetHeldCallAction(call: id, onHold: onHold)
            registerHoldRequest(action.uuid, callID: id)
            actions.append(action)
        }
        guard !actions.isEmpty else { return }
        let submitted = actions.map { (uuid: $0.uuid, callID: $0.callUUID) }
        let hasUnhold = actions.contains { !$0.isOnHold }
        let tx = CXTransaction(actions: actions)
        controller.request(tx) { [weak self] error in
            Task { @MainActor in
                guard let self else { return }
                if let error {
                    self.trace("syncHolds refused count=\(submitted.count) code=\((error as NSError).code)", error: true)
                    for item in submitted {
                        self.clearHoldRequest(item.uuid, callID: item.callID)
                    }
                    // If a combined [hold, unhold] transaction was refused, apply sequentially
                    // (hold first, await completion, then unhold) so CallKit never rejects unhold.
                    if submitted.count > 1 {
                        await self.syncHoldsSequentially(ordered)
                    }
                } else if hasUnhold && self.audioActivated {
                    self.voice?.ensureSystemActive()
                }
            }
        }
    }

    private func registerHoldRequest(_ request: UUID, callID: UUID) {
        calls[callID]?.holdRequest = request
        Task { [weak self] in
            try? await Task.sleep(for: .seconds(5))
            self?.clearHoldRequest(request, callID: callID)
        }
    }

    private func syncHoldsSequentially(_ ordered: [(UUID, Bool)]) async {
        for (id, onHold) in ordered {
            guard let entry = calls[id], entry.started, entry.held != onHold else { continue }
            let action = CXSetHeldCallAction(call: id, onHold: onHold)
            registerHoldRequest(action.uuid, callID: id)
            do {
                try await controller.request(CXTransaction(action: action))
                if !onHold && audioActivated { voice?.ensureSystemActive() }
            } catch {
                trace("syncHold sequential refused id=\(shortID(id)) onHold=\(onHold) code=\((error as NSError).code)", error: true)
                clearHoldRequest(action.uuid, callID: id)
            }
        }
    }

    private func hasPendingAnswer(excluding id: UUID) -> Bool {
        provider.pendingTransactions.contains { tx in
            tx.actions.contains { ($0 as? CXAnswerCallAction).map { $0.callUUID != id } ?? false }
        }
    }

    func provider(_ provider: CXProvider, perform action: CXSetHeldCallAction) {
        let id = action.callUUID
        guard let center, owns(id) else { action.fail(); return }
        guard calls[id]?.obsoleteHolds.contains(action.uuid) != true else { action.fail(); return }
        let external = calls[id]?.holdRequest != action.uuid
        if external, let previous = calls[id]?.holdRequest { calls[id]?.obsoleteHolds.insert(previous) }
        calls[id]?.holdRequest = nil
        calls[id]?.held = action.isOnHold
        center.systemCalls.systemHeld(id, onHold: action.isOnHold)
        let pairedWithAnswer = action.isOnHold && hasPendingAnswer(excluding: id)
        action.fulfill()
        trace("perform setHeld id=\(shortID(id)) onHold=\(action.isOnHold) external=\(external) paired=\(pairedWithAnswer) calls=\(calls.count) observer=\(observerSummary())")
        if !action.isOnHold && audioActivated {
            voice?.ensureSystemActive()
        }
        if pairedWithAnswer {
            return
        }
        guard external, let key = center.systemCalls.callKey(for: id),
              let live = center.liveCall(cardID: key.cardID, recordID: key.recordID) else { return }
        if (live.state == "held") != action.isOnHold {
            _ = center.setHeld(action.isOnHold, cardID: key.cardID, generation: live.generation)
        }
    }

    private func activeCallID() -> UUID? {
        calls.values.first { $0.start.route == .system && !$0.held }?.id
            ?? calls.values.first { $0.start.route == .system }?.id
    }

    private func rejectMute(_ request: UUID, callID: UUID) {
        guard calls[callID]?.muteRequest == request else { return }
        calls[callID]?.muteRequest = nil
        calls[callID]?.obsoleteMutes.insert(request)
        center?.rejectSystemMute()
    }

    private func syncMute() {
        guard let center, let id = activeCallID(), let entry = calls[id],
              entry.start.route == .system, entry.muteRequest == nil else { return }
        if entry.muted == center.requestedMute {
            if center.muted != entry.muted { center.confirmSystemMute(entry.muted) }
            return
        }
        let action = CXSetMutedCallAction(call: id, muted: center.requestedMute)
        let request = action.uuid
        calls[id]?.muteRequest = request
        Task { [weak self] in
            try? await Task.sleep(for: .seconds(5))
            self?.rejectMute(request, callID: id)
        }
        controller.request(CXTransaction(action: action)) { [weak self] error in
            if error != nil {
                Task { @MainActor in
                    self?.rejectMute(request, callID: id)
                }
            }
        }
    }

    func provider(_ provider: CXProvider, perform action: CXSetMutedCallAction) {
        let id = action.callUUID
        guard let center, owns(id) else { action.fail(); return }
        guard calls[id]?.obsoleteMutes.contains(action.uuid) != true else { action.fail(); return }
        let external = calls[id]?.muteRequest != action.uuid
        if external, let previous = calls[id]?.muteRequest { calls[id]?.obsoleteMutes.insert(previous) }
        calls[id]?.muteRequest = nil
        calls[id]?.muted = action.isMuted
        center.confirmSystemMute(action.isMuted, external: external)
        action.fulfill()
        syncMute()
    }

    func provider(_ provider: CXProvider, perform action: CXPlayDTMFCallAction) {
        guard let center, owns(action.callUUID), calls[action.callUUID]?.held != true,
              !action.digits.isEmpty,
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
        audioActivated = true
        trace("didActivate calls=\(calls.count) observer=\(observerSummary())")
        var systemReady = false
        for id in Array(calls.keys) {
            guard let entry = calls[id], entry.started, entry.start.route != .app else { continue }
            entry.start.activate()
            if entry.start.route == .system { systemReady = true }
        }
        guard systemReady else { return }
        voice?.didActivate()
        syncMute()
    }

    func provider(_ provider: CXProvider, didDeactivate audioSession: AVAudioSession) {
        audioActivated = false
        trace("didDeactivate calls=\(calls.count) observer=\(observerSummary())")
        guard calls.values.contains(where: { $0.start.route == .system }) else { return }
        voice?.didDeactivate()
    }
}

/// Background time held for one piece of work, given back when it is done
/// or when iOS says the time is up.
final class BackgroundTime {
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
