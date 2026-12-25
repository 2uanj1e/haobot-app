import Foundation
import Observation

extension CallScope {
    /// The first audio connection can be bound by operation before the
    /// gateway assigns its generation. Never match by number or CLCC slot.
    public func ownsQueueAudio(for call: LiveCall) -> Bool {
        guard state == "owned", !call.incoming, call.state == "active",
              call.queue == nil, !call.generation.isEmpty else { return false }
        if let generation, !generation.isEmpty { return generation == call.generation }
        return operation?.isEmpty == false && operation == call.operation
    }
}

/// A short check of a confirmed redial only. The owner of the call
/// must independently validate the live leg before performing an action.
public struct VoicemailCheck: Sendable {
    public static let window: TimeInterval = 20
    let answered: Date
    let locale: Locale
    let report: @MainActor @Sendable (VoicemailIntent.Decision) -> Void

    public init(answered: Date, locale: Locale, report: @escaping @MainActor @Sendable (VoicemailIntent.Decision) -> Void) {
        self.answered = answered
        self.locale = locale
        self.report = report
    }

    public static func withinWindow(_ answered: Date?, now: Date = .now) -> Bool {
        guard let answered else { return false }
        // Gateway start times are truncated to seconds. Do not act on a
        // missing, future or expired clock reading.
        return (0..<window).contains(now.timeIntervalSince(answered))
    }
}

/// A suggestion is advisory only. This type has no API or call-control handle.
/// Only a live downlink may feed it; closing or changing calls discards both
/// the buffered audio and any in-flight classifier result.
@MainActor @Observable public final class QueueSuggestion {
    public typealias Transcribe = @Sendable (AsyncStream<Data>, @escaping @Sendable (String) async -> Void) async throws -> Void
    public typealias Classify = @Sendable (String) async -> Bool

    public private(set) var shownFor: String?
    public private(set) var keyOffer: QueueKeyOffer?
    public private(set) var musicSuggested = false
    public private(set) var speechUnavailable = false
    @ObservationIgnored private var generation: String?
    @ObservationIgnored private var keyPrompt = QueueKeyPrompt()
    @ObservationIgnored private var keyExpiry: Task<Void, Never>?
    @ObservationIgnored private var musicPackets: AsyncStream<Data>.Continuation?
    @ObservationIgnored private var musicTask: Task<Void, Never>?
    @ObservationIgnored private var keepListeningForKey = false
    public enum Detection: Sendable, Equatable { case starting, listening, matchingAudio }
    public private(set) var detection: Detection?
    @ObservationIgnored private var checking: String?
    @ObservationIgnored private var signalPackets: AsyncStream<Data>.Continuation?
    @ObservationIgnored private var signalTask: Task<Void, Never>?
    @ObservationIgnored private var windowEnd: Task<Void, Never>?
    @ObservationIgnored private var utterances = MailboxUtterances()
    @ObservationIgnored private var packets: AsyncStream<Data>.Continuation?
    @ObservationIgnored private var listener: Task<Void, Never>?
    @ObservationIgnored private var expiry: Task<Void, Never>?
    @ObservationIgnored private var token = UUID()
    @ObservationIgnored private var dismissed: String?
    @ObservationIgnored private var mailbox: VoicemailCheck?

    public init() {}

    public func receive(_ packet: Data) {
        packets?.yield(packet)
        signalPackets?.yield(packet)
        musicPackets?.yield(packet)
    }

    @discardableResult public func start(generation: String, lifetime: Duration = .seconds(25),
                      voicemail: VoicemailCheck? = nil, detectMusic: Bool = false, offerKey: Bool = false,
                      transcribe: @escaping Transcribe, classify: @escaping Classify) -> UUID? {
        stop()
        guard !generation.isEmpty, generation != dismissed else { return nil }
        mailbox = voicemail
        let session = token
        self.generation = generation
        keepListeningForKey = offerKey
        if detectMusic {
            let frames = AsyncStream<Data>.makeStream(bufferingPolicy: .bufferingNewest(50))
            musicPackets = frames.continuation
            musicTask = Task.detached(priority: .utility) { [weak self] in
                await QueueMusic.analyze(frames.stream) { [weak self] in
                    Task { @MainActor in self?.suggest(generation, session: session, lifetime: lifetime, music: true) }
                }
            }
        }
        if let voicemail, VoicemailCheck.withinWindow(voicemail.answered) {
            startSignalCheck(voicemail, generation: generation, session: session)
        }
        // Keep up to three seconds during cold speech-model startup. Nothing
        // from before this call's explicit eligibility is retained.
        let stream = AsyncStream<Data>.makeStream(bufferingPolicy: .bufferingNewest(150))
        packets = stream.continuation
        listener = Task { [weak self] in
            defer { stream.continuation.finish() }
            do {
                try await transcribe(stream.stream) { [weak self] text in
                    guard !Task.isCancelled, let self,
                          await self.checkMailbox(text, session: session),
                          !Task.isCancelled, await classify(text), !Task.isCancelled else { return }
                    await self.suggest(generation, session: session, lifetime: lifetime)
                }
            } catch {
                if !Task.isCancelled, self?.token == session { self?.speechUnavailable = true }
                // The independent local announcement matcher is still active.
                // Never send samples to a cloud fallback.
            }
            if self?.token == session {
                self?.packets = nil
                self?.listener = nil
                if self?.signalTask != nil { self?.detection = .matchingAudio }
            }
        }
        return session
    }

    public func speechAvailable(_ available: Bool, for generation: String) {
        guard self.generation == generation else { return }
        speechUnavailable = !available
        guard checking == generation, mailbox != nil else { return }
        detection = available ? .listening : .matchingAudio
    }

    /// A key can only come from a final utterance and the live generation.
    /// Invalidate it on the next speech, even before finalization.
    public func offerFinal(_ text: String, for generation: String) {
        guard generation == self.generation, keepListeningForKey, listener != nil else { return }
        clearOffer()
        guard let key = keyPrompt.consume(text) else { return }
        let offer = QueueKeyOffer(generation: generation, key: key, deadline: .now + .seconds(5))
        keyOffer = offer
        keyExpiry = Task { [weak self] in
            do { try await Task.sleep(until: offer.deadline, clock: .continuous) } catch { return }
            if self?.keyOffer == offer { self?.clearOffer() }
        }
        suggest(generation, session: token, lifetime: .seconds(25))
    }

    public func clearOffer() {
        keyExpiry?.cancel()
        keyExpiry = nil
        keyOffer = nil
    }

    public func consume(_ offer: QueueKeyOffer, for generation: String) -> Bool {
        guard keyOffer == offer, generation == shownFor, offer.isCurrent(for: generation) else { return false }
        clearOffer()
        return true
    }

    private func startSignalCheck(_ check: VoicemailCheck, generation: String, session: UUID) {
        checking = generation
        detection = .starting
        let remaining = max(0, VoicemailCheck.window + check.answered.timeIntervalSinceNow)
        windowEnd = Task { [weak self] in
            do { try await Task.sleep(for: .seconds(remaining)) } catch { return }
            if self?.token == session { self?.finishMailbox() }
        }
        // Separate feed: startup, a missing language pack or a recognizer
        // that never finalizes a sentence cannot stall this path.
        let feed = AsyncStream<Data>.makeStream(bufferingPolicy: .bufferingNewest(50))
        signalPackets = feed.continuation
        signalTask = Task.detached(priority: .userInitiated) { [weak self] in
            var detector = MailboxAnnouncement()
            for await frame in feed.stream {
                guard !Task.isCancelled else { return }
                if detector.consume(frame) {
                    guard !Task.isCancelled else { return }
                    await self?.resolve(.retry, session: session)
                    return
                }
            }
        }
    }

    private func finishMailbox() {
        mailbox = nil
        checking = nil
        detection = nil
        utterances = MailboxUtterances()
        windowEnd?.cancel()
        windowEnd = nil
        signalPackets?.finish()
        signalPackets = nil
        signalTask?.cancel()
        signalTask = nil
    }

    private func resolve(_ decision: VoicemailIntent.Decision, session: UUID) {
        guard session == token, let check = mailbox else { return }
        finishMailbox()
        guard VoicemailCheck.withinWindow(check.answered) else { return }
        if decision == .retry {
            packets?.finish()
            packets = nil
            listener?.cancel()
            listener = nil
        }
        check.report(decision)
    }

    // Both routes must claim the same still-active check. An earlier
    // protection decision (human, IVR, queue) vetoes later audio matches.
    private func checkMailbox(_ text: String, session: UUID) async -> Bool {
        guard token == session else { return false }
        guard let check = mailbox else { return true }
        guard VoicemailCheck.withinWindow(check.answered) else {
            finishMailbox()
            return true
        }
        var state = utterances
        let decision = await state.append(text, locale: check.locale)
        guard !Task.isCancelled, token == session, mailbox != nil else { return false }
        if decision == .undecided {
            utterances = state
            return true
        }
        resolve(decision, session: session)
        return decision != .retry
    }

    /// A connecting view may disappear after its replacement has started
    /// processing the connected call. It must not tear down the new session.
    public func stop(ifCurrent session: UUID?) {
        if session == token { stop() }
    }

    private func suggest(_ generation: String, session: UUID, lifetime: Duration, music: Bool = false) {
        guard session == token, shownFor == nil, (music ? musicTask != nil : listener != nil) else { return }
        // Music in an opening redial must not cancel the mailbox safeguard.
        if music && mailbox != nil { return }
        stopMusic()
        if keepListeningForKey { finishMailbox() } else { finishAudio() }
        musicSuggested = music
        shownFor = generation
        expiry = Task { [weak self] in
            do { try await Task.sleep(for: lifetime) } catch { return }
            if self?.shownFor == generation { self?.dismiss(generation) }
        }
    }

    public func dismiss(_ generation: String) {
        dismissed = generation
        stop()
    }

    private func stopMusic() {
        musicPackets?.finish()
        musicPackets = nil
        musicTask?.cancel()
        musicTask = nil
    }

    private func finishAudio() {
        stopMusic()
        finishMailbox()
        packets?.finish()
        packets = nil
        listener?.cancel()
        listener = nil
    }

    public func stop() {
        token = UUID()
        generation = nil
        clearOffer()
        keyPrompt = QueueKeyPrompt()
        keepListeningForKey = false
        speechUnavailable = false
        musicSuggested = false
        finishAudio()
        expiry?.cancel()
        expiry = nil
        shownFor = nil
    }
}
