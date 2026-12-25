import CryptoKit
import Foundation

// One decision per CXStartCallAction. A transaction can fail before the
// microphone prompt returns, or succeed without ever activating audio.
@MainActor public final class SystemCallStart {
    public enum Route: Sendable { case system, app }
    public private(set) var route: Route?
    private let timeout: Duration
    private var accepted = false
    private var activated = false
    private var cancelled = false
    private var waiter: CheckedContinuation<Route, any Error>?
    public var isWaiting: Bool { waiter != nil }

    public init(timeout: Duration = .seconds(2)) { self.timeout = timeout }

    public func accept() {
        accepted = true
        if activated { resolve(.system) }
    }

    public func activate() {
        activated = true
        if accepted { resolve(.system) }
    }

    public func refuse() { resolve(.app) }

    // Only a reset of an established system session should end the call.
    public func providerReset() -> Bool {
        refuse()
        return route == .system
    }

    private func resolve(_ choice: Route) {
        guard !cancelled, route == nil else { return }
        route = choice
        waiter?.resume(returning: choice)
        waiter = nil
    }

    public func cancel() {
        cancelled = true
        waiter?.resume(throwing: CancellationError())
        waiter = nil
    }

    func wait() async throws -> Route {
        try Task.checkCancellation()
        guard !cancelled, waiter == nil else { throw CancellationError() }
        if let route { return route }
        let timer = Task {
            try await Task.sleep(for: timeout)
            refuse()
        }
        defer { timer.cancel() }
        let choice = try await withTaskCancellationHandler {
            try await withCheckedThrowingContinuation { waiter = $0 }
        } onCancel: {
            Task { @MainActor in self.cancel() }
        }
        guard !cancelled, !Task.isCancelled else { throw CancellationError() }
        return choice
    }
}

/// A deterministic version-5 UUID for a card and call record.
public func systemCallID(cardID: String, recordID: Int) -> UUID {
    var b = Array(SHA256.hash(data: Data("handoff-call|\(cardID)|\(recordID)".utf8)).prefix(16))
    b[6] = (b[6] & 0x0f) | 0x50
    b[8] = (b[8] & 0x3f) | 0x80
    return UUID(uuid: (b[0], b[1], b[2], b[3], b[4], b[5], b[6], b[7], b[8], b[9], b[10], b[11], b[12], b[13], b[14], b[15]))
}

public enum SystemCallCommand: Equatable, Sendable {
    case start(UUID, number: String, name: String, outgoing: Bool)
    case connected(UUID)
    /// Reflect a call's hold state on the system screen.
    case setHeld(UUID, onHold: Bool)
    case end(UUID, reason: EndReason)

    public enum EndReason: Sendable { case local, remote, unanswered, elsewhere }
}

/// Tracks up to two active/held calls for the free-account (`main`) CallKit
/// bridge. Ringing and waiting calls are answered in-app via `CallBanner` and
/// `IncomingCallView`/`InCallView` (no PushKit/VoIP incoming call reports).
@MainActor public final class SystemCalls {
    private struct Key: Equatable {
        let card: String, record: Int
    }

    private struct Call {
        let id: UUID
        var key: Key?
        var connected = false
        var held = false
        var localHangup = false

        init(id: UUID = UUID(), key: Key? = nil) {
            self.id = id
            self.key = key
        }
    }

    private var resetting = false
    private var calls: [Call] = []
    public var currentID: UUID? { calls.first?.id }
    // The connecting phase carries neither the direction nor the caller's name.
    private var caller: (card: String, call: LiveCall)?

    public init() {}

    public func callKey(for id: UUID) -> (cardID: String, recordID: Int)? {
        calls.first { $0.id == id }?.key.map { ($0.card, $0.record) }
    }

    public func systemID(cardID: String, recordID: Int) -> UUID? {
        let key = Key(card: cardID, record: recordID)
        return calls.first { $0.key == key }?.id
    }

    public func contains(_ id: UUID) -> Bool {
        calls.contains { $0.id == id }
    }

    public func systemHeld(_ id: UUID, onHold: Bool) {
        guard let i = calls.firstIndex(where: { $0.id == id }) else { return }
        calls[i].held = onHold
    }

    func invalidate(_ id: UUID) -> Bool {
        guard let i = calls.firstIndex(where: { $0.id == id }) else { return false }
        calls.remove(at: i)
        if calls.isEmpty {
            resetting = true
            caller = nil
        }
        return true
    }

    public func requestedHangup(_ id: UUID? = nil) {
        if let id, let i = calls.firstIndex(where: { $0.id == id }) {
            calls[i].localHangup = true
            return
        }
        if let i = calls.firstIndex(where: { !$0.held }) {
            calls[i].localHangup = true
        } else if !calls.isEmpty {
            calls[0].localHangup = true
        }
    }

    public func update(_ phase: CallCenter.Phase) -> [SystemCallCommand] {
        sync(phase: phase, held: nil, waiting: nil)
    }

    public func sync(phase: CallCenter.Phase, held: CallCenter.HeldCall?,
                     waiting: CallCenter.WaitingCall?, switching: Bool = false) -> [SystemCallCommand] {
        if resetting {
            switch phase {
            case .active, .connecting: return []
            default: resetting = false
            }
        }
        let previous = caller
        caller = nil
        var commands: [SystemCallCommand] = []
        var keep: Set<UUID> = []

        switch phase {
        case let .ringing(card, call, _, _):
            caller = (card, call)
        case let .assistant(card, call, _):
            caller = (card, call)
            let aiKey = Key(card: card, record: call.recordId)
            if let i = calls.firstIndex(where: { $0.key == aiKey }) {
                commands.append(contentsOf: endAt(i, reason: .elsewhere))
            } else if held == nil && waiting == nil {
                commands.append(contentsOf: endAll(.elsewhere))
            }
        case .elsewhere:
            if held == nil && waiting == nil {
                commands.append(contentsOf: endAll(.elsewhere))
            }
        case let .connecting(card, number):
            // Keep any unrelated held call; hold it before starting the new leg.
            if let i = calls.firstIndex(where: { $0.key == nil && !$0.connected && !$0.held }) {
                keep.insert(calls[i].id)
            } else {
                let heldKey = held.map { Key(card: $0.cardID, record: $0.call.recordId) }
                let existing = calls.firstIndex { !$0.held && (heldKey == nil || $0.key != heldKey) }
                if let existing {
                    keep.insert(calls[existing].id)
                } else {
                    let info = previous?.card == card ? previous?.call : nil
                    if held != nil, let hi = calls.firstIndex(where: { $0.key == heldKey }), !calls[hi].held {
                        calls[hi].held = true
                        commands.append(.setHeld(calls[hi].id, onHold: true))
                    }
                    let id = startCall(number: number, call: info, commands: &commands)
                    keep.insert(id)
                }
            }
        case let .active(card, call):
            let key = Key(card: card, record: call.recordId)
            let isHeld = call.state == "held"
            var index = calls.firstIndex { $0.key == key }
            if index == nil {
                let heldKey = held.map { Key(card: $0.cardID, record: $0.call.recordId) }
                index = calls.firstIndex { $0.key == nil && ($0.key != heldKey || heldKey == nil) }
                    ?? calls.firstIndex { $0.key == nil }
            }
            if let i = index {
                calls[i].key = key
                if !calls[i].connected {
                    calls[i].connected = true
                    commands.append(.connected(calls[i].id))
                }
                if !switching && calls[i].held != isHeld {
                    calls[i].held = isHeld
                    commands.append(.setHeld(calls[i].id, onHold: isHeld))
                }
                keep.insert(calls[i].id)
            } else {
                let id = startCall(number: call.number, call: call, key: key, commands: &commands)
                if let i = calls.firstIndex(where: { $0.id == id }) {
                    calls[i].connected = true
                    commands.append(.connected(id))
                    if isHeld {
                        calls[i].held = true
                        commands.append(.setHeld(id, onHold: true))
                    }
                }
                keep.insert(id)
            }
        case .idle, .ended:
            if held == nil && waiting == nil {
                return endAll()
            }
        }

        if let held {
            let heldKey = Key(card: held.cardID, record: held.call.recordId)
            let isHeld = held.call.state == "held"
            if let i = calls.firstIndex(where: { $0.key == heldKey }) {
                if !calls[i].connected {
                    calls[i].connected = true
                    commands.append(.connected(calls[i].id))
                }
                let startedOther = commands.contains {
                    if case let .start(id, _, _, _) = $0 { id != calls[i].id } else { false }
                }
                if !switching && (isHeld || startedOther) && !calls[i].held {
                    calls[i].held = true
                    commands.append(.setHeld(calls[i].id, onHold: true))
                }
                keep.insert(calls[i].id)
            } else {
                let id = startCall(number: held.call.number, call: held.call, key: heldKey, commands: &commands)
                if let i = calls.firstIndex(where: { $0.id == id }) {
                    calls[i].connected = true
                    commands.append(.connected(id))
                    calls[i].held = true
                    commands.append(.setHeld(id, onHold: true))
                }
                keep.insert(id)
            }
        }

        if let waiting {
            caller = (waiting.cardID, waiting.call)
        }

        // End any calls no longer present.
        var idx = calls.count - 1
        while idx >= 0 {
            if !keep.contains(calls[idx].id) {
                let reason: EndReason? = {
                    if case .elsewhere = phase { return .elsewhere }
                    if case .assistant = phase { return .elsewhere }
                    return nil
                }()
                commands.insert(contentsOf: endAt(idx, reason: reason), at: 0)
            }
            idx -= 1
        }

        // Hold existing calls before start/unhold so CallKit frees the active
        // leg before starting a replacement or resuming another call. A lone
        // held call started from scratch keeps its .setHeld after its .start.
        let startedIDs = Set(commands.compactMap { cmd -> UUID? in
            if case let .start(id, _, _, _) = cmd { id } else { nil }
        })
        let holdsBefore = commands.filter {
            if case let .setHeld(id, true) = $0, !startedIDs.contains(id) { true } else { false }
        }
        let holdsAfterStart = commands.filter {
            if case let .setHeld(id, true) = $0, startedIDs.contains(id) { true } else { false }
        }
        let unholds = commands.filter { if case .setHeld(_, false) = $0 { true } else { false } }
        if !holdsBefore.isEmpty || !unholds.isEmpty {
            let ends = commands.filter { if case .end = $0 { true } else { false } }
            let middle = commands.filter {
                switch $0 {
                case .end, .setHeld: return false
                default: return true
                }
            }
            commands = ends + holdsBefore + middle + holdsAfterStart + unholds
        }
        return commands
    }

    private typealias EndReason = SystemCallCommand.EndReason

    private static func name(_ name: String?, number: String) -> String {
        let name = name?.trimmingCharacters(in: .whitespacesAndNewlines) ?? ""
        return name.isEmpty ? phoneText(number) : name
    }

    private func startCall(number: String, call: LiveCall?, key: Key? = nil, commands: inout [SystemCallCommand]) -> UUID {
        let next = Call(key: key)
        calls.append(next)
        commands.append(.start(next.id, number: number, name: Self.name(call?.name, number: number),
                               outgoing: call?.incoming != true))
        return next.id
    }

    private func endAt(_ index: Int, reason: EndReason? = nil) -> [SystemCallCommand] {
        let call = calls.remove(at: index)
        let fallback: EndReason = call.connected ? .remote : .unanswered
        return [.end(call.id, reason: call.localHangup ? .local : reason ?? fallback)]
    }

    private func endAll(_ reason: EndReason? = nil) -> [SystemCallCommand] {
        var commands: [SystemCallCommand] = []
        while !calls.isEmpty {
            commands.append(contentsOf: endAt(0, reason: reason))
        }
        return commands
    }
}

// Match modem.CleanNumber. Display formatting may shorten +86, dialing must not.
public func dialNumber(from text: String) -> String? {
    let trimmed = text.trimmingCharacters(in: .whitespacesAndNewlines)
    guard let number = smsRecipient(trimmed.filter { !"()".contains($0) }) else { return nil }
    let digits = number.dropFirst(number.hasPrefix("+") ? 1 : 0)
    return (3...20).contains(digits.count) ? number : nil
}
