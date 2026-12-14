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

public enum SystemCallCommand: Equatable, Sendable {
    case start(UUID, number: String, name: String, outgoing: Bool)
    case connected(UUID)
    case end(UUID, reason: EndReason)

    public enum EndReason: Sendable { case local, remote, unanswered, elsewhere }
}

@MainActor public final class SystemCalls {
    private struct Call {
        let id = UUID()
        var connected = false
        var localHangup = false
    }

    private var resetting = false
    private var current: Call?
    public var currentID: UUID? { current?.id }

    func invalidate(_ id: UUID) -> Bool {
        guard current?.id == id else { return false }
        resetting = true
        current = nil
        incoming = nil
        return true
    }
    // The connecting phase carries neither the direction nor the caller's name.
    private var incoming: (card: String, call: LiveCall)?

    public init() {}

    func requestedHangup() { current?.localHangup = true }

    public func update(_ phase: CallCenter.Phase) -> [SystemCallCommand] {
        if resetting {
            switch phase {
            case .active, .connecting: return []
            default: resetting = false
            }
        }
        let previous = incoming
        incoming = nil
        switch phase {
        case let .ringing(card, call, _, _):
            incoming = (card, call)
            return end()
        case let .assistant(card, call, _):
            incoming = (card, call)
            return end(.elsewhere)
        case .elsewhere:
            return end(.elsewhere)
        case let .connecting(card, number):
            let caller = previous?.card == card ? previous?.call : nil
            return start(number: number, call: caller)
        case let .active(_, call):
            var commands = start(number: call.number, call: call)
            if let current, !current.connected {
                self.current?.connected = true
                commands.append(.connected(current.id))
            }
            return commands
        case .idle, .ended:
            return end()
        }
    }

    private func start(number: String, call: LiveCall?) -> [SystemCallCommand] {
        guard current == nil else { return [] }
        let next = Call()
        current = next
        let name = call?.name?.trimmingCharacters(in: .whitespacesAndNewlines) ?? ""
        return [.start(next.id, number: number, name: name.isEmpty ? phoneText(number) : name,
                       outgoing: call?.incoming != true)]
    }

    private func end(_ reason: SystemCallCommand.EndReason? = nil) -> [SystemCallCommand] {
        guard let current else { return [] }
        self.current = nil
        let fallback: SystemCallCommand.EndReason = current.connected ? .remote : .unanswered
        return [.end(current.id, reason: current.localHangup ? .local : reason ?? fallback)]
    }
}

// Match modem.CleanNumber. Display formatting may shorten +86, dialing must not.
public func dialNumber(from text: String) -> String? {
    let trimmed = text.trimmingCharacters(in: .whitespacesAndNewlines)
    guard let number = smsRecipient(trimmed.filter { !"()".contains($0) }) else { return nil }
    let digits = number.dropFirst(number.hasPrefix("+") ? 1 : 0)
    return (3...20).contains(digits.count) ? number : nil
}
