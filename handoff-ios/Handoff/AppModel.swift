import AudioToolbox
import HandoffKit
import Observation
import SwiftUI
import UIKit
import UserNotifications

struct MessageRoute: Hashable {
    let conversation: Conversation.ID
    var message: Int? = nil
}

/// What a row on home opens there, so that going back leads home again.
enum HomeRoute: Hashable { case thread(MessageRoute), call(Int) }

@MainActor @Observable final class AppModel {
    enum Tab: Hashable { case home, messages, calls, cards, settings }

    var tab: Tab = .home
    var homePath: [HomeRoute] = []
    var messageFilter = MessageFilter()
    var messagesPath: [MessageRoute] = []
    var callsPath: [Int] = []
    var settingsPath: [SettingsPage] = []
    var selectedCardID: String?
    private(set) var drafts: MessageDrafts?
    var showsComposer = false
    let session: Session
    let names = NameBook()
    let contacts: ContactsLoader
    private(set) var live: Live?
    private(set) var callCenter: CallCenter?
    private(set) var callRules: CallRulesStore?
    private(set) var voice: VoiceEngine?
    @ObservationIgnored private var callKit: CallKitBridge?
    let recording = RecordingPlayback()
    private let ringer = Ringer()
    @ObservationIgnored private var queueReminder: Task<Void, Never>?
    @ObservationIgnored private var remindedGeneration: String?
    enum CallPage: Equatable {
        case dial(number: String = "", cardID: String? = nil)
        case phone, assistant
    }
    var callPage: CallPage?
    private(set) var dialPadID = UUID()
    private(set) var endedAssistantID: Int?
    private(set) var endedWhileHidden = false
    private var takingOver = false
    var requestingCall: Bool {
        if case .connecting = callCenter?.phase { return true }
        return takingOver
    }
    @ObservationIgnored private var inBackground = false
    @ObservationIgnored private var handoverTime: BackgroundTime?
    @ObservationIgnored private weak var notifiedLibrary: Library?
    static let microphoneDenied = "没有麦克风权限，去 iPhone 设置里打开"
    /// Shows the way to the iPhone's settings, without which no call works.
    var asksForMicrophone = false
    /// Cards whose AI is known to take what is declined.
    private var assistantCards: Set<String> = []
    @ObservationIgnored private var lastWaiting: CallCenter.WaitingCall?
    private(set) var freshStatus = false
    @ObservationIgnored private var rulesLoaded = false
    private(set) var link: Live.Link = .connecting
    var isOffline: Bool {
        if case .offline = link { return true }
        return false
    }
    var waitingForFirstSync: Bool { !firstSyncFinished && !isOffline }
    var toast: String?
    var replacement: PairingLink?
    var showsPairing = false
    private(set) var isPairing = false
    var pairingError: String?
    private(set) var firstSyncFinished = false

    @ObservationIgnored private var liveLibrary: Library?
    @ObservationIgnored private var offlineDelay: Task<Void, Never>?
    @ObservationIgnored private var toastDelay: Task<Void, Never>?
    @ObservationIgnored private let avatars = NSCache<NSString, UIImage>()

    #if DEBUG
    private let allowLoopback = true
    #else
    private let allowLoopback = false
    #endif

    init() {
        contacts = ContactsLoader(names: names)
        session = Session(store: KeychainPairingStore(), urlSession: API.makeSession(),
                          folder: URL.applicationSupportDirectory.appending(path: "Copy"))
    }

    func updateLive(scenePhase: ScenePhase) {
        if scenePhase == .active { inBackground = false }
        if scenePhase == .background {
            inBackground = true
            callCenter?.cancelContinuedRedial()
        }
        if liveLibrary !== session.library {
            homePath = []
            messageFilter = MessageFilter()
            messagesPath = []
            callsPath = []
            settingsPath = []
            selectedCardID = nil
            showsComposer = false
            live?.stop()
            ringer.stop()
            clearQueueReminder()
            recording.close()
            callCenter?.cancelContinuedRedial()
            callKit?.invalidate()
            callKit = nil
            voice?.invalidate()
            voice = nil
            callCenter = nil
            callRules = nil
            callPage = nil
            endedAssistantID = nil
            freshStatus = false
            rulesLoaded = false
            offlineDelay?.cancel()
            avatars.removeAllObjects()
            drafts = session.library.map(MessageDrafts.init)
            liveLibrary = session.library
            firstSyncFinished = false
            link = .connecting
            if let library = session.library, let api = session.api {
                let rules = CallRulesStore(api: api)
                let audio = VoiceEngine(api: api)
                let center = CallCenter(api: api, audio: audio, recoveryLibrary: library, rules: { rules.rules })
                center.onDialConfirmed = { number in
                    UserDefaults.standard.set(number, forKey: "lastDialedNumber")
                }
                voice = audio
                callRules = rules
                callCenter = center
                callKit = CallKitBridge(center: center, voice: audio, names: names)
                observeCards(library, rules: rules)
                observeCall(center, previous: .idle)
                let next = Live(api: api) { [weak self] topic in
                    try await library.sync(topic)
                    try Task.checkCancellation()
                    guard let self, self.liveLibrary === library else { return }
                    if topic == nil { self.firstSyncFinished = true }
                    if topic == nil || topic == .status, !self.freshStatus || self.notifiedLibrary === library {
                        self.receiveStatus(library)
                    }
                    if topic == nil {
                        await rules.load()
                        try Task.checkCancellation()
                        guard self.callRules === rules else { return }
                        self.rulesLoaded = rules.rules != nil && rules.notice == nil
                        if self.freshStatus { center.update(library.cards) }
                        self.updateRinger()
                        if !self.rulesLoaded { throw APIError.unreachable } // Live retries the full refresh.
                    }
                }
                live = next
                observeLink(next)
            } else {
                live = nil
                tab = .home
                replacement = nil
                showsPairing = false
            }
        }
        if scenePhase == .active { live?.start() }
        updateBackground()
        updateRinger()
    }

    private func updateBackground() {
        let handover = inBackground && callCenter?.awaitsHandover == true
        if !handover {
            handoverTime?.end()
            handoverTime = nil
        } else if handoverTime == nil {
            handoverTime = BackgroundTime(name: "handover")
        }
        guard inBackground, !handover else { return }
        switch callCenter?.phase {
        case .connecting, .active: return
        case .assistant where callCenter?.listening == true: return
        default:
            live?.stop()
            freshStatus = false
            rulesLoaded = false
        }
    }

    // Observe independently of SwiftUI. A locked screen still needs to
    // process hangups. Never ring for the copy loaded from disk at launch.
    private func observeCards(_ library: Library, rules: CallRulesStore) {
        withObservationTracking {
            _ = library.cards
            _ = rules.rules
        } onChange: { [weak self, weak library, weak rules] in
            Task { @MainActor in
                guard let self, let library, let rules, self.liveLibrary === library else { return }
                self.observeCards(library, rules: rules)
                if self.freshStatus { self.callCenter?.update(library.cards) }
            }
        }
    }

    private func receiveStatus(_ library: Library) {
        freshStatus = true
        callCenter?.update(library.cards)
        if notifiedLibrary === library {
            notifiedLibrary = nil
            if case .assistant = callCenter?.phase { callPage = .assistant }
        }
        updateRinger()
    }

    private func updateRinger() {
        guard let center = callCenter, case let .ringing(_, call, _, false) = center.phase,
              !center.ringerSilenced, !inBackground, freshStatus,
              call.silent != nil || rulesLoaded else {
            ringer.stop()
            return
        }
        recording.pause()
        ringer.start(vibrateOnly: false)
    }

    private func feedSystemCalls(_ center: CallCenter) {
        guard freshStatus, center === callCenter else { return }
        callKit?.apply(center.systemCalls.sync(phase: center.phase, held: center.heldCall, waiting: center.waitingCall,
                                               switching: center.switching || center.holdSettling))
    }

    private static let queueAlertID = "call-queue"

    private static func postQueueAlert(_ title: String?) {
        let center = UNUserNotificationCenter.current()
        center.removePendingNotificationRequests(withIdentifiers: [queueAlertID])
        center.removeDeliveredNotifications(withIdentifiers: [queueAlertID])
        guard let title else { return }
        let content = UNMutableNotificationContent()
        content.title = title
        content.body = "对方现在听不到你，点开后按「接手」"
        content.sound = .default
        center.add(UNNotificationRequest(identifier: queueAlertID, content: content, trigger: nil)) { @Sendable _ in }
    }

    private func clearQueueReminder() {
        guard remindedGeneration != nil else { return }
        remindedGeneration = nil
        queueReminder?.cancel()
        queueReminder = nil
        voice?.stopQueueReplay()
        Self.postQueueAlert(nil)
    }

    // This observer also runs with the sheet tucked away or the phone locked.
    // A repeated status must not retrigger the alert.
    private func updateQueueReminder(_ center: CallCenter) {
        guard case let .active(_, call) = center.phase, call.state == "active",
              let queue = call.queue, queue.needsOwner else {
            clearQueueReminder()
            return
        }
        guard remindedGeneration != call.generation else { return }
        clearQueueReminder()
        remindedGeneration = call.generation
        callPage = .phone
        guard !VoiceEngine.simulatedIO else { return }
        queueReminder = Task { [weak self, weak center, weak voice] in
            var lastNote: ContinuousClock.Instant?
            while !Task.isCancelled {
                guard case let .active(_, live) = center?.phase, live.generation == call.generation,
                      live.state == "active", let alert = live.queue, alert.needsOwner else { return }
                if self?.isOffline != false {
                    // Nothing can be done about it now, and the call may be
                    // over. Remind again as soon as the gateway says it is not.
                    if lastNote != nil { Self.postQueueAlert(nil) }
                    lastNote = nil
                } else if center?.changingQueue == false && voice?.replayPlaying != true {
                    voice?.playQueueAlert()
                    AudioServicesPlaySystemSound(kSystemSoundID_Vibrate)
                    if UIApplication.shared.applicationState != .active,
                       lastNote.map({ $0.duration(to: .now) >= .seconds(15) }) ?? true {
                        // Only the fixed status label may leave the call view.
                        Self.postQueueAlert(alert.title)
                        lastNote = .now
                    }
                }
                do { try await Task.sleep(for: .seconds(3)) } catch { return }
            }
        }
    }

    private func observeCall(_ center: CallCenter, previous: CallCenter.Phase) {
        let phase = center.phase
        withObservationTracking {
            _ = center.listening
            _ = center.ringerSilenced
            _ = center.muted
            _ = center.requestedMute
            _ = center.phase
            _ = center.heldCall
            _ = center.waitingCall
            _ = center.continuingRedial
            _ = center.switching
            _ = center.holdSettling
            _ = center.awaitsHandover
        } onChange: { [weak self, weak center] in
            Task { @MainActor in
                guard let self, let center, self.callCenter === center else { return }
                self.observeCall(center, previous: phase)
            }
        }
        updateBackground()
        updateRinger()
        updateQueueReminder(center)
        checkWaiting(center.waitingCall)
        switch phase {
        case .active, .assistant: voice?.expectsMedia = true
        default: voice?.expectsMedia = false
        }
        feedSystemCalls(center)
        endedAssistantID = nil
        endedWhileHidden = false
        switch phase {
        case .ringing, .connecting:
            // Keep the current presentation across status updates for the same caller.
            if case let .ringing(id, call, _, _) = previous, center.isRinging(id, call) {
                // A countdown proves it, also after the owner has stopped it.
                if case let .ringing(cardID, _, .some, _) = phase { checkAssistant(cardID, scheduled: true) }
                return
            }
            if case .connecting = previous, case .connecting = phase { return }
            if case let .ringing(cardID, _, aiAt, _) = phase { checkAssistant(cardID, scheduled: aiAt != nil) }
            showsComposer = false
            showsPairing = false
            callPage = .phone
        case .active:
            if case .active = previous { return }
            if case .connecting = previous { return }
            callPage = .phone
        case .assistant:
            if case .connecting = previous, center.notice != nil { callPage = .assistant }
            else if callPage != .assistant { callPage = nil }
        case .ended:
            if center.continuingRedial { return }
            if case .ringing = previous { endedWhileHidden = callPage == nil }
            if case let .assistant(_, call, _) = previous { endedAssistantID = call.recordId }
            if callPage == .phone { callPage = nil }
        case .idle:
            if center.continuingRedial { return }
            if case .dial = callPage { return }
            if case let .connecting(cardID, number) = previous, callPage == .phone, center.notice != nil {
                // A rejected dial has no live record. Retain the original
                // destination only for the lifetime of this dial pad.
                callPage = .dial(number: number, cardID: cardID)
            } else {
                callPage = nil
            }
        case .elsewhere:
            callPage = nil
        }
    }

    /// Whether declining the ringing call hands it to the AI. Without a word
    /// about it, the owner takes it that the call just ends.
    var declineGoesToAssistant: Bool {
        guard callRules?.rules?.decline == "assistant",
              case let .ringing(cardID, _, aiAt, _) = callCenter?.phase else { return false }
        return aiAt != nil || assistantCards.contains(cardID)
    }

    /// The same for a second call. One on a card that is already in a call just ends.
    func declineGoesToAssistant(_ waiting: CallCenter.WaitingCall) -> Bool {
        callRules?.rules?.decline == "assistant" && !waiting.sharesCard
            && (waiting.aiAt != nil || assistantCards.contains(waiting.cardID))
    }

    private func checkWaiting(_ waiting: CallCenter.WaitingCall?) {
        let isNew = waiting?.cardID != lastWaiting?.cardID || waiting?.call.generation != lastWaiting?.call.generation
        lastWaiting = waiting
        guard let waiting, isNew || waiting.aiAt != nil else { return }
        checkAssistant(waiting.cardID, scheduled: waiting.aiAt != nil)
    }

    /// The gateway decides by the same: the AI is on, set up, and on for this card.
    /// Until it answers, what was last known of the card holds.
    private func checkAssistant(_ cardID: String, scheduled: Bool) {
        if scheduled {
            if !assistantCards.contains(cardID) { assistantCards.insert(cardID) }
            return
        }
        guard let api = session.api else { return }
        let store = CardStore(api: api, cardID: cardID)
        Task {
            await store.load()
            guard let on = store.assistantOn, let settings = store.assistant else { return }
            if on && settings.enabled && settings.problem.isEmpty { assistantCards.insert(cardID) }
            else { assistantCards.remove(cardID) }
        }
    }

    var canDial: Bool {
        guard !isOffline, !requestingCall else { return false }
        if VoiceEngine.simulatedIO && session.serverAddress != "127.0.0.1:9191" { return false }
        switch callCenter?.phase {
        case .idle, .ended: return true
        default: return false
        }
    }

    func prefillDialPad(_ number: String) {
        switch callCenter?.phase {
        case .idle, .ended:
            openCalls()
            showsPairing = false
            // A dial pad already on screen has its own editable @State.
            dialPadID = UUID()
            callPage = .dial(number: number)
        default: break
        }
    }

    private func canResume(_ center: CallCenter, cardID: String) -> Bool {
        guard center === callCenter, freshStatus, live?.link == .online,
              !inBackground, callPage == .phone, !isPairing, !takingOver,
              let card = session.library?.cards.first(where: { $0.id == cardID }),
              card.callIssue(named: false) == nil else { return false }
        return !VoiceEngine.simulatedIO || session.serverAddress == "127.0.0.1:9191"
    }

    /// The running gateway already exposes both operations. Do not place a
    /// new call until the original one has ended and CallKit has retired it.
    func continueRedial(_ center: CallCenter, cardID: String, generation: String, automatic: Bool) {
        guard canResume(center, cardID: cardID),
              center.canContinueRedial(cardID: cardID, generation: generation),
              !automatic || center.allowsVoicemailDetection(cardID: cardID, generation: generation) else { return }
        Task { [weak self, weak center] in
            guard let self, let center, canResume(center, cardID: cardID),
                  case let .active(card, call) = center.phase, card == cardID, call.generation == generation,
                  voice?.link?.state == .open, voice?.connectedScope?.ownsQueueAudio(for: call) == true else { return }
            if automatic {
                guard center.allowsVoicemailDetection(cardID: cardID, generation: generation),
                      center.voicemailDeadline(generation: generation) != nil else { return }
            }
            voice?.queueSuggestion.stop()
            let started = await center.continueRedial(cardID: cardID, generation: generation, ready: {
                self.canResume(center, cardID: cardID)
            }, restart: { number, card in
                self.feedSystemCalls(center)
                self.dial(number, cardID: card, redial: true, continuation: true)
            })
            if !started, center === callCenter, let message = center.notice { showToast(message) }
        }
    }

    func dial(_ number: String, cardID: String, redial: Bool = false, continuation: Bool = false) {
        guard canDial, !inBackground, let center = callCenter else { return }
        let request = center.beginDial(number, cardID: cardID, redial: redial) {
            try await self.prepareCall(center)
            if continuation {
                guard self.canResume(center, cardID: cardID),
                      self.session.library?.cards.allSatisfy({ $0.calls.isEmpty }) == true
                else { throw CancellationError() }
            }
            guard let library = self.session.library else { throw CancellationError() }
            if let issue = library.callIssue(cardID: cardID) { throw APIError.rejected(issue) }
            UserDefaults.standard.set(cardID, forKey: "lastCallCardID")
        }
        if request != nil { callPage = .phone }
    }

    func answer(_ center: CallCenter) {
        guard freshStatus, center === callCenter, !requestingCall, !isOffline, !inBackground else { return }
        let request = center.beginAnswer { try await self.prepareCall(center) }
        if request != nil { ringer.stop() }
    }

    func answerWaiting(_ center: CallCenter, holdCurrent: Bool) {
        guard freshStatus, center === callCenter, !isOffline, !inBackground,
              center.waitingCall != nil, !holdCurrent || center.canHoldCurrent else { return }
        _ = center.beginAnswerWaiting(holdCurrent: holdCurrent) { try await self.prepareCall(center) }
    }

    func declineWaiting(_ center: CallCenter) async {
        guard freshStatus, center === callCenter, !isOffline, center.waitingCall != nil else { return }
        await center.declineWaiting()
    }

    func toggleHold(_ center: CallCenter, cardID: String? = nil, generation: String? = nil) {
        guard freshStatus, center === callCenter, !isOffline, !center.switching else { return }
        let resolved: (cardID: String, call: LiveCall)? = {
            if let cardID, let generation,
               let live = session.library?.cards.first(where: { $0.id == cardID })?.calls.first(where: { $0.generation == generation }) {
                return (cardID, live)
            }
            if case let .active(cid, c) = center.phase { return (cid, c) }
            return nil
        }()
        guard let (cid, live) = resolved else { return }
        let targetHeld = live.state != "held"
        Task {
            _ = await center.setHeld(targetHeld, cardID: cid, generation: live.generation).value
        }
    }

    func swapCalls(_ center: CallCenter) {
        guard freshStatus, center === callCenter, !isOffline, !center.switching, center.heldCall != nil else { return }
        Task {
            _ = await center.swapCalls().value
        }
    }

    func endHeld(_ center: CallCenter) {
        guard freshStatus, center === callCenter, !isOffline, let held = center.heldCall else { return }
        Task {
            if let id = center.systemCalls.systemID(cardID: held.cardID, recordID: held.call.recordId),
               await callKit?.requestEnd(id: id) == true { return }
            _ = await center.endCall(cardID: held.cardID, generation: held.call.generation).value
        }
    }

    func takeOver(_ center: CallCenter) {
        guard !requestingCall, case let .assistant(card, call, _) = center.phase else { return }
        takingOver = true
        Task {
            defer { takingOver = false }
            await run {
                try await prepareMicrophone(center)
                guard case let .assistant(id, current, _) = center.phase, id == card, current.generation == call.generation,
                      current.recordId == call.recordId, current.startedAt == call.startedAt else { return }
                await center.takeOver { try await self.prepareSystemStart(center) }
            }
        }
    }

    func endMessage(_ fallback: String) -> String {
        guard let id = endedAssistantID else { return fallback }
        let summary = session.library?.calls.first { $0.id == id }?.summary
        return summary != nil ? "AI 接完了，小结在通话记录里" : "AI 接完了"
    }

    private func prepareMicrophone(_ center: CallCenter) async throws {
        guard callCenter === center, !inBackground else { throw CancellationError() }
        let allowed = await VoiceEngine.requestMicrophone()
        guard callCenter === center, !inBackground else { throw CancellationError() }
        guard !isOffline else { throw APIError.unreachable }
        guard allowed else { throw APIError.rejected(Self.microphoneDenied) }
        recording.pause()
    }

    private func prepareCall(_ center: CallCenter) async throws {
        try await prepareMicrophone(center)
        try await prepareSystemStart(center)
    }

    private func prepareSystemStart(_ center: CallCenter) async throws {
        guard callCenter === center, case .connecting = center.phase else { throw CancellationError() }
        if let callKit {
            // Permission can return before the observation task runs.
            callKit.apply(center.systemCalls.sync(phase: center.phase, held: center.heldCall, waiting: center.waitingCall,
                                                  switching: center.switching || center.holdSettling))
            try await callKit.waitForStart()
        } else {
            try await center.prepareAudio(using: nil)
        }
        guard callCenter === center, !inBackground else { throw CancellationError() }
        guard !isOffline else { throw APIError.unreachable }
    }

    private func observeLink(_ source: Live) {
        let current = withObservationTracking { source.link } onChange: { [weak self, weak source] in
            Task { @MainActor in
                guard let self, let source, self.live === source else { return }
                self.observeLink(source)
            }
        }
        if current != .online { callCenter?.cancelContinuedRedial() }
        offlineDelay?.cancel()
        guard case .offline(let since) = current else {
            link = current
            return
        }
        let remaining = 3 + since.timeIntervalSinceNow
        if remaining <= 0 {
            link = current
            return
        }
        offlineDelay = Task {
            do { try await Task.sleep(for: .seconds(remaining)) } catch { return }
            guard live?.link == current else { return }
            link = current
        }
    }

    func open(_ url: URL) {
        guard url.scheme?.lowercased() == "phonehandoff" else { return }
        switch url.host()?.lowercased() {
        case "pair": pair(url, confirmReplacement: true)
        case "home" where session.api != nil:
            homePath = []
            tab = .home
        case "messages" where session.api != nil:
            let query = URLComponents(url: url, resolvingAgainstBaseURL: false)?.queryItems ?? []
            func value(_ name: String) -> String? { query.first { $0.name == name }?.value }
            if let card = value("card"), let peer = value("peer") {
                openMessages(Conversation.ID(cardID: card, peer: peer))
            } else {
                openMessages()
            }
        case "calls" where session.api != nil:
            openCalls()
            // All call notifications use the same URL. Resolve it against
            // fresh status, including a cold launch before updateLive runs.
            guard let library = session.library else { return }
            notifiedLibrary = library
            guard liveLibrary === library else { return }
            Task {
                do { try await library.sync(.status) } catch { return }
                guard session.library === library, notifiedLibrary === library else { return }
                receiveStatus(library)
            }
        default: break
        }
    }

    /// The conversation on screen, in whichever tab it was opened.
    var openConversation: Conversation.ID? {
        switch tab {
        case .messages: return messagesPath.last?.conversation
        case .home:
            if case .thread(let route) = homePath.last { return route.conversation }
            return nil
        default: return nil
        }
    }

    func openMessages(_ conversation: Conversation.ID? = nil) {
        showsComposer = false
        messageFilter = MessageFilter()
        messagesPath = conversation.map { [MessageRoute(conversation: $0)] } ?? []
        tab = .messages
    }

    func send(to id: Conversation.ID, newMessage: Bool, library: Library) async {
        guard session.library === library, let drafts else { return }
        await drafts.send(to: id, newMessage: newMessage) { composer in
            guard session.library === library else { return }
            if newMessage, let message = composer.sentMessage {
                UserDefaults.standard.set(message.deviceId, forKey: "lastMessageCardID")
            }
            let serverName = library.messages.first { $0.conversationID == id }?.name
            let name = names.name(id.peer, server: serverName)
            let onPage = newMessage ? tab == .messages && showsComposer : !showsComposer && openConversation == id
            let visible = !showsPairing && onPage
            switch composer.feedback(name: name, visible: visible, newMessage: newMessage) {
            case .open(let destination): openMessages(destination)
            case .toast(let text): showToast(text)
            case .none: break
            }
        }
    }

    func openCalls(_ id: Int? = nil) {
        showsComposer = false
        callsPath = id.map { [$0] } ?? []
        tab = .calls
    }

    func openCards(_ id: String? = nil) {
        showsComposer = false
        if let id { selectedCardID = id }
        tab = .cards
    }

    func pair(_ url: URL?, confirmReplacement: Bool = false) {
        guard !isPairing else { return }
        replacement = nil
        do {
            guard let url else { throw PairingLinkError.notOurs }
            let link = try PairingLink(url, allowLoopback: allowLoopback)
            if confirmReplacement && session.api != nil {
                replacement = link
            } else {
                pair(link)
            }
        } catch {
            showsPairing = session.api != nil
            pairingError = pairingMessage(error, host: nil)
        }
    }

    func pair(_ link: PairingLink) {
        guard !isPairing else { return }
        showsPairing = session.api != nil
        pairingError = nil
        isPairing = true
        Task {
            defer { isPairing = false }
            do {
                try await session.pair(link, name: UIDevice.current.name)
                tab = .home
                showsPairing = false
            } catch {
                pairingError = pairingMessage(error, host: link.server.host())
            }
        }
    }

    private func pairingMessage(_ error: any Error, host: String?) -> String? {
        switch error {
        case PairingLinkError.needsDomain: return "这个二维码里是家里的内部地址，手机在外面连不上。请在电脑上用域名打开网页，再扫一次"
        case PairingLinkError.needsHTTPS: return "这个二维码不安全：网址不是 https 开头。请在电脑上用 https 的网址打开网页，再扫一次"
        case PairingLinkError.notOurs: return "这不是号码托管网页上的二维码"
        case APIError.untrusted: return "\(host ?? "家里") 的证书过期或不受信任，没有连"
        case APIError.unreachable, APIError.lost: return "连不上 \(host ?? "家里")，看看手机有没有网"
        case is ExpiredPairingCode:
            return "二维码过期了，在网页上点「再来一个」"
        case APIError.badData: return operationErrorText(error)
        case is CancellationError: return nil
        default: return "配对没成功，请再试一次"
        }
    }

    func run(_ work: () async throws -> Void) async {
        do {
            try await work()
        } catch {
            if let text = operationErrorText(error) { report(text) }
        }
    }

    /// For a pull on a list. The page already says when home can't be reached,
    /// but only this can tell that its certificate is why.
    func refresh(_ work: () async throws -> Void) async {
        do {
            try await work()
        } catch {
            switch error {
            case APIError.untrusted: break
            case _ where isOffline: return
            case APIError.unreachable: return showToast("没刷新成功，再拉一次试试")
            default: break
            }
            if let text = operationErrorText(error) { showToast(text) }
        }
    }

    /// What went wrong with a call or an action: in a toast, unless there is a way out to offer.
    func report(_ text: String) {
        if text == Self.microphoneDenied { asksForMicrophone = true }
        // Written on the call's page, with a button; a toast would only cover the controls.
        else if text == voice?.audioNotice, callPage == .phone || callPage == .assistant {
            UIAccessibility.post(notification: .announcement, argument: text)
        } else { showToast(text) }
    }

    func copy(_ text: String) {
        UIPasteboard.general.string = text
        showToast("已拷贝")
    }

    func copy(_ m: Message) async {
        guard let code = m.code, !code.isEmpty else { return }
        copy(code.filter { !$0.isWhitespace })
        UINotificationFeedbackGenerator().notificationOccurred(.success)
        try? await session.library?.markRead(cardID: m.deviceId, peer: m.peer)
    }

    func showToast(_ text: String) {
        toastDelay?.cancel()
        toast = text
        UIAccessibility.post(notification: .announcement, argument: text)
        toastDelay = Task {
            do { try await Task.sleep(for: .seconds(max(2, 0.2 * Double(text.count)))) } catch { return }
            toast = nil
        }
    }

    func avatar(path: String) async -> UIImage? {
        guard let api = session.api, let library = session.library else { return nil }
        if library === liveLibrary, let image = avatars.object(forKey: path as NSString) { return image }
        guard let data = try? await api.data(path), !Task.isCancelled, session.library === library,
              let image = UIImage(data: data) else { return nil }
        avatars.setObject(image, forKey: path as NSString)
        return image
    }
}
