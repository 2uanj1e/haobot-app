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

/// The system's identity for an incoming call, the same whether it came by
/// push or by the live status: a name-based (version 5) UUID of the card
/// and the call record.
public func systemCallID(cardID: String, recordID: Int) -> UUID {
    var b = Array(SHA256.hash(data: Data("handoff-call|\(cardID)|\(recordID)".utf8)).prefix(16))
    b[6] = (b[6] & 0x0f) | 0x50
    b[8] = (b[8] & 0x3f) | 0x80
    return UUID(uuid: (b[0], b[1], b[2], b[3], b[4], b[5], b[6], b[7], b[8], b[9], b[10], b[11], b[12], b[13], b[14], b[15]))
}

public enum SystemCallCommand: Equatable, Sendable {
    /// Report a ringing call to the system, which rings it.
    case incoming(UUID, number: String, name: String)
    /// The caller of a call reported before its push could be read.
    case update(UUID, number: String, name: String)
    /// Ask the system to answer: the answer then comes back as a system action.
    case answer(UUID)
    case start(UUID, number: String, name: String, outgoing: Bool)
    case connected(UUID)
    case end(UUID, reason: EndReason)

    public enum EndReason: Sendable { case local, remote, unanswered, elsewhere }
}

extension Array where Element == SystemCallCommand {
    /// Whether these report a call to the system. A push must report one
    /// inside its PushKit callback; when its commands don't, the matched
    /// call is reported again.
    public var reportsCall: Bool {
        contains { if case .incoming = $0 { true } else { false } }
    }
}

/// Decides what the system's phone screen should show. Ringing calls are
/// reported as incoming, from a push or from the live status, whichever
/// comes first; answering and declining them then go through the system.
/// Calls the system refused, dialing and taking over from the AI are
/// reported as calls the app started, as in phase 3.
@MainActor public final class SystemCalls {
    private struct Key: Equatable {
        let card: String, record: Int
    }

    private struct Call {
        let id: UUID
        /// Reported as an incoming call rather than started by the app.
        var incoming = false
        /// nil while the push that reported it could not be read.
        var key: Key?
        /// When an unanswered incoming call stops ringing.
        var until: Date?
        var answered = false
        /// Declined on the system's screen: it is already gone there.
        var declined = false
        var connected = false
        var localHangup = false

        init(id: UUID = UUID(), incoming: Bool = false, key: Key? = nil, until: Date? = nil) {
            self.id = id
            self.incoming = incoming
            self.key = key
            self.until = until
        }
    }

    static let ringLimit: TimeInterval = 90
    static let unreadableLimit: TimeInterval = 60
    /// What the system shows for a call whose push could not be read.
    public static let unreadableName = "号码托管来电"

    private var resetting = false
    private var current: Call?
    public var currentID: UUID? { current?.id }
    /// The ringing call the system refused to report.
    private var refused: Key?
    /// Calls the system already showed and ended, so late snapshots don't ring them again.
    private var finished: [Key] = []
    // The connecting phase carries neither the direction nor the caller's name.
    private var caller: (card: String, call: LiveCall)?

    public init() {}

    /// The app rings by itself only for a call the system refused.
    public var needsAppRinger: Bool { refused != nil }

    private var ringing: Call? {
        guard let current, current.incoming, !current.answered, !current.declined else { return nil }
        return current
    }

    /// The call the system is ringing, even before it is known which one it is.
    public var ringingID: UUID? { ringing?.id }

    /// The call the system is ringing, once it is known which one it is.
    public var ringingCall: (cardID: String, recordID: Int)? {
        ringing?.key.map { ($0.card, $0.record) }
    }

    /// When `expire` will end the ringing call.
    public var ringingUntil: Date? { ringing?.until }

    func invalidate(_ id: UUID) -> Bool {
        guard current?.id == id else { return false }
        resetting = true
        current = nil
        caller = nil
        return true
    }

    func requestedHangup() { current?.localHangup = true }

    public func update(_ phase: CallCenter.Phase) -> [SystemCallCommand] {
        if resetting {
            switch phase {
            case .active, .connecting: return []
            default: resetting = false
            }
        }
        if case let .ringing(card, call, _, _) = phase, refused == Key(card: card, record: call.recordId) {} else {
            refused = nil
        }
        let previous = caller
        caller = nil
        switch phase {
        case let .ringing(card, call, aiAt, silent):
            caller = (card, call)
            return ring(card, call, aiAt: aiAt, silent: silent)
        case let .assistant(card, call, _):
            caller = (card, call)
            return end(.elsewhere)
        case .elsewhere:
            return end(.elsewhere)
        case let .connecting(card, number):
            if current?.declined == true { current = nil }
            if current?.incoming == true {
                current?.answered = true
                return []
            }
            let call = previous?.card == card ? previous?.call : nil
            return start(number: number, call: call)
        case let .active(_, call):
            if current?.incoming == true {
                current?.answered = true
                current?.connected = true
                return []
            }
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

    private static func name(_ name: String?, number: String) -> String {
        let name = name?.trimmingCharacters(in: .whitespacesAndNewlines) ?? ""
        return name.isEmpty ? phoneText(number) : name
    }

    private static func id(_ key: Key) -> UUID {
        // A record the server failed to save has no identity to share with a push.
        key.record == 0 ? UUID() : systemCallID(cardID: key.card, recordID: key.record)
    }

    /// Matches a call to the one already reported, naming it if its push was unreadable.
    private func adopt(_ key: Key, number: String, name: String, until: Date?) -> [SystemCallCommand]? {
        guard var call = current, call.incoming, call.key == key || call.key == nil else { return nil }
        var commands: [SystemCallCommand] = []
        if call.key == nil {
            call.key = key
            if !call.declined { commands = [.update(call.id, number: number, name: name)] }
        }
        if !call.answered, let until { call.until = until }
        current = call
        return commands
    }

    private func ring(_ card: String, _ live: LiveCall, aiAt: Date?, silent: Bool) -> [SystemCallCommand] {
        let key = Key(card: card, record: live.recordId)
        let name = Self.name(live.name, number: live.number)
        let until = aiAt ?? live.startedAt?.addingTimeInterval(Self.ringLimit)
        if let commands = adopt(key, number: live.number, name: name, until: until) { return commands }
        var commands = end()
        guard !silent, refused != key, !finished.contains(key) else { return commands }
        let call = Call(id: Self.id(key), incoming: true, key: key, until: until)
        current = call
        commands.append(.incoming(call.id, number: live.number, name: name))
        return commands
    }

    /// A push must always reach the system. One for a call the system can't
    /// keep ringing (another call is on, or it already ended) is reported and
    /// ended at once. Reports no call (`reportsCall`) only for the call
    /// already reported, which the caller then reports again.
    public func pushed(_ pushed: PushedCall, now: Date) -> [SystemCallCommand] {
        switch pushed {
        case .unreadable:
            let commands = releaseStale(now)
            guard current == nil else { return commands }
            let call = Call(incoming: true, until: now.addingTimeInterval(Self.unreadableLimit))
            current = call
            return commands + [.incoming(call.id, number: "", name: Self.unreadableName)]
        case let .call(push):
            let key = Key(card: push.cardID, record: push.recordID)
            let name = Self.name(push.name, number: push.number)
            if let commands = adopt(key, number: push.number, name: name, until: push.until) { return commands }
            let commands = releaseStale(now)
            guard current == nil, refused != key, !finished.contains(key) else {
                let extra = UUID()
                return commands + [.incoming(extra, number: push.number, name: name), .end(extra, reason: .unanswered)]
            }
            let call = Call(id: Self.id(key), incoming: true, key: key, until: push.until)
            current = call
            return commands + [.incoming(call.id, number: push.number, name: name)]
        }
    }

    /// An app suspended through the last call's end still holds it: declined
    /// on the system's screen, or ringing past its time. The system rings
    /// neither any more; a new push lets it go.
    private func releaseStale(_ now: Date) -> [SystemCallCommand] {
        guard let call = current, call.incoming, !call.answered,
              call.declined || call.until.map({ now >= $0 }) == true else { return [] }
        return end(.unanswered)
    }

    /// Ends a ringing call whose time is up, for when no live status says so.
    public func expire(now: Date) -> [SystemCallCommand] {
        guard let call = current, call.incoming, !call.answered, let until = call.until, now >= until else { return [] }
        return end(.unanswered)
    }

    /// The app's own answer button: answered through the system when it knows the call.
    public func requestAnswer() -> [SystemCallCommand] {
        guard let ringing else { return [] }
        return [.answer(ringing.id)]
    }

    /// The system answered the ringing call. Only once per call.
    public func systemAnswered(_ id: UUID) -> Bool {
        guard ringing?.id == id else { return false }
        current?.answered = true
        return true
    }

    /// The system declined the ringing call; it reports nothing more for it.
    public func systemDeclined(_ id: UUID) -> Bool {
        guard ringing?.id == id else { return false }
        current?.declined = true
        return true
    }

    /// The system would not report the call, or could not answer it at home:
    /// the app rings it and answers it as in phase 3.
    public func reportFailed(_ id: UUID) {
        guard let call = current, call.id == id, call.incoming else { return }
        current = nil
        refused = call.key
    }

    private func start(number: String, call: LiveCall?) -> [SystemCallCommand] {
        guard current == nil else { return [] }
        let next = Call()
        current = next
        return [.start(next.id, number: number, name: Self.name(call?.name, number: number),
                       outgoing: call?.incoming != true)]
    }

    private func end(_ reason: SystemCallCommand.EndReason? = nil) -> [SystemCallCommand] {
        guard let current else { return [] }
        self.current = nil
        if let key = current.key, key.record != 0 {
            finished.append(key)
            if finished.count > 16 { finished.removeFirst() }
        }
        if current.declined { return [] }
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
