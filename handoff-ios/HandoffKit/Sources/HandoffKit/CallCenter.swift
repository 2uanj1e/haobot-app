import Foundation
import Observation

@MainActor public protocol CallAudio: AnyObject, Sendable {
    var audioNotice: String? { get }
    func bind(_ scope: CallScope)
    func restoreListening()
    func prepareAppCall() throws
    func start(cardID: String, mic: Bool) async throws
    func startMuted(cardID: String) async throws
    func setMic(_ on: Bool)
    func stop()
}

public extension CallAudio {
    var audioNotice: String? { nil }
    func bind(_ scope: CallScope) {}
    func restoreListening() {}
    func startMuted(cardID: String) async throws {
        try await start(cardID: cardID, mic: false)
        setMic(false)
    }
}

func callPath(_ cardID: String) -> String {
    let allowed = CharacterSet.alphanumerics.union(CharacterSet(charactersIn: "-._~"))
    return "/api/devices/" + cardID.addingPercentEncoding(withAllowedCharacters: allowed)! + "/call/"
}

@MainActor @Observable public final class CallCenter {
    public struct HeldCall: Equatable, Sendable {
        public let cardID: String
        public let call: LiveCall
        public init(cardID: String, call: LiveCall) {
            self.cardID = cardID
            self.call = call
        }
    }

    public struct WaitingCall: Equatable, Sendable {
        public let cardID: String
        public let call: LiveCall
        public let aiAt: Date?
        public let silent: Bool
        /// Its card has another call too.
        public let sharesCard: Bool
        public init(cardID: String, call: LiveCall, aiAt: Date?, silent: Bool, sharesCard: Bool = false) {
            self.cardID = cardID
            self.call = call
            self.aiAt = aiAt
            self.silent = silent
            self.sharesCard = sharesCard
        }
    }

    public enum Phase: Equatable, Sendable {
        case idle
        case ringing(cardID: String, call: LiveCall, aiAt: Date?, silent: Bool)
        case connecting(cardID: String, number: String)
        case active(cardID: String, call: LiveCall)
        case assistant(cardID: String, call: LiveCall, ai: AssistantLive)
        case elsewhere(cardID: String, call: LiveCall)
        case ended(String)
    }

    private struct CallID: Equatable, Hashable {
        let card: String
        let record: Int
        let generation: String
        // The modem reuses its call slot. startedAt also distinguishes unsaved records (recordId == 0).
        let startedAt: Date?
        init(_ cardID: String, _ call: LiveCall) {
            card = cardID
            generation = call.generation
            // A retry has a new history entry, but uses the same audio stream
            // and CallKit call until the gateway ends the whole operation.
            let retrying = !call.incoming && call.redial != nil && !call.generation.isEmpty
            record = retrying ? 0 : call.recordId
            startedAt = !retrying && call.recordId == 0 ? call.startedAt : nil
        }
    }

    private struct LocalCall {
        enum Action: String { case answer, dial, takeover }
        let request = UUID()
        let action: Action
        var expectedState: String {
            switch action {
            case .dial: "dial"
            case .takeover: "assistant"
            case .answer: "ringing"
            }
        }
        let card: String
        let number: String
        var redial = false
        var call: CallID?
        var holdCurrent = true
        var previous: (cardID: String, call: LiveCall, assistant: Bool)?
        var submitted = false
        var appAudio = false
        var audioStarted = false
        var confirmed = false
        var uncertain = false
        /// The owner ended it before the gateway had confirmed the answer.
        var leaving = false
        /// The assistant's call that this answer puts on hold.
        var overtakes: CallID?
        /// How often a status had to bring up an answer or End that got lost.
        var asks = 0

        func matches(_ id: CallID, _ live: LiveCall) -> Bool {
            if let call { return call == id }
            // The gateway associates the single dial operation with its resulting leg.
            return action == .dial && id.card == card && !live.incoming &&
                live.operation == request.uuidString
        }
    }

    /// Our call that is on hold only because another one is being answered.
    private struct ParkedCall {
        let id: CallID
        /// Not known until the hold is confirmed. Its reply may get lost.
        var held = false
        var tries = 3
        var resuming: Task<Void, Never>?
        /// Why its caller is back.
        var note: String? = "来电已结束，或已在别处接听"
    }

    public let systemCalls = SystemCalls()
    @ObservationIgnored public var onDialConfirmed: (@MainActor (String) -> Void)?
    public private(set) var phase: Phase = .idle
    public private(set) var connectingRedial: RedialProgress?
    public var redialing: Bool {
        if case .connecting = phase { return local?.redial == true || connectingRedial != nil }
        return false
    }
    public private(set) var changingQueue = false
    // A lost response after starting may mean the gateway is already waiting.
    // Keep the local mic closed until a queue status or explicit takeover.
    private var queueLocks: Set<CallID> = []
    public var queuePending: Bool {
        guard case let .active(card, call) = phase, call.queue == nil else { return false }
        return queueLocks.contains(CallID(card, call))
    }
    public private(set) var continuingRedial = false
    private var previousAttempts = 0

    /// A new gateway operation counts from one. Carry over only attempts
    /// that belong to the same explicitly continued redial.
    public func displayedRedialAttempt(_ actual: Int) -> Int {
        let (sum, overflow) = previousAttempts.addingReportingOverflow(actual)
        return overflow ? Int.max : sum
    }

    // Retain the locally requested number rather than trusting the number
    // returned by a later line snapshot. The operation is unique to this dial.
    private struct RedialOrigin {
        let operation, card, number: String
    }
    @ObservationIgnored private var redialOrigin: RedialOrigin?
    @ObservationIgnored private var pendingRedial: (token: UUID, id: CallID)?
    /// Who is called again next, between the ended call and the new one.
    public var continuedRedial: (cardID: String, number: String)? {
        guard continuingRedial, let origin = redialOrigin else { return nil }
        return (origin.card, origin.number)
    }
    private var protectedVoicemail: Set<String> = []
    /// Until when each answered redial may be taken for a mailbox.
    @ObservationIgnored private var voicemailDeadlines: [String: ContinuousClock.Instant?] = [:]
    public private(set) var ringerSilenced = false
    public private(set) var muted = false
    public var systemMuteEnabled = false
    public private(set) var requestedMute = false
    public private(set) var listening = false
    public private(set) var switching = false
    /// The gateway confirmed a hold or resume that no status shows yet.
    public private(set) var holdSettling = false
    /// An answer is over, and the assistant's call it was made over may still
    /// become ours. Only a status or our question tells, also in the background.
    public private(set) var awaitsHandover = false
    /// A call still connecting cannot be put on hold for another one.
    public var canHoldCurrent: Bool {
        if case .connecting = phase { return false }
        return true
    }
    /// An answer the gateway has not confirmed. End gives it up even offline.
    public var answering: Bool {
        if case .connecting = phase { return local?.action == .answer }
        return false
    }
    /// We call somebody who has not picked up yet, unlike one being answered or taken over.
    public var dialing: Bool {
        guard case .connecting = phase else { return false }
        if let local { return local.action == .dial }
        return focus.flatMap(live)?.call.incoming == false
    }
    public private(set) var heldCall: HeldCall?
    public private(set) var waitingCall: WaitingCall?
    public private(set) var otherRinging: LiveCall?
    private var controlNotice: String?
    public private(set) var notice: String? {
        get { controlNotice ?? audio.audioNotice }
        set { controlNotice = newValue }
    }

    private let stream = UUID().uuidString
    private let recoveryLibrary: Library?
    public private(set) var endingPrevious = false
    private let api: API
    private let audio: any CallAudio
    private let rules: @MainActor () -> CallRules?
    private let now: () -> Date
    @ObservationIgnored private var cards: [Card] = []
    @ObservationIgnored private var focus: CallID?
    @ObservationIgnored private var local: LocalCall?
    @ObservationIgnored private var owned: Set<CallID> = []
    @ObservationIgnored private var endingCalls: Set<CallID> = []
    @ObservationIgnored private var mutedInQueue: Set<CallID> = []
    /// Our calls the owner had muted when the sound went to another one.
    @ObservationIgnored private var mutedCalls: Set<CallID> = []
    @ObservationIgnored private var settling: [CallID: Bool] = [:]
    @ObservationIgnored private var settleTimer: Task<Void, Never>?
    @ObservationIgnored private var activeAudioCall: CallID?
    @ObservationIgnored private var autoResuming: CallID?
    @ObservationIgnored private var parked: ParkedCall?
    /// The assistant's call that another one is being answered over, see
    /// askWhose. Set again for the same call, it is asked about and waited
    /// for afresh.
    @ObservationIgnored private var overtaken: CallID? {
        didSet {
            asking?.cancel()
            asking = nil
            handoverLimit?.cancel()
            handoverLimit = nil
            if awaitsHandover { awaitsHandover = false }
        }
    }
    @ObservationIgnored private var handoverLimit: Task<Void, Never>?
    @ObservationIgnored private var asking: Task<Void, Never>?
    @ObservationIgnored private var controlChain: Task<Void, Never>?
    @ObservationIgnored private var endTimer: Task<Void, Never>?
    @ObservationIgnored private var startingAudio: Task<Void, any Error>?
    @ObservationIgnored private var audioRevision = 0
    @ObservationIgnored private var claimTask: Task<Void, Never>?
    @ObservationIgnored private var reconcileTask: Task<Void, Never>?
    @ObservationIgnored private var lastDigit: Task<Bool, Never>?
    @ObservationIgnored private var ending: Task<Bool, Never>?
    @ObservationIgnored private var actionRevision = 0
    @ObservationIgnored private var switchingOps = 0
    @ObservationIgnored var answerRetries: [Duration] = [.milliseconds(500), .seconds(1), .seconds(2), .seconds(3)]
    @ObservationIgnored var askAgain: Duration = .seconds(1)
    /// A hold may still be agreed to this long after the answer failed.
    @ObservationIgnored var handoverWait: Duration = .seconds(20)

    public init(api: API, audio: any CallAudio, recoveryLibrary: Library? = nil,
                rules: @escaping @MainActor () -> CallRules?,
                now: @escaping () -> Date = Date.init) {
        self.recoveryLibrary = recoveryLibrary
        self.api = api
        self.audio = audio
        self.rules = rules
        self.now = now
    }

    deinit {
        reconcileTask?.cancel()
        asking?.cancel()
        handoverLimit?.cancel()
        claimTask?.cancel()
        endTimer?.cancel()
        settleTimer?.cancel()
        startingAudio?.cancel()
    }

    // Selection is stable if the cards reorder. Only an explicit local action can claim a call.
    private static func derive(_ cards: [Card], focus: CallID?, local: LocalCall?, owned: Set<CallID>,
                               ending: Set<CallID>, previous: Phase, quiet: Bool)
        -> (phase: Phase, id: CallID?, held: HeldCall?, waiting: WaitingCall?)
    {
        let calls = cards.flatMap { card in card.calls.map { (card, $0) } }
        let ringingOf: (Card, LiveCall, Bool) -> WaitingCall = { card, call, sameCard in
            let immediate = call.startedAt.flatMap { start in card.assistant.answerAt.map { $0.timeIntervalSince(start) <= 3 } } ?? false
            let aiAt = sameCard ? nil : card.assistant.answerAt
            return WaitingCall(cardID: card.id, call: call, aiAt: aiAt, silent: (call.silent ?? quiet) || immediate,
                               sharesCard: card.calls.count > 1)
        }
        if let local, local.action == .dial, local.call == nil,
           !calls.contains(where: { $0.0.id == local.card }) {
            let waiting = calls.first { $1.incoming && !$1.connected && $1.state != "answering" }
                .map { ringingOf($0.0, $0.1, $0.0.id == local.card) }
            return (.connecting(cardID: local.card, number: local.number), nil, nil, waiting)
        }
        let going: (LiveCall) -> Bool = { $0.state != "held" && $0.state != "waiting" }
        // When answering a waiting call, keep it focused during .connecting.
        var selected: (Card, LiveCall)?
        if selected == nil { selected = calls.first { local?.matches(CallID($0.id, $1), $1) == true && local?.action != .takeover } }
        // Then our own calls before anybody else's, even the one in focus: its
        // page has no way back to ours, and no way to end them.
        if selected == nil {
            selected = calls.first { CallID($0.id, $1) == focus && going($1) && owned.contains(CallID($0.id, $1)) }
        }
        if selected == nil { selected = calls.first { $1.state == "active" && owned.contains(CallID($0.id, $1)) } }
        if selected == nil { selected = calls.first { going($1) && owned.subtracting(ending).contains(CallID($0.id, $1)) } }
        if selected == nil {
            let parked = calls.filter { card, call in
                call.state == "held" && owned.contains(CallID(card.id, call)) &&
                    !calls.contains { $0.0.id == card.id && $0.1.state == "active" }
            }
            selected = parked.first { CallID($0.0.id, $0.1) == focus } ?? parked.first
        }
        if selected == nil { selected = calls.first { CallID($0.id, $1) == focus && going($1) } }
        if selected == nil { selected = calls.first { $1.state == "active" && !hasAssistant($0, $1) } }
        if selected == nil { selected = calls.first { CallID($0.id, $1) == focus && $1.state != "waiting" } }
        if selected == nil { selected = calls.first { $1.state == "active" } }
        if selected == nil { selected = calls.first { $1.state == "held" } }
        if selected == nil { selected = calls.first { $1.incoming && !$1.connected } }
        if selected == nil { selected = calls.first }
        guard let (card, call) = selected else {
            switch previous {
            case .ringing: return (.ended("对方挂断了"), nil, nil, nil)
            case .active, .assistant, .connecting, .elsewhere: return (.ended("通话结束"), nil, nil, nil)
            case .idle, .ended: return (previous, nil, nil, nil)
            }
        }

        let id = CallID(card.id, call)
        let ours = local?.matches(id, call) == true || owned.contains(id)
        let ai = card.assistant
        let phase: Phase
        if !(ours && local?.action == .takeover) && call.connected && ai.active && (ai.recordId == 0 || ai.recordId == call.recordId) {
            phase = .assistant(cardID: card.id, call: call, ai: ai)
        } else if ours {
            if call.connected && (local?.matches(id, call) != true || local?.confirmed == true) && !ai.active {
                phase = .active(cardID: card.id, call: call)
            } else {
                phase = .connecting(cardID: card.id, number: call.number)
            }
        } else if call.incoming && !call.connected && call.state != "answering" {
            let r = ringingOf(card, call, false)
            phase = .ringing(cardID: r.cardID, call: r.call, aiAt: r.aiAt, silent: r.silent)
        } else {
            phase = .elsewhere(cardID: card.id, call: call)
        }

        // The other one is listed even if it is not on hold (yet), unless it is being hung up.
        let held = calls.first {
            let cid = CallID($0.0.id, $0.1)
            return cid != id && owned.contains(cid) &&
                ($0.1.state == "held" || $0.1.state == "active" && local?.holdCurrent != false && !ending.contains(cid))
        }.map { HeldCall(cardID: $0.0.id, call: $0.1) }
        let waiting = calls.first { CallID($0.0.id, $0.1) != id && $0.1.incoming && !$0.1.connected && $0.1.state != "answering" }
            .map { ringingOf($0.0, $0.1, $0.0.id == card.id) }
        return (phase, id, held, waiting)
    }

    private static func hasAssistant(_ card: Card, _ call: LiveCall) -> Bool {
        call.connected && card.assistant.active && (card.assistant.recordId == 0 || card.assistant.recordId == call.recordId)
    }

    private func confirmLocalCall() {
        local?.uncertain = false
        local?.confirmed = true
        if let id = local?.call { owned.insert(id) }
        // The gateway took the assistant off the call it put on hold here, and
        // gave that call to us. On another card the assistant goes on with it.
        if let id = local?.overtakes {
            owned.insert(id)
            if overtaken == id { overtaken = nil }
        }
        if let local, local.action == .dial {
            redialOrigin = local.redial
                ? RedialOrigin(operation: local.request.uuidString, card: local.card, number: local.number) : nil
            onDialConfirmed?(local.number)
        }
    }

    public func liveCall(cardID: String, recordID: Int) -> LiveCall? {
        cards.first(where: { $0.id == cardID })?.calls.first(where: { $0.recordId == recordID })
    }

    private func enqueueControl<T: Sendable>(_ work: @escaping @MainActor () async -> T) -> Task<T, Never> {
        let previous = controlChain
        let task = Task { @MainActor in
            _ = await previous?.value
            return await work()
        }
        controlChain = Task { _ = await task.value }
        return task
    }

    private func beginSwitch() {
        if let focus { protectFromVoicemail(generation: focus.generation) }
        cancelContinuedRedial()
        switchingOps += 1
        if !switching { switching = true }
    }

    private func endSwitch() {
        switchingOps = max(0, switchingOps - 1)
        if switchingOps == 0 && switching { switching = false }
    }

    private func liveState(_ id: CallID) -> String? { live(id)?.call.state }

    private func live(_ id: CallID) -> (card: Card, call: LiveCall)? {
        guard let card = cards.first(where: { $0.id == id.card }),
              let call = card.calls.first(where: { CallID(id.card, $0) == id }) else { return nil }
        return (card, call)
    }

    /// The call that End is about. Until a status arrives, the focus is still on the one before.
    private var current: CallID? { local?.call ?? focus }

    // Until the status catches up, the system's screen must not be told to undo
    // what was just done.
    private func settle(_ id: CallID, held: Bool) {
        guard let state = liveState(id), (state == "held") != held else { return }
        settling[id] = held
        if !holdSettling { holdSettling = true }
        settleTimer?.cancel()
        settleTimer = Task { [weak self] in
            do { try await Task.sleep(for: .seconds(3)) } catch { return }
            self?.settled { _, _ in false }
        }
    }

    private func settled(_ pending: (CallID, Bool) -> Bool) {
        guard !settling.isEmpty else { return }
        settling = settling.filter { pending($0.key, $0.value) }
        guard settling.isEmpty else { return }
        settleTimer?.cancel()
        settleTimer = nil
        holdSettling = false
    }

    public func update(_ cards: [Card]) {
        self.cards = cards
        if let handle = recoveryLibrary?.lastOutgoing,
           !cards.contains(where: { card in card.calls.contains { handle.matches(card.id, $0) } }) {
            recoveryLibrary?.rememberOutgoing(nil)
        }
        let liveIDs = Set(cards.flatMap { card in card.calls.map { CallID(card.id, $0) } })
        owned.formIntersection(liveIDs)
        endingCalls.formIntersection(liveIDs)
        mutedInQueue.formIntersection(liveIDs)
        mutedCalls.formIntersection(liveIDs)
        settled { id, held in liveState(id).map { ($0 == "held") != held } ?? false }
        queueLocks.formIntersection(liveIDs)
        updateRedialProtection(liveIDs)
        if let control = local, control.uncertain, ending == nil,
           cards.contains(where: { card in card.calls.contains { control.matches(CallID(card.id, $0), $0) } }) {
            notice = nil
            if control.action == .answer {
                // That it is connected does not say to whom. The gateway does.
                local?.uncertain = false
                local?.asks += 1
                if control.leaving { _ = beginEnd() } else if let again = local { run(again) }
            } else {
                confirmLocalCall()
                Task { [weak self] in
                    guard let self, local?.request == control.request, ending == nil else { return }
                    await startAudio(control.card, mic: true)
                }
            }
        }
        if let control = local, control.action == .answer, let taken = control.call.flatMap(live),
           Self.hasAssistant(taken.card, taken.call) {
            if control.confirmed || control.appAudio { dropAudio() }
            local = nil
        }
        let prevPhase = phase
        let next = Self.derive(cards, focus: focus, local: local, owned: owned, ending: endingCalls,
                               previous: phase, quiet: rules()?.isQuiet(now()) ?? true)
        var progress: RedialProgress?
        if case .connecting = next.phase, let id = next.id {
            progress = cards.first { $0.id == id.card }?.calls.first { CallID(id.card, $0) == id }?.redial
        }
        if connectingRedial != progress { connectingRedial = progress }
        if let id = next.id,
           let matched = cards.first(where: { $0.id == id.card })?.calls.first(where: { CallID(id.card, $0) == id }),
           local?.matches(id, matched) == true {
            local?.call = id
            if let local, local.action == .dial, local.submitted, !matched.incoming,
               !matched.generation.isEmpty, matched.operation == local.request.uuidString {
                recoveryLibrary?.rememberOutgoing(OutgoingHandle(cardID: id.card, operation: local.request.uuidString,
                                                               generation: matched.generation, stream: stream))
            }
            if local?.audioStarted == true && activeAudioCall == nil { activeAudioCall = id }
            if local?.confirmed == true { owned.insert(id) }
        }
        let changedCall = focus != nil && focus != next.id
        let switchingAudio = changedCall && next.id.map { id in
            if owned.contains(id) { return true }
            if let matched = cards.first(where: { $0.id == id.card })?.calls.first(where: { CallID(id.card, $0) == id }) {
                return local?.matches(id, matched) == true
            }
            return false
        } == true
        if changedCall {
            ringerSilenced = false
            if let focus, owned.contains(focus) {
                if muted || requestedMute { mutedCalls.insert(focus) } else { mutedCalls.remove(focus) }
            }
            if !switchingAudio && (local?.confirmed == true || activeAudioCall != nil) {
                cancelControls()
                local = nil
                stopAudio()
            } else if let control = local, let callID = control.call, !liveIDs.contains(callID) {
                cancelControls()
                local = nil
                if !switchingAudio { stopAudio() }
            }
            keepMute(switchingAudio && next.id.map(mutedCalls.contains) == true)
        } else if let control = local, let callID = control.call, !liveIDs.contains(callID) {
            // Gone before any status had moved the focus to it.
            cancelControls()
            local = nil
        }
        focus = next.id
        heldCall = next.held
        waitingCall = next.waiting
        otherRinging = next.waiting?.call
        if let id = next.id, local?.call == nil {
            switch next.phase {
            case .connecting, .active:
                local?.call = id
                if local?.audioStarted == true && activeAudioCall == nil { activeAudioCall = id }
                if local?.confirmed == true { owned.insert(id) }
            default:
                if local?.confirmed == true || local?.appAudio == true { stopAudio() }
                local = nil
            }
        }
        if case .assistant = next.phase, let control = local, control.action != .takeover {
            local = nil
            if control.confirmed || control.appAudio { stopAudio() }
        }
        if case let .active(cardID, call) = next.phase {
            let id = CallID(cardID, call)
            // The gateway blocks the uplink from the moment it starts waiting.
            // Stop capture here too, independently of the owner's mute choice.
            if call.queue != nil { queueLocks.remove(id) }
            if call.state == "active", call.queue != nil || queueLocks.contains(id) {
                if muted || requestedMute { mutedInQueue.insert(id) }
                if mutedInQueue.contains(id) && !muted { muted = true; requestedMute = true }
                if activeAudioCall == id && (!queueActive || changedCall) { audio.setMic(false) }
            } else if call.state == "active", queueActive, activeAudioCall == id, !changedCall {
                mutedInQueue.remove(id)
                if !muted && !requestedMute && ending == nil { audio.setMic(true) }
            }
            if local?.matches(id, call) == true && local?.confirmed == true {
                parked = nil
                if claimTask == nil { local = nil }
            }
            if call.state == "held" {
                if let playing = activeAudioCall, playing == id || !liveIDs.contains(playing) { pauseAudio() }
                // Cross-card active call ended while our call was held on another card: auto-resume.
                if next.held == nil && next.waiting == nil && local == nil && autoResuming != id,
                   case let .active(prevCard, prevCall) = prevPhase, prevCall.state == "active", prevCard != cardID,
                   owned.contains(id) {
                    autoResuming = id
                    _ = setHeld(false, cardID: cardID, generation: call.generation)
                }
            } else if call.state == "active" && owned.contains(id) && activeAudioCall != id && local == nil && ending == nil {
                autoResuming = nil
                Task { [weak self] in await self?.startOwnAudio() }
            }
        }
        resumeParked()
        askWhose()
        if local?.call != nil || local == nil { reconcileTask?.cancel(); reconcileTask = nil }
        if case .elsewhere = next.phase, listening { stopAudio() }
        guard phase != next.phase else { return }
        endTimer?.cancel()
        phase = next.phase
        if case .ended = phase {
            local = nil
            owned.removeAll()
            switchingOps = 0
            switching = false
            if !changedCall || activeAudioCall != nil { stopAudio() }
            endTimer = Task { [weak self] in
                do { try await Task.sleep(for: .seconds(2)) } catch { return }
                self?.phase = .idle
            }
        }
    }

    private func startOwnAudio() async {
        guard case let .active(card, call) = phase, call.state == "active", ending == nil, local == nil else { return }
        let id = CallID(card, call)
        // The gateway drops the sound of a call that is still on hold there.
        guard owned.contains(id), activeAudioCall != id, parked?.id != id || parked?.held == false else { return }
        await startAudio(card, mic: true)
    }

    /// Once the other call turns out not to be ours, the caller put on hold for it comes back.
    @discardableResult private func resumeParked() -> Task<Void, Never>? {
        guard let waiting = parked, local == nil else { return nil }
        if let resuming = waiting.resuming { return resuming }
        let id = waiting.id
        guard let state = liveState(id), owned.contains(id), !endingCalls.contains(id),
              !owned.contains(where: { $0 != id && liveState($0) == "active" }) else {
            parked = nil
            return nil
        }
        guard waiting.held || state == "held" else { return nil }
        let task = Task { [weak self] in
            guard let self, parked?.id == id else { return }
            let ok = await setHeld(false, cardID: id.card, generation: id.generation, parked: true).value
            guard parked?.id == id else { return }
            if ok {
                let note = parked?.note
                parked = nil
                if let note { notice = note }
                await startOwnAudio()
            } else if waiting.tries > 1 {
                // Tried again when a status still shows it on hold.
                parked?.held = false
                parked?.tries -= 1
                parked?.resuming = nil
            } else { parked = nil }
        }
        parked?.resuming = task
        return task
    }

    /// The hold for an answer takes the assistant off its call and gives that
    /// call to us, even if the answer then fails or is given up. No status says
    /// so. Unless we ask, its caller hears nobody, and nobody can end it.
    private func askWhose() {
        guard let id = overtaken, local == nil else { return }
        guard let (card, call) = live(id), !owned.contains(id) else { overtaken = nil; return }
        if handoverLimit == nil {
            awaitsHandover = true
            handoverLimit = Task { [weak self, handoverWait] in
                do { try await Task.sleep(for: handoverWait) } catch { return }
                self?.awaitsHandover = false
            }
        }
        guard asking == nil, !Self.hasAssistant(card, call) else { return } // for now it goes on
        asking = Task { [weak self, api, stream, askAgain] in
            // It may take the gateway a moment to see that the assistant has left.
            var refusals = 0
            while refusals < 5, !Task.isCancelled {
                let identity = CallScope(generation: id.generation, operation: UUID().uuidString, state: "owned", stream: stream)
                let answer: DialStatus? = try? await api.send("POST", callPath(id.card) + "dial-status", call: identity)
                guard !Task.isCancelled, let self else { return }
                guard live(id) != nil, !owned.contains(id) else { overtaken = nil; return }
                if answer?.state == "placed" {
                    overtaken = nil
                    owned.insert(id)
                    if local == nil, !owned.contains(where: { $0 != id && liveState($0) == "active" }) { notice = "AI 已退出，这通电话转给你了" }
                    update(cards)
                    return
                }
                if answer != nil { refusals += 1 }
                do { try await Task.sleep(for: askAgain) } catch { return }
            }
            if !Task.isCancelled { self?.overtaken = nil }
        }
    }

    // Contact details and AI deadlines may change without replacing the ringing leg.
    public func isRinging(_ cardID: String, _ call: LiveCall) -> Bool {
        guard case .ringing = phase else { return false }
        return focus == CallID(cardID, call)
    }

    public func toggleRinger() {
        guard case .ringing = phase else { return }
        ringerSilenced.toggle()
    }

    public func answer() async { await beginAnswer()?.value }

    // The tap must change phase in the current main-actor turn, even if
    // microphone permission or the modem's recovery window delays the POST.
    public func beginAnswer(prepare: @escaping @MainActor () async throws -> Void = {}) -> Task<Void, Never>? {
        guard case let .ringing(cardID, call, _, _) = phase else { return nil }
        return begin(LocalCall(action: .answer, card: cardID, number: call.number, call: focus), prepare: prepare)
    }

    public func beginAnswerWaiting(holdCurrent: Bool,
                                   prepare: @escaping @MainActor () async throws -> Void = {}) -> Task<Void, Never>? {
        guard let waiting = waitingCall else { return beginAnswer(prepare: prepare) }
        if let focus { protectFromVoicemail(generation: focus.generation) }
        cancelContinuedRedial()
        let prev: (cardID: String, call: LiveCall, assistant: Bool)? = {
            switch phase {
            case let .active(cid, c): return (cid, c, false)
            case let .assistant(cid, c, _): return (cid, c, true)
            default: return nil
            }
        }()
        // A call still connecting cannot be put on hold. Never abandon its
        // operation while switching the same audio engine to a second card:
        // the gateway would go on dialing, and open the microphone to whoever
        // answers.
        if case .connecting = phase, ending == nil {
            if holdCurrent && redialing {
                notice = "请先停止重拨，再接听来电"
                return nil
            }
            if holdCurrent, let local, local.action != .dial {
                notice = "上一通正在接通，请稍后再接听"
                return nil
            }
            _ = beginEnd()
            stopAudio()
        }
        // The end of the call being left is not the new call's: detach it, and
        // answer only once it is through.
        let hangingUp = ending, leaving = focus
        if hangingUp != nil {
            if let leaving { endingCalls.insert(leaving) }
            cancelControls()
        }
        var control = LocalCall(action: .answer, card: waiting.cardID, number: waiting.call.number,
                                call: CallID(waiting.cardID, waiting.call))
        control.holdCurrent = holdCurrent
        control.previous = prev
        return begin(control) { [weak self] in
            try await prepare()
            guard let hangingUp, await !hangingUp.value, let self else { return }
            guard let leaving else { throw APIError.rejected("上一通没能挂断，请重试") }
            // It may have failed because the other side was faster.
            guard liveState(leaving) != nil else { return }
            endingCalls.remove(leaving)
            throw APIError.rejected("上一通没能挂断，请重试")
        }
    }

    public func declineWaiting() async {
        guard let waiting = waitingCall else { return }
        let id = CallScope(generation: waiting.call.generation, operation: nil, state: "ringing", stream: stream)
        await post("decline", cardID: waiting.cardID, identity: id)
    }

    public func setHeld(_ held: Bool, cardID: String? = nil, generation: String? = nil) -> Task<Bool, Never> {
        setHeld(held, cardID: cardID, generation: generation, parked: false)
    }

    private func setHeld(_ held: Bool, cardID: String?, generation: String?, parked automatic: Bool) -> Task<Bool, Never> {
        let resolved: (cardID: String, call: LiveCall)? = {
            if let cardID, let generation {
                if let c = cards.first(where: { $0.id == cardID })?.calls.first(where: { $0.generation == generation }) {
                    return (cardID, c)
                }
            }
            if case let .active(cid, c) = phase { return (cid, c) }
            if let h = heldCall, !held { return (h.cardID, h.call) }
            return nil
        }()
        guard let (cid, live) = resolved else { return Task { false } }
        // Resumed now, it would go on next to the one being answered.
        if !held, let local, local.action == .answer, !local.confirmed { return Task { false } }
        // From here on it is the owner's choice.
        if !automatic, parked?.id == CallID(cid, live) { parked = nil }
        beginSwitch()
        return enqueueControl { [weak self] in
            guard let self else { return false }
            defer { self.endSwitch() }
            guard !automatic || local == nil else { return false }
            // Cross-card resume: hold any other active card first.
            if !held, case let .active(otherCard, otherCall) = phase, otherCard != cid, otherCall.state == "active" {
                if !automatic { parked = nil } // this hold is the owner's
                let otherScope = CallScope(generation: otherCall.generation, operation: nil, state: "owned", stream: stream)
                guard await postBool("hold", cardID: otherCard, identity: otherScope, body: ["held": true]) else { return false }
                settle(CallID(otherCard, otherCall), held: true)
            }
            let scope = CallScope(generation: live.generation, operation: nil, state: "owned", stream: stream)
            let ok = await postBool("hold", cardID: cid, identity: scope, body: ["held": held])
            if ok {
                let targetID = CallID(cid, live)
                settle(targetID, held: held)
                if held, activeAudioCall == targetID { pauseAudio() }
            }
            return ok
        }
    }

    public func swapCalls() -> Task<Bool, Never> {
        guard let held = heldCall else { return Task { false } }
        if case let .active(activeCard, activeCall) = phase, activeCard != held.cardID, activeCall.state == "active" {
            let activeID = CallID(activeCard, activeCall), heldID = CallID(held.cardID, held.call)
            parked = nil // from here on it is the owner's choice
            beginSwitch()
            return enqueueControl { [weak self] in
                guard let self else { return false }
                defer { self.endSwitch() }
                let s1 = CallScope(generation: activeID.generation, operation: nil, state: "owned", stream: stream)
                guard await postBool("hold", cardID: activeCard, identity: s1, body: ["held": true]) else { return false }
                settle(activeID, held: true)
                let s2 = CallScope(generation: heldID.generation, operation: nil, state: "owned", stream: stream)
                guard await postBool("hold", cardID: heldID.card, identity: s2, body: ["held": false]) else { return false }
                settle(heldID, held: false)
                return true
            }
        }
        return setHeld(false, cardID: held.cardID, generation: held.call.generation)
    }

    public func dial(_ number: String, cardID: String) async {
        await beginDial(number, cardID: cardID)?.value
    }

    public func beginDial(_ number: String, cardID: String, redial: Bool = false,
                          prepare: @escaping @MainActor () async throws -> Void = {}) -> Task<Void, Never>? {
        switch phase {
        case .idle, .ended: break
        default: return nil
        }
        guard let to = dialNumber(from: number) else {
            notice = "号码要 3 到 20 位"
            return nil
        }
        guard !redial || to.count(where: \.isNumber) >= 5 else {
            notice = "号码至少 5 位才能自动重拨"
            return nil
        }
        previousAttempts = 0
        return begin(LocalCall(action: .dial, card: cardID, number: to, redial: redial), prepare: prepare)
    }

    public func takeOver(prepare: @escaping @MainActor () async throws -> Void = {}) async {
        guard case let .assistant(cardID, call, _) = phase, local == nil else { return }
        await begin(LocalCall(action: .takeover, card: cardID, number: call.number, call: focus), prepare: prepare).value
    }

    private func callError(_ error: any Error) -> String? {
        guard let text = operationErrorText(error) else { return nil }
        switch text {
        case "SIM 卡未就绪，暂时无法发送短信": return "卡还没准备好，暂时无法通话"
        case "模组忙，请稍后重试": return "卡正忙，请稍后重试"
        // The app's own Card.callIssue, where the module is meant.
        case let issue where issue.contains("打不了电话"): return issue
        default: return text.replacingOccurrences(of: "设备", with: "卡").replacingOccurrences(of: "模组", with: "卡")
        }
    }

    private func begin(_ control: LocalCall,
                       prepare: @escaping @MainActor () async throws -> Void = {}) -> Task<Void, Never> {
        cancelContinuedRedial()
        endTimer?.cancel()
        local = control
        notice = nil
        if control.action == .answer {
            if let prev = control.previous, control.holdCurrent, !prev.assistant,
               owned.contains(CallID(prev.cardID, prev.call)) {
                heldCall = HeldCall(cardID: prev.cardID, call: prev.call)
            }
            // A second tap must not find it waiting any more.
            if let waiting = waitingCall, let target = control.call,
               CallID(waiting.cardID, waiting.call) == target {
                waitingCall = nil
                otherRinging = nil
            }
        }
        phase = .connecting(cardID: control.card, number: control.number)
        return run(control, prepare: prepare)
    }

    @discardableResult private func run(_ control: LocalCall,
                                        prepare: @escaping @MainActor () async throws -> Void = {}) -> Task<Void, Never> {
        let task = Task {
            await claim(control, prepare: prepare)
            await resumeParked()?.value
        }
        claimTask = task
        return task
    }

    // Resolve ownership inside the original tap's preparation. Neither route
    // submits a call. Only claim() may send the gateway request.
    public func prepareAudio(using start: SystemCallStart?, beforeFallback: () -> Void = {}) async throws {
        guard let control = local, !control.submitted else { throw CancellationError() }
        let route = try await start?.wait() ?? .app
        guard local?.request == control.request, case .connecting = phase,
              ending == nil, !Task.isCancelled else { throw CancellationError() }
        systemMuteEnabled = route == .system
        if route == .app {
            beforeFallback()
            try audio.prepareAppCall()
            local?.appAudio = true
        }
    }

    private func abandonPreparation() {
        if local?.action == .takeover && listening { audio.restoreListening() }
        else if local?.appAudio == true { dropAudio() }
        local = nil
    }

    /// Stops the sound of a call given up. A mute still set is that of the one left for it.
    private func dropAudio() {
        if let prev = local?.previous, owned.contains(CallID(prev.cardID, prev.call)) { pauseAudio() } else { stopAudio() }
    }

    private func claim(_ control: LocalCall, prepare: @MainActor () async throws -> Void) async {
        guard local?.request == control.request else { return }
        defer { if local?.request == control.request { claimTask = nil } }
        if control.action != .takeover && listening {
            stopAudio()
        }
        var uncertain: APIError? = control.submitted ? .lost : nil
        do {
            try await prepare()
            try Task.checkCancellation()
            // A replacement call or AI pickup can arrive during permission.
            guard local?.request == control.request else { return }
            // Cross-card Answer Waiting: hold or hang up the other card first.
            // Keep an AI assistant call running uninterrupted when answering on the other card.
            let prevEnding: Bool = {
                if control.action == .answer, let prev = control.previous {
                    return endingCalls.contains(CallID(prev.cardID, prev.call))
                }
                return false
            }()
            if control.action == .answer, !control.submitted, let prev = control.previous, prev.cardID != control.card,
               !prevEnding, live(CallID(prev.cardID, prev.call)) != nil {
                let prevScope = CallScope(generation: prev.call.generation, operation: nil,
                                          state: prev.assistant ? "assistant" : "owned", stream: stream)
                if control.holdCurrent && prev.call.state == "active" && !prev.assistant {
                    let id = CallID(prev.cardID, prev.call)
                    parked = ParkedCall(id: id)
                    let isHeld = try await leave { [api] in
                        let _: OK = try await api.send("POST", callPath(prev.cardID) + "hold", ["held": true],
                                                       timeout: 15, call: prevScope)
                    }
                    if parked?.id == id, !isHeld {
                        parked = nil
                    } else if parked?.id == id {
                        parked?.held = true
                        // The gateway drops the sound of a call on hold. Left
                        // running, it would not be started again on resume.
                        if activeAudioCall == id { pauseAudio() }
                    }
                    try Task.checkCancellation()
                    guard local?.request == control.request else { return }
                } else if !control.holdCurrent {
                    _ = try await leave { [api] in
                        let _: OK = try await api.send("POST", callPath(prev.cardID) + "hangup", nil,
                                                       timeout: 15, call: prevScope)
                    }
                }
            }
            // A call on another card has been dealt with. "Hang up" was not
            // about anyone else's call on this one, such as the assistant's.
            let hold = control.previous?.cardID != control.card || control.holdCurrent && !prevEnding
            let body: (any Encodable & Sendable)? = switch control.action {
            case .dial: ["to": control.number]
            case .answer where control.previous != nil: ["hold": hold]
            default: nil
            }
            local?.submitted = true
            // An assistant that has no sound yet is not in the status, so this
            // may be somebody else's call too. Then the gateway will say so.
            if control.action == .answer, hold, let card = cards.first(where: { $0.id == control.card }),
               let call = card.calls.first(where: {
                   $0.connected && CallID(card.id, $0) != control.call && !owned.contains(CallID(card.id, $0))
               }) {
                let id = CallID(card.id, call), assistant = Self.hasAssistant(card, call)
                // Somebody else's call on another card is no reason to stop
                // waiting for the one the assistant had.
                if assistant || overtaken.map({ $0.card == id.card || live($0) == nil }) ?? true { overtaken = id }
                // Asked again after a lost reply, the assistant may have left already.
                if assistant { local?.overtakes = id }
            }
            let answerScope = CallScope(generation: control.call?.generation ?? focus?.generation,
                                        operation: control.action == .dial ? control.request.uuidString : nil,
                                        state: control.expectedState, stream: stream)
            // A gateway without redial must reject this, never silently dial once.
            let endpoint = control.redial ? "redial" : control.action.rawValue
            var retries = answerRetries
            while true {
                do {
                    let _: OK = try await api.send("POST", callPath(control.card) + endpoint, body,
                                                  timeout: control.action == .takeover ? 15 : 30,
                                                  call: answerScope)
                    break
                } catch let error as APIError {
                    // The reply to an answer got lost, and the caller may be
                    // listening to nobody. Asking again is safe: the gateway
                    // confirms a call this phone already has.
                    guard control.action == .answer,
                          error == .lost || error == .badData || uncertain != nil && error == .unreachable else { throw error }
                    uncertain = error
                    if retries.isEmpty { throw error }
                    try await Task.sleep(for: retries.removeFirst())
                    guard local?.request == control.request else { return }
                }
            }
        } catch {
            guard local?.request == control.request else { return }
            if ending != nil || local?.leaving == true || Task.isCancelled && local?.submitted == true { return }
            if control.action == .dial, local?.submitted == true,
               error as? APIError == .lost || error as? APIError == .badData {
                notice = "不确定有没有拨出去，先别重拨"
                local?.uncertain = true
                update(cards)
                reconcileDial(control)
                return
            }
            if let uncertain, error as? APIError == uncertain, control.asks < 3 {
                // The call may be ours. The next status that shows it asks again.
                notice = "正在确认有没有接上…"
                local?.uncertain = true
                return
            }
            abandonPreparation()
            if control.action == .answer, error as? APIError == .rejected("没有正在响铃的来电") {
                if let uncertain, parked == nil { notice = callError(uncertain) }
                // Do not re-ring from a snapshot the answer response just invalidated.
                if cards.first(where: { $0.id == control.card })?.calls.contains(where: \.connected) == true {
                    update(cards)
                }
                return
            }
            if control.action == .dial && focus == nil { phase = .idle }
            let message = control.redial ? assistanceError(error) : callError(error)
            parked?.note = message
            update(cards)
            // Said once the first caller is back, if one has to be.
            if parked?.resuming == nil { notice = message }
            return
        }
        guard local?.request == control.request, ending == nil, !Task.isCancelled else { return }
        confirmLocalCall()
        if control.action == .dial { reconcileDial(control) }
        if focus != nil { update(cards) }
        if control.action == .takeover && listening {
            if let startingAudio { _ = await startingAudio.result }
            guard local?.request == control.request else { return }
            listening = false
            audio.setMic(!muted)
        } else {
            listening = false
            await startAudio(control.card, mic: true)
        }
        if local?.request == control.request, local?.confirmed == true, local?.call != nil, case .active = phase {
            local = nil
        }
    }

    /// Puts the call on another card on hold or hangs it up. False if that call
    /// is over or no longer ours: this must not keep the next caller waiting.
    private func leave(_ request: () async throws -> Void) async throws -> Bool {
        do {
            try await request()
            return true
        } catch APIError.rejected("通话已变化，请刷新后重试") {
            return false
        }
    }

    private struct DialStatus: Decodable, Sendable { let state: String }

    // Only a gateway queue barrier may resolve an empty snapshot before
    // the first matching leg. A failed query is never a reason to redial.
    private func reconcileDial(_ control: LocalCall) {
        guard local?.request == control.request, local?.call == nil else { return }
        reconcileTask?.cancel()
        let identity = scope("owned")
        reconcileTask = Task { [weak self, api] in
            while !Task.isCancelled {
                do { try await Task.sleep(for: .seconds(1)) } catch { return }
                guard self?.local?.request == control.request, self?.local?.call == nil else { return }
                guard let result: DialStatus = try? await api.send("POST", callPath(control.card) + "dial-status", call: identity),
                      !Task.isCancelled, let self, local?.request == control.request, local?.call == nil else { continue }
                if result.state == "ended" {
                    local = nil
                    update(cards)
                    return
                }
                if result.state == "placed", local?.uncertain == true {
                    notice = nil
                    confirmLocalCall()
                    await startAudio(control.card, mic: true)
                }
            }
        }
    }

    private func scope(_ state: String) -> CallScope {
        CallScope(generation: local?.call?.generation ?? focus?.generation,
                  operation: local?.action == .dial ? local?.request.uuidString : nil, state: state, stream: stream)
    }

    private func startAudio(_ cardID: String, mic: Bool) async {
        audioRevision += 1
        let revision = audioRevision
        let previous = startingAudio
        let targetCall = local?.call ?? focus
        let identity = scope(mic ? "owned" : "assistant")
        activeAudioCall = targetCall
        if mic && local?.confirmed == true { local?.audioStarted = true }
        let task = Task { [audio] in
            // An engine waiting for permission may finish starting even after stop().
            // Finish its teardown before the next call can open the same engine.
            if let previous { _ = await previous.result }
            try Task.checkCancellation()
            defer { if Task.isCancelled { audio.stop() } }
            audio.bind(identity)
            if mic && (muted || requestedMute || queueActive) {
                try await audio.startMuted(cardID: cardID)
            } else {
                try await audio.start(cardID: cardID, mic: mic)
            }
        }
        startingAudio = task
        do { try await task.value }
        catch {
            if revision == audioRevision {
                stopAudio()
                notice = callError(error)
            }
        }
        if revision == audioRevision {
            startingAudio = nil
            if mic && (muted || queueActive) { audio.setMic(false) }
        }
    }

    private func stopAudio() {
        audioRevision += 1
        activeAudioCall = nil
        startingAudio?.cancel()
        audio.stop()
        muted = false
        requestedMute = false
        listening = false
    }

    /// Stops the sound of a call that goes on hold, where it stays muted.
    private func pauseAudio() {
        let keep = muted || requestedMute
        stopAudio()
        keepMute(keep)
    }

    private func keepMute(_ on: Bool) {
        if muted != on { muted = on }
        if requestedMute != on { requestedMute = on }
    }

    public func listen(_ on: Bool) async {
        guard case let .assistant(cardID, _, _) = phase, local == nil, listening != on else { return }
        notice = nil
        if on {
            listening = true
            await startAudio(cardID, mic: false)
        } else { stopAudio() }
    }

    public func setMuted(_ on: Bool) {
        guard !queueActive || on else { return }
        let isActive: Bool = if case .active = phase { true } else { false }
        guard local?.confirmed == true || isActive else { return }
        requestedMute = on
        if on || !systemMuteEnabled { applyMute(on) }
    }

    private func applyMute(_ on: Bool) {
        guard muted != on else { return }
        muted = on
        // CallKit can change mute while takeover is pending. claim() applies
        // the final state once the gateway has actually granted the mic.
        if !listening && !queueActive { audio.setMic(!on) }
    }

    public func confirmSystemMute(_ on: Bool, external: Bool = false) {
        if queueActive && !on { return }
        if external { requestedMute = on }
        applyMute(on || requestedMute)
    }

    public func rejectSystemMute() {
        requestedMute = true
        applyMute(true)
        notice = "静音没切换成，麦克风现在是关的"
    }

    @discardableResult private func post(_ action: String, cardID: String, identity: CallScope,
                                          body: [String: String]? = nil) async -> Bool {
        let revision = actionRevision
        notice = nil
        do {
            let _: OK = try await api.send("POST", callPath(cardID) + action, body, call: identity)
            return true
        } catch {
            if revision == actionRevision { notice = callError(error) }
            return false
        }
    }

    @discardableResult private func postBool(_ action: String, cardID: String, identity: CallScope,
                                              body: [String: Bool]) async -> Bool {
        let revision = actionRevision
        notice = nil
        do {
            let _: OK = try await api.send("POST", callPath(cardID) + action, body, call: identity)
            return true
        } catch {
            if revision == actionRevision { notice = callError(error) }
            return false
        }
    }

    public func decline() async {
        guard case let .ringing(cardID, _, _, _) = phase else { return }
        await post("decline", cardID: cardID, identity: scope("ringing"))
    }

    private func cancelControls() {
        actionRevision += 1
        lastDigit?.cancel()
        lastDigit = nil
        ending = nil
    }

    @discardableResult public func hangup() async -> Bool { await endCall().value }

    // A relaunch does not resume audio, adopt the old call, or restart redial.
    // The only action offered is an explicit hangup, with the original scope.
    public func canEndPrevious(cardID: String, call: LiveCall) -> Bool {
        guard case let .elsewhere(id, current) = phase, id == cardID,
              let handle = recoveryLibrary?.lastOutgoing, handle.stream != stream,
              handle.matches(cardID, call), handle.matches(id, current) else { return false }
        return current.state == "dialing" || current.state == "alerting" ||
               current.state == "active" || current.state == "held"
    }

    @discardableResult public func endPrevious(cardID: String, call: LiveCall) async -> Bool {
        guard !endingPrevious, canEndPrevious(cardID: cardID, call: call),
              let handle = recoveryLibrary?.lastOutgoing else { return false }
        endingPrevious = true
        defer { endingPrevious = false }
        let identity = CallScope(generation: handle.generation, operation: handle.operation,
                                 state: "owned", stream: handle.stream)
        let ok = await post("hangup", cardID: cardID, identity: identity)
        if ok, recoveryLibrary?.lastOutgoing == handle { recoveryLibrary?.rememberOutgoing(nil) }
        return ok
    }

    public func endCall(cardID targetCard: String?, generation targetGen: String?) -> Task<Bool, Never> {
        cancelContinuedRedial()
        guard let targetCard, let targetGen else { return endCall() }
        protectFromVoicemail(generation: targetGen)
        if let ending, current?.card == targetCard, current?.generation == targetGen { return ending }
        if let call = cards.first(where: { $0.id == targetCard })?.calls.first(where: { $0.generation == targetGen }) {
            if case .connecting = phase, current == CallID(targetCard, call) { return endCall() }
            let state: String = call.incoming && !call.connected ? "ringing"
                : (cards.first(where: { $0.id == targetCard })?.assistant.active == true ? "assistant" : "owned")
            if let sysID = systemCalls.systemID(cardID: targetCard, recordID: call.recordId) {
                systemCalls.requestedHangup(sysID)
            }
            let callID = CallID(targetCard, call)
            endingCalls.insert(callID)
            let identity = CallScope(generation: targetGen, operation: nil, state: state, stream: stream)
            return enqueueControl { [weak self] in
                guard let self else { return false }
                let ok = await post("hangup", cardID: targetCard, identity: identity)
                if !ok { endingCalls.remove(callID) }
                return ok
            }
        }
        // A delayed action for a retired system UUID must not hang up a
        // new dial that has already reused its card.
        return Task { false }
    }

    public func endCall() -> Task<Bool, Never> {
        cancelContinuedRedial()
        if let focus { protectFromVoicemail(generation: focus.generation) }
        return beginEnd()
    }

    private func beginEnd() -> Task<Bool, Never> {
        if let ending { return ending }
        guard let cardID = local?.card ?? focus?.card else { return Task { false } }
        let state: String
        switch phase {
        case .assistant: state = "assistant"
        case .connecting, .active: state = "owned"
        default: return Task { false }
        }
        let identity = scope(state)
        cancelControls()
        let revision = actionRevision
        if parked?.id == current { parked = nil }
        if local?.action == .answer, local?.confirmed == false {
            if local?.leaving == false { local?.asks = 0 }
            local?.leaving = true
            local?.uncertain = false
            parked?.note = nil
        }
        let request = local
        // A lost hangup request must not leave a live audio socket authorizing
        // more retries. Keep the UI until the gateway confirms the call ended.
        if redialing {
            local?.uncertain = false
            local?.audioStarted = false
            stopAudio()
        }
        systemCalls.requestedHangup()
        claimTask?.cancel()
        reconcileTask?.cancel()
        let task = Task { () -> Bool in
            defer { if actionRevision == revision { ending = nil } }
            if let request, request.leaving { return await endAnswer(request) }
            if let request, !request.submitted {
                if local?.request == request.request { abandonPreparation(); update(cards) }
                return true
            }
            let success = await post("hangup", cardID: cardID, identity: identity)
            if success, let request, local?.request == request.request, focus == nil {
                local = nil
                update(cards)
            }
            return success
        }
        ending = task
        return task
    }

    /// Ends a call whose answer the gateway has not confirmed: either it has
    /// picked up for us, or the call still rings there and is declined.
    private func endAnswer(_ control: LocalCall) async -> Bool {
        let revision = actionRevision
        notice = nil
        var states = control.submitted ? ["owned", "ringing"] : ["ringing"]
        var failure: APIError?
        while !states.isEmpty {
            let state = states.removeFirst()
            // Another phone or the AI may have it by now. The gateway checks that too.
            if state == "ringing", let call = control.call.flatMap(live)?.call, call.connected || call.state == "answering" { break }
            do {
                let _: OK = try await api.send("POST", callPath(control.card) + "hangup",
                                               call: CallScope(generation: control.call?.generation, operation: nil,
                                                               state: state, stream: stream))
                return true
            } catch {
                failure = error as? APIError
                guard case .rejected? = failure else { break }
            }
        }
        if let failure, revision == actionRevision { notice = callError(failure) }
        guard local?.request == control.request else { return failure == nil }
        switch failure {
        case nil, .rejected?: break
        default:
            guard control.asks < 3 else { break }
            // Home may not have heard it. The next status that shows the call tries again.
            local?.uncertain = true
            return false
        }
        abandonPreparation()
        update(cards)
        return failure == nil
    }

    public func providerReset(_ id: UUID) async -> Bool {
        cancelContinuedRedial()
        guard systemCalls.invalidate(id) else { return false }
        let success = await hangup()
        if !success { notice = "没能确认挂断，请再挂一次" }
        return success
    }

    // MARK: Continue an answered automatic dial

    public func protectFromVoicemail(generation: String) {
        guard !generation.isEmpty, !protectedVoicemail.contains(generation),
              cards.contains(where: { $0.calls.contains { $0.generation == generation && $0.redial != nil } }) else { return }
        protectedVoicemail.insert(generation)
    }

    private func updateRedialProtection(_ liveIDs: Set<CallID>) {
        if !protectedVoicemail.isEmpty {
            let stillLive = protectedVoicemail.intersection(liveIDs.map(\.generation))
            if stillLive != protectedVoicemail { protectedVoicemail = stillLive }
        }
        let answered = cards.flatMap(\.calls).filter { $0.redial != nil && $0.connected && !$0.generation.isEmpty }
        voicemailDeadlines = voicemailDeadlines.filter { known in answered.contains { $0.generation == known.key } }
        for call in answered where voicemailDeadlines[call.generation] == nil {
            voicemailDeadlines[call.generation] = .some(VoicemailCheck.deadline(answered: call.answeredAt, now: now()))
        }
        for card in cards {
            for call in card.calls where call.redial != nil {
                if liveIDs.count > 1 || call.state == "held" || call.queue != nil || card.assistant.active {
                    protectFromVoicemail(generation: call.generation)
                }
            }
        }

        // Once any other leg has appeared, even very briefly, an eventual
        // empty status must not resurrect this request.
        if let pending = pendingRedial {
            guard let card = cards.first(where: { $0.id == pending.id.card }), !card.assistant.active,
                  let origin = redialOrigin, liveIDs.isEmpty ||
                    (liveIDs == [pending.id] && card.calls.count == 1 &&
                     card.calls[0].operation == origin.operation && card.calls[0].state == "active" &&
                     !card.calls[0].incoming && card.calls[0].queue == nil &&
                     dialNumber(from: card.calls[0].number) == origin.number) else {
                cancelContinuedRedial()
                return
            }
        } else if let origin = redialOrigin, local?.request.uuidString != origin.operation,
                  !cards.contains(where: { $0.calls.contains { $0.operation == origin.operation } }) {
            redialOrigin = nil
        }
    }

    public func canContinueRedial(cardID: String, generation: String) -> Bool {
        guard !generation.isEmpty, !continuingRedial, !changingQueue, !switching, ending == nil,
              waitingCall == nil, heldCall == nil, case let .active(cid, call) = phase,
              cid == cardID, call.generation == generation, !call.incoming, call.state == "active",
              call.redial != nil, call.queue == nil, !queuePending, let origin = redialOrigin,
              origin.card == cid, call.operation == origin.operation, dialNumber(from: call.number) == origin.number,
              let focus, focus == CallID(cid, call), owned.contains(focus), !endingCalls.contains(focus) else { return false }
        return cards.allSatisfy { $0.id == cid ? $0.calls == [call] : $0.calls.isEmpty }
    }

    public func allowsVoicemailDetection(cardID: String, generation: String) -> Bool {
        !protectedVoicemail.contains(generation) && canContinueRedial(cardID: cardID, generation: generation)
    }

    /// Nil once the time for it is over, or when it was never known.
    public func voicemailDeadline(generation: String) -> ContinuousClock.Instant? {
        guard let known = voicemailDeadlines[generation], let deadline = known, .now < deadline else { return nil }
        return deadline
    }

    public func cancelContinuedRedial() {
        guard pendingRedial != nil else { return }
        pendingRedial = nil
        continuingRedial = false
    }

    /// The gateway retires the old redial operation at answer. Both the
    /// scoped hangup ACK and a subsequent empty snapshot are required to
    /// start another one. Either may arrive first. Explicit End always wins.
    @discardableResult public func continueRedial(
        cardID: String, generation: String, ready: @escaping @MainActor () -> Bool,
        restart: @escaping @MainActor (String, String) -> Void
    ) async -> Bool {
        guard !Task.isCancelled, ready(), canContinueRedial(cardID: cardID, generation: generation),
              let focus, let origin = redialOrigin, case let .active(_, call) = phase,
              let progress = call.redial else { return false }
        let attempts = displayedRedialAttempt(progress.attempt)
        let token = UUID()
        protectFromVoicemail(generation: generation)
        pendingRedial = (token, focus)
        continuingRedial = true
        defer { if pendingRedial?.token == token { cancelContinuedRedial() } }
        let keepMuted = muted || requestedMute
        guard await beginEnd().value else { return false }
        let deadline = ContinuousClock.now + .seconds(8)
        while pendingRedial?.token == token, !Task.isCancelled, ready(), ContinuousClock.now < deadline {
            if self.focus == nil && cards.allSatisfy({ $0.calls.isEmpty }) {
                guard cards.contains(where: { $0.id == cardID }) else { return false }
                switch phase {
                case .ended, .idle: break
                default: return false
                }
                cancelContinuedRedial()
                redialOrigin = nil
                restart(origin.number, origin.card)
                if let local, local.redial, local.card == origin.card, local.number == origin.number {
                    previousAttempts = attempts
                    if keepMuted {
                        requestedMute = true
                        muted = true
                    }
                }
                return true
            }
            do { try await Task.sleep(for: .milliseconds(50)) } catch { return false }
        }
        // Still wanted by the caller, who should not go on waiting for it.
        if pendingRedial?.token == token, !Task.isCancelled { notice = "电话已挂断，没能继续重拨" }
        return false
    }

    public func skipAssistant() async {
        guard case let .ringing(cardID, _, _, _) = phase else { return }
        await post("assistant/skip", cardID: cardID, identity: scope("ringing"))
    }

    public func assistantNow() async {
        guard case let .ringing(cardID, _, _, _) = phase else { return }
        await post("assistant", cardID: cardID, identity: scope("ringing"))
    }

    private var queueActive: Bool {
        if case let .active(_, call) = phase { return call.queue != nil || queuePending }
        return false
    }

    private func assistanceError(_ error: any Error) -> String? {
        switch error as? APIError {
        case .rejected("家里的号码托管出错了（404）"), .rejected("家里的号码托管出错了（405）"):
            return "家里的号码托管版本太旧，更新后才能用"
        default: return callError(error)
        }
    }

    private struct QueueControl: Encodable, Sendable {
        let enabled: Bool
        let speakOnHuman: Bool?
        let initialKey: String?
        let initialKeyExpiresAt: Int64? // by the gateway's clock
        let queueRevision: Int?
    }

    /// Close capture synchronously on the tap. Never retry a key-bearing
    /// request, even if the network loses the response.
    @discardableResult public func beginQueue(_ enabled: Bool, cardID: String, generation: String,
                                                speakOnHuman: Bool = false,
                                                initialKey: QueueKeyOffer? = nil) -> Task<Bool, Never>? {
        guard case let .active(card, call) = phase, cardID == card, !generation.isEmpty,
              generation == call.generation, !call.incoming, call.state == "active",
              enabled != queueActive, !changingQueue, ending == nil, !switching,
              !continuingRedial, !endingCalls.contains(CallID(card, call)) else { return nil }
        let id = CallID(card, call)
        if let offer = initialKey {
            guard enabled, call.queueFeatures == true, offer.isCurrent(for: generation),
                  offer.key.count == 1, "0123456789*#".contains(offer.key) else { return nil }
        }
        if enabled {
            guard waitingCall == nil, heldCall?.cardID != card else { return nil }
            queueLocks.insert(id)
            if muted || requestedMute { mutedInQueue.insert(id) }
            audio.setMic(false)
        }
        protectFromVoicemail(generation: generation)
        changingQueue = true
        let identity = CallScope(generation: generation, operation: nil, state: "owned", stream: stream)
        let revision = actionRevision
        notice = nil
        return Task { [weak self] in
            guard let self else { return false }
            defer { changingQueue = false }
            guard actionRevision == revision, case let .active(liveCard, live) = phase,
                  id == CallID(liveCard, live), live.state == "active", !switching,
                  !endingCalls.contains(id), ending == nil, live.queueRevision == call.queueRevision,
                  !enabled || (live.queue == nil && waitingCall == nil && heldCall?.cardID != card),
                  initialKey?.isCurrent(for: generation) != false else {
                if enabled { releaseLocalLock(id) }
                return false
            }
            let request = QueueControl(enabled: enabled,
                                       speakOnHuman: enabled && call.queueFeatures == true ? speakOnHuman : nil,
                                       initialKey: initialKey?.key,
                                       initialKeyExpiresAt: initialKey.map {
                                           (api.gatewayTime() ?? Int64(now().timeIntervalSince1970 * 1000)) + $0.timeLeft()
                                       },
                                       queueRevision: call.queueFeatures == true ? call.queueRevision : nil)
            do {
                let _: OK = try await api.send("POST", callPath(card) + "queue", request, call: identity)
                // This may be an explicit cancellation of a start whose reply
                // was lost. If queue status arrived, update() owns the gate.
                if !enabled { releaseLocalLock(id) }
                return true
            } catch {
                if revision == actionRevision {
                    if enabled {
                        switch error as? APIError {
                        case .rejected, .unreachable, .untrusted, .unpaired:
                            releaseLocalLock(id)
                        default: break
                        }
                    }
                    notice = assistanceError(error)
                }
                return false
            }
        }
    }

    private func releaseLocalLock(_ id: CallID) {
        guard queueLocks.remove(id) != nil, case let .active(card, live) = phase,
              id == CallID(card, live), live.state == "active", live.queue == nil,
              activeAudioCall == id, ending == nil, !endingCalls.contains(id) else { return }
        mutedInQueue.remove(id)
        if !muted && !requestedMute { audio.setMic(true) }
    }

    @discardableResult public func setQueue(_ enabled: Bool, cardID: String, generation: String,
                                              speakOnHuman: Bool = false,
                                              initialKey: QueueKeyOffer? = nil) async -> Bool {
        await beginQueue(enabled, cardID: cardID, generation: generation,
                         speakOnHuman: speakOnHuman, initialKey: initialKey)?.value ?? false
    }

    public func queueReplay(cardID: String, generation: String) async throws -> QueueReplay {
        func valid() -> Bool {
            guard case let .active(card, live) = phase, !live.incoming, card == cardID,
                  live.generation == generation, live.state == "active", !changingQueue,
                  live.queue?.needsOwner == true, live.queue?.canReplay == true,
                  !switching, ending == nil, waitingCall == nil, !generation.isEmpty else { return false }
            return !endingCalls.contains(CallID(card, live))
        }
        guard valid() else { throw CancellationError() }
        let identity = CallScope(generation: generation, operation: nil, state: "owned", stream: stream)
        let revision = actionRevision
        let replay: QueueReplay = try await api.send("POST", callPath(cardID) + "queue/replay", OKBody(),
                                                    timeout: 5, call: identity)
        guard !Task.isCancelled, revision == actionRevision, valid() else { throw CancellationError() }
        return replay
    }

    private struct OKBody: Encodable, Sendable {}

    public func sendDigits(_ digits: String) -> Task<Bool, Never> {
        guard case let .active(cardID, call) = phase, call.state == "active", !queueActive,
              !changingQueue, !continuingRedial, ending == nil else { return Task { false } }
        protectFromVoicemail(generation: call.generation)
        let previous = lastDigit
        let revision = actionRevision
        let identity = scope("owned")
        let task = Task { () -> Bool in
            _ = await previous?.value
            for digit in digits {
                guard actionRevision == revision, !Task.isCancelled, !queueActive, !changingQueue else { return false }
                guard await post("dtmf", cardID: cardID, identity: identity, body: ["key": String(digit)]) else { return false }
            }
            return true
        }
        lastDigit = task
        return task
    }

    @discardableResult public func dtmf(_ key: String) async -> Bool { await sendDigits(key).value }
}
