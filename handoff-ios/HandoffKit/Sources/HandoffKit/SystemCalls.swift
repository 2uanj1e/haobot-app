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
    /// Report a ringing call to the system, which rings it, with the text that came with it.
    case incoming(UUID, number: String, name: String, text: String? = nil)
    /// The caller of a call reported before its push could be read, or a text that came since.
    case update(UUID, number: String, name: String, text: String? = nil)
    /// Ask the system to answer: the answer then comes back as a system action.
    case answer(UUID)
    case start(UUID, number: String, name: String, outgoing: Bool)
    case connected(UUID)
    /// Reflect a call's hold state on the system screen.
    case setHeld(UUID, onHold: Bool)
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

/// Decides what the system's phone screen should show. Up to two calls are
/// tracked (e.g. one active and one held or waiting). Ringing calls are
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
        /// nil while the push that reported it could not be read, or outgoing before live status.
        var key: Key?
        /// When an unanswered incoming call stops ringing.
        var until: Date?
        /// What the system was told came with it.
        var text: String?
        var answered = false
        /// Declined on the system's screen: it is already gone there.
        var declined = false
        var connected = false
        var held = false
        var localHangup = false

        init(id: UUID = UUID(), incoming: Bool = false, key: Key? = nil, until: Date? = nil, text: String? = nil) {
            self.id = id
            self.incoming = incoming
            self.key = key
            self.until = until
            self.text = text
        }
    }

    static let ringLimit: TimeInterval = 90
    static let unreadableLimit: TimeInterval = 60
    /// What the system shows for a call whose push could not be read.
    public static let unreadableName = "号码托管来电"

    private var resetting = false
    private var calls: [Call] = []
    public var currentID: UUID? { calls.first?.id }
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
        calls.first { $0.incoming && !$0.answered && !$0.declined }
    }

    /// The call the system is ringing, even before it is known which one it is.
    public var ringingID: UUID? { ringing?.id }

    /// The same, if it may be this one: a push that could not be read may be any.
    public func ringingID(cardID: String, recordID: Int) -> UUID? {
        guard let ringing, ringing.key == nil || ringing.key == Key(card: cardID, record: recordID) else { return nil }
        return ringing.id
    }

    /// The call that is dialing, or answered and not through yet.
    public var connectingID: UUID? {
        calls.first { !$0.connected && !$0.declined && (!$0.incoming || $0.answered) }?.id
    }

    /// The call the system is ringing, once it is known which one it is.
    public var ringingCall: (cardID: String, recordID: Int)? {
        ringing?.key.map { ($0.card, $0.record) }
    }

    /// When `expire` will end the ringing call.
    public var ringingUntil: Date? { ringing?.until }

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
        if let i = calls.firstIndex(where: { !$0.held && ($0.answered || !$0.incoming) }) {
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
        if case let .ringing(card, call, _, _) = phase, refused == Key(card: card, record: call.recordId) {}
        else if let waiting, refused == Key(card: waiting.cardID, record: waiting.call.recordId) {}
        else { refused = nil }

        let previous = caller
        caller = nil
        var commands: [SystemCallCommand] = []
        var keep: Set<UUID> = []

        switch phase {
        case let .ringing(card, call, aiAt, silent):
            caller = (card, call)
            let result = ensureRing(card, call, aiAt: aiAt, silent: silent)
            commands.append(contentsOf: result.commands)
            if let id = result.id { keep.insert(id) }
        case let .assistant(card, call, _):
            caller = (card, call)
            // Keep any unrelated held call; end the AI-handled call as elsewhere.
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
            // An answered incoming call moves from ringing to connecting.
            if let i = calls.firstIndex(where: { $0.incoming && $0.answered && !$0.declined && !$0.connected }) {
                keep.insert(calls[i].id)
            } else if let i = calls.firstIndex(where: { !$0.incoming && !$0.connected && !$0.held }) {
                keep.insert(calls[i].id)
            } else if let i = calls.firstIndex(where: { $0.incoming && $0.declined }) {
                // Declined on the lock screen, then answered in the app: start a fresh call.
                calls.remove(at: i)
                let call = previous?.card == card ? previous?.call : nil
                let id = startCall(number: number, call: call, commands: &commands)
                keep.insert(id)
            } else if let i = calls.firstIndex(where: { !$0.held && $0.connected && $0.key != held.map { Key(card: $0.cardID, record: $0.call.recordId) } }), held != nil {
                // Takeover or switch in flight while another call is held.
                keep.insert(calls[i].id)
            } else {
                let call = previous?.card == card ? previous?.call : nil
                let id = startCall(number: number, call: call, commands: &commands)
                keep.insert(id)
            }
        case let .active(card, call):
            let key = Key(card: card, record: call.recordId)
            let isHeld = call.state == "held"
            if let i = calls.firstIndex(where: { $0.key == key }) {
                if calls[i].incoming { calls[i].answered = true }
                if !calls[i].connected {
                    calls[i].connected = true
                    if !calls[i].incoming { commands.append(.connected(calls[i].id)) }
                }
                if !switching && calls[i].held != isHeld {
                    calls[i].held = isHeld
                    commands.append(.setHeld(calls[i].id, onHold: isHeld))
                }
                keep.insert(calls[i].id)
            } else if let i = calls.firstIndex(where: { $0.key == nil && !$0.incoming && !$0.held && !keep.contains($0.id) }) {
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
            } else if let i = calls.firstIndex(where: { $0.key == nil && $0.incoming && $0.answered && !$0.declined }) {
                calls[i].key = key
                calls[i].connected = true
                if !switching && calls[i].held != isHeld {
                    calls[i].held = isHeld
                    commands.append(.setHeld(calls[i].id, onHold: isHeld))
                }
                keep.insert(calls[i].id)
            } else if let i = calls.firstIndex(where: { $0.incoming && !$0.declined && !$0.held && !keep.contains($0.id) }), calls[i].key == key {
                calls[i].answered = true
                calls[i].connected = true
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
            let key = Key(card: held.cardID, record: held.call.recordId)
            let isHeld = held.call.state == "held"
            if let i = calls.firstIndex(where: { $0.key == key }) {
                if calls[i].incoming { calls[i].answered = true }
                if !calls[i].connected {
                    calls[i].connected = true
                    if !calls[i].incoming { commands.append(.connected(calls[i].id)) }
                }
                let startedOther = commands.contains {
                    if case let .start(id, _, _, _) = $0 { id != calls[i].id } else { false }
                }
                if !switching && (isHeld || startedOther) && !calls[i].held {
                    calls[i].held = true
                    commands.append(.setHeld(calls[i].id, onHold: true))
                }
                keep.insert(calls[i].id)
            }
        }

        if let waiting {
            let result = ensureRing(waiting.cardID, waiting.call, aiAt: waiting.aiAt, silent: waiting.silent, keep: keep)
            commands.append(contentsOf: result.commands)
            if let id = result.id { keep.insert(id) }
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
        // Hold before start/unhold so CallKit frees the active leg before starting
        // a replacement call or resuming another call. A lone held call started from
        // scratch keeps its .setHeld after its .start.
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

    private static func id(_ key: Key) -> UUID {
        // A record the server failed to save has no identity to share with a push.
        key.record == 0 ? UUID() : systemCallID(cardID: key.card, recordID: key.record)
    }

    /// Matches a call to one already reported, naming it if its push was
    /// unreadable and passing on a text that came since.
    private func adopt(_ key: Key, number: String, name: String, until: Date?, text: String?) -> (UUID, [SystemCallCommand])? {
        guard let i = calls.firstIndex(where: { $0.incoming && ($0.key == key || $0.key == nil) }) else { return nil }
        var commands: [SystemCallCommand] = []
        let unnamed = calls[i].key == nil, ringing = !calls[i].answered && !calls[i].declined
        if unnamed { calls[i].key = key }
        let news = ringing && text != nil && text != calls[i].text
        if news { calls[i].text = text }
        if unnamed && !calls[i].declined || news {
            commands = [.update(calls[i].id, number: number, name: name, text: ringing ? calls[i].text : nil)]
        }
        if !calls[i].answered, let until { calls[i].until = until }
        return (calls[i].id, commands)
    }

    private func ensureRing(_ card: String, _ live: LiveCall, aiAt: Date?, silent: Bool,
                            keep: Set<UUID> = []) -> (id: UUID?, commands: [SystemCallCommand]) {
        let key = Key(card: card, record: live.recordId)
        let name = Self.name(live.name, number: live.number)
        let until = aiAt ?? live.startedAt?.addingTimeInterval(Self.ringLimit)
        let text = callScreenText(live.flash.map(\.masked).joined(separator: "\n"))
        if let (id, cmds) = adopt(key, number: live.number, name: name, until: until, text: text) {
            return (id, cmds)
        }
        guard !silent, refused != key, !finished.contains(key),
              calls.filter({ keep.contains($0.id) || $0.answered || !$0.incoming }).count < 2,
              !calls.contains(where: { keep.contains($0.id) && $0.incoming && !$0.answered && !$0.declined }) else {
            return (nil, [])
        }
        let call = Call(id: Self.id(key), incoming: true, key: key, until: until, text: text)
        calls.append(call)
        return (call.id, [.incoming(call.id, number: live.number, name: name, text: text)])
    }

    /// A push must always reach the system. A second incoming call rings
    /// alongside an active/held call; a third (or one while another rings or
    /// already ended) is reported and ended at once.
    public func pushed(_ pushed: PushedCall, now: Date) -> [SystemCallCommand] {
        switch pushed {
        case .unreadable:
            let commands = releaseStale(now)
            guard calls.count < 2, ringing == nil else { return commands }
            let call = Call(incoming: true, until: now.addingTimeInterval(Self.unreadableLimit))
            calls.append(call)
            return commands + [.incoming(call.id, number: "", name: Self.unreadableName)]
        case let .call(push):
            let key = Key(card: push.cardID, record: push.recordID)
            let name = Self.name(push.name, number: push.number), text = callScreenText(push.text)
            if let (_, cmds) = adopt(key, number: push.number, name: name, until: push.until, text: text) { return cmds }
            let commands = releaseStale(now)
            guard calls.count < 2, ringing == nil, refused != key, !finished.contains(key) else {
                let extra = UUID()
                return commands + [.incoming(extra, number: push.number, name: name), .end(extra, reason: .unanswered)]
            }
            let call = Call(id: Self.id(key), incoming: true, key: key, until: push.until, text: text)
            calls.append(call)
            return commands + [.incoming(call.id, number: push.number, name: name, text: text)]
        }
    }

    /// An app suspended through the last call's end still holds it: declined
    /// on the system's screen, or ringing past its time. The system rings
    /// neither any more; a new push lets it go.
    private func releaseStale(_ now: Date) -> [SystemCallCommand] {
        var commands: [SystemCallCommand] = []
        var i = calls.count - 1
        while i >= 0 {
            let call = calls[i]
            if call.incoming && !call.answered && (call.declined || call.until.map({ now >= $0 }) == true) {
                commands.insert(contentsOf: endAt(i, reason: .unanswered), at: 0)
            }
            i -= 1
        }
        return commands
    }

    /// Ends a ringing call whose time is up, for when no live status says so.
    public func expire(now: Date) -> [SystemCallCommand] {
        guard let i = calls.firstIndex(where: { $0.incoming && !$0.answered && $0.until.map({ now >= $0 }) == true }) else {
            return []
        }
        return endAt(i, reason: .unanswered)
    }

    /// The app's own answer button: answered through the system when it knows the call.
    public func requestAnswer() -> [SystemCallCommand] {
        guard let ringing else { return [] }
        return [.answer(ringing.id)]
    }

    /// The system answered the ringing call. Only once per call.
    public func systemAnswered(_ id: UUID) -> Bool {
        guard let i = calls.firstIndex(where: { $0.id == id && $0.incoming && !$0.answered && !$0.declined }) else { return false }
        calls[i].answered = true
        return true
    }

    /// The system declined the ringing call; it reports nothing more for it.
    public func systemDeclined(_ id: UUID) -> Bool {
        guard let i = calls.firstIndex(where: { $0.id == id && $0.incoming && !$0.answered && !$0.declined }) else { return false }
        calls[i].declined = true
        return true
    }

    /// The system would not report the call, or could not answer it at home:
    /// the app rings it and answers it as in phase 3.
    public func reportFailed(_ id: UUID) {
        guard let i = calls.firstIndex(where: { $0.id == id && $0.incoming }) else { return }
        let call = calls.remove(at: i)
        refused = call.key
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
        if let key = call.key, key.record != 0 {
            finished.append(key)
            if finished.count > 16 { finished.removeFirst() }
        }
        if call.declined { return [] }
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
