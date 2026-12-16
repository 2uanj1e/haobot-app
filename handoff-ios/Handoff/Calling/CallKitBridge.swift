import AVFAudio
import CallKit
import HandoffKit
import os
import UIKit

// The provider's delegate queue is the main queue, shared with CallCenter.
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
        var connectedAt: Date?
        var muted = false
        var muteRequest: UUID?
        var obsoleteMutes: Set<UUID> = []
        let start = SystemCallStart()
    }
    private var call: Call?

    init(center: CallCenter, voice: VoiceEngine, names: NameBook) {
        self.center = center
        self.voice = voice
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

    func invalidate() {
        if let call { end(call.id, reason: .failed) }
        provider.invalidate()
    }

    func apply(_ commands: [SystemCallCommand]) {
        for command in commands {
            switch command {
            case let .start(id, number, name, _):
                // Even an answered incoming call is registered as a start. The
                // provider never initiates a second dial or answer at the gateway.
                call = Call(id: id, name: names.name(number, server: name))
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
                guard call?.id == id else { continue }
                let date = Date()
                call?.connectedAt = date
                if call?.started == true { provider.reportOutgoingCall(with: id, connectedAt: date) }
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

    // Keep the decision even when CallKit refuses before permission returns.
    func waitForStart() async throws {
        guard let call else { throw CancellationError() }
        try await center.prepareAudio(using: call.start) {
            // Retire a fulfilled start that never activated audio. SystemCalls
            // retains the UUID until end, so .active cannot submit another start.
            Self.log.notice("start fell back to app audio started=\(self.call?.started == true)")
            self.end(call.id, reason: .failed)
        }
        guard call.start.route == .app || owns(call.id) else { throw CancellationError() }
    }

    private func owns(_ id: UUID) -> Bool {
        guard call?.id == id, call?.start.route != .app else { return false }
        switch center.phase {
        case .connecting, .active: return true
        default: return false
        }
    }

    private func end(_ id: UUID, reason: CXCallEndedReason) {
        guard let call, call.id == id else { return }
        self.call = nil
        call.start.cancel()
        voice.didDeactivate()
        if call.started { provider.reportCall(with: id, endedAt: Date(), reason: reason) }
    }

    private func failed(_ id: UUID) {
        guard let call, call.id == id else { return }
        call.start.refuse()
    }

    func providerDidReset(_ provider: CXProvider) {
        guard let call else { return }
        guard call.start.providerReset() else {
            self.call?.started = false
            return
        }
        call.start.cancel()
        self.call = nil
        voice.didDeactivate()
        Task { await center.providerReset(call.id) }
    }

    func provider(_ provider: CXProvider, timedOutPerforming action: CXAction) {
        if let start = action as? CXStartCallAction { failed(start.callUUID) }
        if let mute = action as? CXSetMutedCallAction { rejectMute(mute.uuid) }
    }

    func provider(_ provider: CXProvider, perform action: CXStartCallAction) {
        let id = action.callUUID
        guard let call, owns(id), !call.started else { action.fail(); return }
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
        guard owns(action.callUUID) else { action.fail(); return }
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
        center.rejectSystemMute()
    }

    private func syncMute() {
        guard let call, call.start.route == .system, call.muteRequest == nil else { return }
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
        guard owns(action.callUUID) else { action.fail(); return }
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
        guard let call, call.started, owns(call.id) else { return }
        call.start.activate()
        guard call.start.route == .system else { return }
        voice.didActivate()
        syncMute()
    }

    func provider(_ provider: CXProvider, didDeactivate audioSession: AVAudioSession) {
        guard call?.start.route == .system else { return }
        voice.didDeactivate()
    }
}
