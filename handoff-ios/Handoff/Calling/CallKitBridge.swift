import AVFAudio
import CallKit
import HandoffKit
import os
import UIKit

// The provider's delegate queue is the main queue, shared with CallCenter.
// Free-account (`main`) bridge: tracks up to two active/held calls in CallKit.
// Ringing/waiting incoming calls are shown and answered in-app (no PushKit/VoIP).
@MainActor final class CallKitBridge: NSObject, @preconcurrency CXProviderDelegate {
    private static let log = Logger(subsystem: Bundle.main.bundleIdentifier ?? "app.phonehandoff.ios", category: "callkit")
    private let provider: CXProvider
    private let controller = CXCallController(queue: .main)
    private let center: CallCenter
    private let voice: VoiceEngine
    private let names: NameBook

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
    private var calls: [UUID: Call] = [:]
    private var latestStartID: UUID?
    private var audioActivated = false

    init(center: CallCenter, voice: VoiceEngine, names: NameBook) {
        self.center = center
        self.voice = voice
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

    func invalidate() {
        for id in Array(calls.keys) { end(id, reason: .failed) }
        audioActivated = false
        provider.invalidate()
    }

    func apply(_ commands: [SystemCallCommand]) {
        for command in commands {
            switch command {
            case let .start(id, number, name, _):
                // Even an answered incoming call is registered as a start. The
                // provider never initiates a second dial or answer at the gateway.
                var next = Call(id: id, name: names.name(number, server: name))
                if audioActivated { next.start.activate() }
                calls[id] = next
                latestStartID = id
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
            case let .connected(id):
                guard calls[id] != nil else { continue }
                let date = Date()
                calls[id]?.connectedAt = date
                if calls[id]?.started == true { provider.reportOutgoingCall(with: id, connectedAt: date) }
            case let .setHeld(id, onHold):
                guard var call = calls[id] else { continue }
                if !call.started {
                    call.startHeld = onHold
                    calls[id] = call
                    continue
                }
                guard call.held != onHold else { continue }
                let action = CXSetHeldCallAction(call: id, onHold: onHold)
                let request = action.uuid
                if let previous = call.holdRequest { call.obsoleteHolds.insert(previous) }
                call.holdRequest = request
                calls[id] = call
                Task { [weak self] in
                    try? await Task.sleep(for: .seconds(5))
                    self?.clearHoldRequest(request, callID: id)
                }
                controller.request(CXTransaction(action: action)) { [weak self] error in
                    guard let error else { return }
                    let code = (error as NSError).code
                    Task { @MainActor in
                        Self.log.error("setHeld refused code=\(code)")
                        self?.clearHoldRequest(request, callID: id)
                    }
                }
            case let .end(id, reason):
                // CXCallEndedReason has no local case. The gateway is already
                // done here, so don't submit a second hangup transaction.
                switch reason {
                case .local, .remote: end(id, reason: .remoteEnded)
                case .unanswered: end(id, reason: .unanswered)
                case .elsewhere: end(id, reason: .answeredElsewhere)
                }
            }
        }
        syncMute()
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

    // Keep the decision even when CallKit refuses before permission returns.
    func waitForStart() async throws {
        guard let id = latestStartID, let call = calls[id] else { throw CancellationError() }
        try await center.prepareAudio(using: call.start) {
            // Retire a fulfilled start that never activated audio. SystemCalls
            // retains the UUID until end, so .active cannot submit another start.
            Self.log.notice("start fell back to app audio started=\(self.calls[id]?.started == true)")
            self.end(id, reason: .failed)
        }
        guard call.start.route == .app || owns(id) else { throw CancellationError() }
    }

    private func owns(_ id: UUID) -> Bool {
        guard let call = calls[id], call.start.route != .app else { return false }
        return center.systemCalls.contains(id)
    }

    private func end(_ id: UUID, reason: CXCallEndedReason) {
        guard let call = calls.removeValue(forKey: id) else { return }
        if latestStartID == id { latestStartID = calls.keys.first }
        call.start.cancel()
        if calls.isEmpty {
            audioActivated = false
            voice.didDeactivate()
        }
        if call.started { provider.reportCall(with: id, endedAt: Date(), reason: reason) }
    }

    private func failed(_ id: UUID) {
        calls[id]?.start.refuse()
    }

    private func clearHoldRequest(_ request: UUID, callID: UUID) {
        guard calls[callID]?.holdRequest == request else { return }
        calls[callID]?.holdRequest = nil
        calls[callID]?.obsoleteHolds.insert(request)
    }

    func providerDidReset(_ provider: CXProvider) {
        center.cancelContinuedRedial()
        let removed = calls
        calls.removeAll()
        latestStartID = nil
        audioActivated = false
        let hadSystemCall = removed.values.contains { $0.start.providerReset() }
        for call in removed.values { call.start.cancel() }
        if hadSystemCall {
            voice.didDeactivate()
            for id in removed.keys {
                Task { await center.providerReset(id) }
            }
        }
    }

    func provider(_ provider: CXProvider, timedOutPerforming action: CXAction) {
        if let start = action as? CXStartCallAction { failed(start.callUUID) }
        if let mute = action as? CXSetMutedCallAction { rejectMute(mute.uuid) }
        if let hold = action as? CXSetHeldCallAction { clearHoldRequest(hold.uuid, callID: hold.callUUID) }
    }

    func provider(_ provider: CXProvider, perform action: CXStartCallAction) {
        let id = action.callUUID
        guard let call = calls[id], owns(id), !call.started else { action.fail(); return }
        if !audioActivated {
            do { try voice.prepareSystemCall() }
            catch {
                action.fail()
                failed(id)
                return
            }
        }
        calls[id]?.started = true
        action.fulfill()
        call.start.accept()
        let update = CXCallUpdate()
        update.localizedCallerName = call.name
        update.supportsDTMF = true
        update.supportsHolding = true
        update.supportsGrouping = false
        update.supportsUngrouping = false
        provider.reportCall(with: id, updated: update)
        provider.reportOutgoingCall(with: id, startedConnectingAt: call.connectedAt)
        // Taking over from the assistant can produce start + connected in one update.
        if let date = call.connectedAt { provider.reportOutgoingCall(with: id, connectedAt: date) }
        if call.startHeld {
            calls[id]?.startHeld = false
            apply([.setHeld(id, onHold: true)])
        }
        syncMute()
    }

    func provider(_ provider: CXProvider, perform action: CXSetHeldCallAction) {
        let id = action.callUUID
        guard var call = calls[id], owns(id) else { action.fail(); return }
        guard !call.obsoleteHolds.contains(action.uuid) else { action.fail(); return }
        let external = call.holdRequest != action.uuid
        if external, let previous = call.holdRequest { call.obsoleteHolds.insert(previous) }
        call.holdRequest = nil
        call.held = action.isOnHold
        calls[id] = call
        center.systemCalls.systemHeld(id, onHold: action.isOnHold)
        action.fulfill()
        if external, let key = center.systemCalls.callKey(for: id) {
            Task {
                _ = await center.setHeld(action.isOnHold, cardID: key.cardID, generation: nil).value
            }
        }
    }

    func provider(_ provider: CXProvider, perform action: CXEndCallAction) {
        center.cancelContinuedRedial()
        let id = action.callUUID
        guard owns(id), let entry = calls[id] else { action.fail(); return }
        let result: Task<Bool, Never>
        if let ending = entry.ending {
            // Asked twice, it must not end the call that is being answered since.
            result = ending
        } else if let key = center.systemCalls.callKey(for: id) {
            guard let live = center.liveCall(cardID: key.cardID, recordID: key.recordID) else {
                // Already over at home: ending it must not end another call.
                calls.removeValue(forKey: id)
                if latestStartID == id { latestStartID = calls.keys.first }
                entry.start.cancel()
                if calls.isEmpty {
                    audioActivated = false
                    voice.didDeactivate()
                }
                action.fulfill()
                return
            }
            result = center.endCall(cardID: key.cardID, generation: live.generation)
        } else {
            result = center.endCall()
        }
        calls[id]?.ending = result
        Task {
            let success = await result.value
            if !success { calls[id]?.ending = nil }
            guard !action.isComplete else { return }
            if success { action.fulfill() } else { action.fail() }
        }
    }

    private func activeSystemCallID() -> UUID? {
        if case let .active(cid, call) = center.phase,
           let id = center.systemCalls.systemID(cardID: cid, recordID: call.recordId),
           calls[id]?.start.route == .system {
            return id
        }
        return calls.values.first { !$0.held && $0.start.route == .system }?.id
    }

    private func rejectMute(_ request: UUID) {
        for (id, call) in calls where call.muteRequest == request {
            calls[id]?.muteRequest = nil
            calls[id]?.obsoleteMutes.insert(request)
            center.rejectSystemMute()
        }
    }

    private func syncMute() {
        guard let id = activeSystemCallID(), let call = calls[id], call.muteRequest == nil else { return }
        if call.muted == center.requestedMute {
            if center.muted != call.muted { center.confirmSystemMute(call.muted) }
            return
        }
        let action = CXSetMutedCallAction(call: id, muted: center.requestedMute)
        let request = action.uuid
        calls[id]?.muteRequest = request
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
        let id = action.callUUID
        guard var call = calls[id], owns(id) else { action.fail(); return }
        guard !call.obsoleteMutes.contains(action.uuid) else { action.fail(); return }
        let external = call.muteRequest != action.uuid
        if external, let previous = call.muteRequest { call.obsoleteMutes.insert(previous) }
        call.muteRequest = nil
        call.muted = action.isMuted
        calls[id] = call
        center.confirmSystemMute(action.isMuted, external: external)
        action.fulfill()
        syncMute()
    }

    func provider(_ provider: CXProvider, perform action: CXPlayDTMFCallAction) {
        guard owns(action.callUUID), !action.digits.isEmpty,
              action.digits.allSatisfy({ "0123456789*#".contains($0) }) else { action.fail(); return }
        let result = center.sendDigits(action.digits)
        Task {
            let success = await result.value
            guard !action.isComplete else { return }
            if success { action.fulfill() } else { action.fail() }
        }
    }

    func provider(_ provider: CXProvider, didActivate audioSession: AVAudioSession) {
        audioActivated = true
        var activatedAny = false
        for id in Array(calls.keys) where calls[id]?.started == true && owns(id) {
            calls[id]?.start.activate()
            if calls[id]?.start.route == .system { activatedAny = true }
        }
        guard activatedAny else { return }
        voice.didActivate()
        syncMute()
    }

    func provider(_ provider: CXProvider, didDeactivate audioSession: AVAudioSession) {
        audioActivated = false
        guard calls.values.contains(where: { $0.start.route == .system }) else { return }
        voice.didDeactivate()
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
