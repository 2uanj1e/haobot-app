import HandoffKit
import SwiftUI

struct InCallView: View {
    @Environment(AppModel.self) private var model
    @Environment(\.dynamicTypeSize) private var typeSize
    @Environment(\.scenePhase) private var scenePhase
    @AppStorage(QueuePreferences.enabled) private var hintsEnabled = true
    @AppStorage(QueuePreferences.voicemail) private var checkVoicemail = true
    @AppStorage(QueuePreferences.speakOnHuman) private var speakOnHuman = false
    @AppStorage(QueuePreferences.language) private var language = QueuePreferences.defaultLanguage
    @State private var keyboard = false
    @State private var keypadWidth: CGFloat?
    /// The keys pressed since the keyboard was opened. Never stored or logged.
    @State private var typed = ""
    @State private var suggestionSession: UUID?
    @State private var replay: QueueReplay?
    @State private var replayFailed = false
    @State private var replayRetry = 0
    @State private var takingBack = false
    /// The redialled call that a mailbox may still have answered.
    @State private var mailboxWindow: String?
    let center: CallCenter
    let voice: VoiceEngine
    let cardID: String
    let number: String
    let call: LiveCall?

    private var isCurrent: Bool {
        switch center.phase {
        case let .active(id, current): id == cardID && current.generation == call?.generation
        case let .connecting(id, _): id == cardID && call == nil
        default: false
        }
    }

    private struct HintTarget: Equatable {
        let generation: String
        let audio: ObjectIdentifier
        let language: String
        let voicemail: Bool
        let offerKey: Bool
    }

    private var canOfferQueue: Bool {
        guard isCurrent, let call, !call.incoming, call.state == "active", call.queue == nil, !center.queuePending,
              center.waitingCall == nil, center.heldCall?.cardID != cardID, !center.switching,
              !center.changingQueue, !center.continuingRedial, !model.isOffline, model.freshStatus,
              voice.link?.state == .open, voice.connectedScope?.ownsQueueAudio(for: call) == true else { return false }
        return true
    }

    private var hintTarget: HintTarget? {
        guard #available(iOS 26, *), hintsEnabled, scenePhase == .active, !keyboard,
              canOfferQueue, let call, let link = voice.link else { return nil }
        return HintTarget(generation: call.generation, audio: ObjectIdentifier(link), language: language,
                          voicemail: checkVoicemail && call.redial != nil, offerKey: call.queueFeatures == true)
    }

    private var canRetry: Bool {
        guard let call, canOfferQueue, model.live?.link == .online else { return false }
        return center.canContinueRedial(cardID: cardID, generation: call.generation)
    }

    /// Hanging up and dialling on is only this close at hand while a mailbox may
    /// have answered. After that it is in the menu, away from a call that got through.
    private var retryOnPage: Bool { canRetry && !suggested && mailboxWindow == call?.generation }

    private func mailboxCheck(for target: HintTarget, locale: Locale) -> VoicemailCheck? {
        guard target.voicemail, let deadline = center.voicemailDeadline(generation: target.generation),
              center.allowsVoicemailDetection(cardID: cardID, generation: target.generation) else { return nil }
        let card = cardID
        return VoicemailCheck(deadline: deadline, locale: locale) { [weak center, weak model, weak voice] decision in
            guard let center, let model, let voice, let link = voice.link, link.state == .open,
                  ObjectIdentifier(link) == target.audio else { return }
            if decision == .retry {
                model.continueRedial(center, cardID: card, generation: target.generation, automatic: true)
            } else if decision == .protect {
                center.protectFromVoicemail(generation: target.generation)
            }
        }
    }

    private var suggested: Bool {
        guard let target = hintTarget else { return false }
        return voice.queueSuggestion.shownFor == target.generation
    }

    private func updateHints(_ target: HintTarget?) {
        guard #available(iOS 26, *), let target else {
            voice.queueSuggestion.stop(ifCurrent: suggestionSession)
            suggestionSession = nil
            return
        }
        let locale = Locale(identifier: target.language)
        let mailbox = mailboxCheck(for: target, locale: locale)
        #if DEBUG && targetEnvironment(simulator)
        let scripted = VoiceEngine.simulatedIO
        let simulateKey = ProcessInfo.processInfo.environment["HANDOFF_WALK_QUEUE_KEY"] == "1"
        let simulateWait = ProcessInfo.processInfo.environment["HANDOFF_WALK_QUEUE_CUE"] == "1"
        let simulateMailbox = ProcessInfo.processInfo.environment["HANDOFF_WALK_VOICEMAIL"] == "1"
        let replayAudio = ProcessInfo.processInfo.environment["HANDOFF_WALK_AUDIO_MAILBOX"] == "1"
            || ProcessInfo.processInfo.environment["HANDOFF_WALK_LIVE_MUSIC"] == "1"
        #endif
        let monitor = voice.queueSuggestion
        suggestionSession = monitor.start(generation: target.generation, voicemail: mailbox,
                                          detectMusic: true, offerKey: target.offerKey) { [weak monitor] packets, onText in
            #if DEBUG && targetEnvironment(simulator)
            if scripted {
                if replayAudio {
                    // Exercise real downlink matching without a language asset or a scripted transcript.
                    return
                }
                if simulateMailbox {
                    try await Task.sleep(for: .seconds(4))
                    await onText("您的来电已转接至语音信箱，请在提示音后留言。")
                    return
                }
                if simulateKey {
                    try await Task.sleep(for: .seconds(3))
                    await monitor?.offerFinal("如需继续等待，请按七。", for: target.generation)
                    return
                }
                await onText("你等我一下，我去拿东西。")
                if simulateWait {
                    try await Task.sleep(for: .seconds(4))
                    await onText("当前所有坐席均忙，您前面还有三位正在排队。")
                }
                return
            }
            #endif
            try await QueueSpeech.run(locale: locale, packets: packets, finalOnly: mailbox != nil,
                                      onFinal: { [weak monitor] text in
                guard !Task.isCancelled, target.offerKey else { return }
                if let text {
                    await monitor?.offerFinal(text, for: target.generation)
                } else { await monitor?.clearOffer() }
            }, onText: onText)
        } classify: { text in
            await QueueIntent.suggestsWaiting(text, locale: locale)
        }
    }

    private var cloudDetail: String {
        if call?.queueFeatures == true && speakOnHuman { return "百炼识别可能收费，接通后会请客服稍等" }
        return "百炼识别对方语音，可能收费"
    }

    private func startQueue(_ generation: String, offer: QueueKeyOffer? = nil) {
        guard canOfferQueue, generation == call?.generation else { return }
        if let offer, !voice.queueSuggestion.consume(offer, for: generation) {
            model.showToast("刚才的选项过时了，没有替你按，请照现在听到的选")
            return
        }
        voice.queueSuggestion.dismiss(generation)
        _ = center.beginQueue(true, cardID: cardID, generation: generation,
                              speakOnHuman: speakOnHuman, initialKey: offer)
    }

    private struct ReplayTarget: Equatable {
        let generation: String
        let attempt: Int
    }

    private var replayTarget: ReplayTarget? {
        guard isCurrent, let call, call.state == "active", call.queue?.canReplay == true,
              call.queue?.needsOwner == true, scenePhase == .active, center.waitingCall == nil,
              !center.changingQueue, !center.switching, !model.isOffline, model.freshStatus,
              voice.link?.state == .open else { return nil }
        return ReplayTarget(generation: call.generation, attempt: replayRetry)
    }

    private func discardReplay() {
        voice.stopQueueReplay()
        replay = nil
        replayFailed = false
    }

    private func takeBack(_ generation: String) {
        guard isCurrent, generation == call?.generation else { return }
        discardReplay()
        guard let task = center.beginQueue(false, cardID: cardID, generation: generation) else { return }
        takingBack = true
        Task {
            _ = await task.value
            takingBack = false
        }
    }

    private func loadReplay(_ target: ReplayTarget?) async {
        discardReplay()
        guard let target, !Task.isCancelled else { return }
        do {
            let result = try await center.queueReplay(cardID: cardID, generation: target.generation)
            guard target == replayTarget, !Task.isCancelled else { return }
            replay = result
        } catch {
            if target == replayTarget, !Task.isCancelled { replayFailed = true }
        }
    }

    var body: some View {
        let large = typeSize.isAccessibilitySize
        let reserveReplay = call?.queue?.needsOwner == true && call?.queue?.canReplay == true
        VStack(spacing: 0) {
            CallMinimizeButton(title: "收起") { model.callPage = nil }
                .foregroundStyle(.secondary)

            if let held = center.heldCall, center.waitingCall == nil {
                heldBar(held, large: large)
            }

            if let waiting = center.waitingCall {
                waitingActiveStrip(large: large)
                // Of the call above, not of the one that rings. Limited, or it
                // would leave no room for who that is.
                AudioStatus(voice: voice)
                    .dynamicTypeSize(...DynamicTypeSize.accessibility1)
                    .fixedSize(horizontal: false, vertical: true)
                    .padding(.horizontal, 20)
                    .padding(.top, 8)
                CallScroll { _ in
                    waitingBody(waiting, large: large)
                }
                waitingDock(waiting, large: large)
                    .padding(.horizontal, 22)
                    .padding(.top, 12)
                    .padding(.bottom, large ? 12 : 34)
                    .fixedSize(horizontal: false, vertical: true)
            } else {
                CallScroll(alignment: .top) { size in
                    VStack(spacing: keyboard ? 10 : (large ? 12 : 20)) {
                        // At the top, as while it rings: what is said below
                        // comes and goes without moving the name.
                        activeHeader(large: large, size: size)
                            .frame(minHeight: keyboard || large || reserveReplay ? 0 : size.height * 0.59, alignment: .top)
                        if !keyboard, let call, !call.incoming, call.state == "active",
                           call.queue != nil || center.queuePending || suggested {
                            queueControls(call)
                        } else if !keyboard, let call, retryOnPage {
                            VStack(spacing: 8) {
                                if center.allowsVoicemailDetection(cardID: cardID, generation: call.generation),
                                   voice.queueSuggestion.checkingMailbox {
                                    Text("听到语音信箱会自动挂断再拨")
                                        .font(.footnote)
                                        .foregroundStyle(.secondary)
                                        .accessibilityIdentifier("call.mailbox.checking")
                                }
                                Button {
                                    guard isCurrent else { return }
                                    model.continueRedial(center, cardID: cardID, generation: call.generation, automatic: false)
                                } label: {
                                    Label("挂断并继续重拨", systemImage: "arrow.clockwise")
                                        .font(.body.weight(.medium))
                                        .frame(minHeight: 34)
                                        .padding(.horizontal, 6)
                                }
                                .buttonStyle(.bordered)
                                .buttonBorderShape(.capsule)
                                .accessibilityIdentifier("call.retryConnected")
                            }
                        } else if center.continuingRedial {
                            ProgressView("正在重拨…")
                        }
                        if keyboard {
                            let pad = PhoneKeyLayout(size: size, accessibility: large, inCall: true)
                            PhoneKeys(pad: pad) { key in
                                guard isCurrent else { return }
                                voice.playKey(key)
                                typed += key
                                _ = center.sendDigits(key)
                            }
                            .disabled(model.isOffline || call?.state != "active" || call?.queue != nil || center.queuePending || center.changingQueue)
                            .padding(.top, 4)
                            .padding(.horizontal, pad.columnGap / 2)
                            .onGeometryChange(for: CGFloat.self) { $0.size.width } action: { keypadWidth = $0 }
                        }
                    }
                    .padding(.top, keyboard ? 6 : 8)
                    .padding(.bottom, keyboard || large || reserveReplay ? 8 : min(48, size.height * 0.085))
                }
                if keyboard {
                    keypadFooter(large: large)
                        // Its three parts stand below the three columns, unless the keys are
                        // small on a low screen. Large text needs more room than that.
                        .frame(width: large ? nil : keypadWidth.map { max($0, 276) })
                        .padding(.horizontal, large ? 24 : 0)
                        .padding(.vertical, large ? 8 : 22)
                        .fixedSize(horizontal: false, vertical: true)
                } else {
                    controlGrid(large: large)
                        .frame(maxWidth: 362)
                        .padding(.horizontal, 24)
                        .padding(.top, 12)
                        .padding(.bottom, large ? 12 : 34)
                        .fixedSize(horizontal: false, vertical: true)
                }
            }
        }
        .multilineTextAlignment(.center)
        .onChange(of: call?.queue != nil) {
            if let call, call.queue != nil {
                keyboard = false
                voice.queueSuggestion.dismiss(call.generation)
            }
        }
        .task(id: replayTarget) { await loadReplay(replayTarget) }
        .task(id: call?.generation) {
            mailboxWindow = nil
            guard let generation = call?.generation,
                  let deadline = center.voicemailDeadline(generation: generation) else { return }
            mailboxWindow = generation
            do { try await Task.sleep(until: deadline, clock: .continuous) } catch { return }
            mailboxWindow = nil
        }
        .onChange(of: hintTarget, initial: true) { old, target in
            if let old, old != target { center.protectFromVoicemail(generation: old.generation) }
            updateHints(target)
        }
        .onChange(of: keyboard) { typed = "" }
        .onChange(of: call?.generation) { typed = "" }
        .onDisappear {
            discardReplay()
            if let call { center.protectFromVoicemail(generation: call.generation) }
            voice.queueSuggestion.stop(ifCurrent: suggestionSession)
        }
        .background(Color(uiColor: .systemGroupedBackground).ignoresSafeArea())
    }

    @ViewBuilder
    private func activeHeader(large: Bool, size: CGSize) -> some View {
        let name = model.names.name(number, server: call?.name)
        let phone = phoneText(number)
        let compact = keyboard || large || (call?.queue?.needsOwner == true && call?.queue?.canReplay == true)
        let noName = name == phone
        let nameFont = large ? Font.title2.weight(.semibold) :
            .system(size: keyboard ? 26 : (noName ? 36 : 40), weight: noName ? .medium : .semibold)
        let showsTyped = keyboard && !typed.isEmpty
        let reception = center.switching ? nil : call.flatMap { model.reception($0, voice: voice) }
        let barsBelow = large && model.cardTag(for: cardID) != nil // no room beside the card's name
        VStack(spacing: compact ? 6 : 10) {
            if !compact && size.height >= 260 {
                AvatarView(name: name, path: call?.avatar, size: min(112, max(74, size.height * 0.25)))
                    .padding(.bottom, 10)
            }
            Text(verbatim: name)
                .font(nameFont)
                .lineLimit(noName ? 1 : 2)
                .minimumScaleFactor(0.58)
                .accessibilityAddTraits(.isHeader)
                .opacity(showsTyped ? 0 : 1)
                .accessibilityHidden(showsTyped)
                .frame(maxWidth: .infinity)
                // In place of the name, which keeps its room: the keys must not move.
                .overlay {
                    if showsTyped {
                        Text(verbatim: typed)
                            .speechSpellsOutCharacters()
                            .font(nameFont)
                            .monospacedDigit()
                            .lineLimit(1)
                            .minimumScaleFactor(0.58)
                            .truncationMode(.head)
                            .frame(width: PhoneKeyLayout(size: size, accessibility: large, inCall: true).width)
                            .fixedSize(horizontal: false, vertical: true)
                            .privacySensitive()
                            .accessibilityIdentifier("call.typed")
                    }
                }
            if !noName {
                Text(verbatim: phone)
                    .font(keyboard ? .footnote : .body)
                    .foregroundStyle(.secondary)
                    .lineLimit(1)
                    .minimumScaleFactor(0.7)
            }
            let tag = model.cardTag(for: cardID)
            let line = HStack(spacing: 6) {
                if let tag {
                    cardName(tag, large: large)
                    Text("·")
                        .foregroundStyle(.tertiary)
                        .accessibilityHidden(true)
                }
                callState
                if let reception, !barsBelow { ReceptionBars(reception: reception) }
            }
            Group {
                if large, let tag {
                    ViewThatFits(in: .horizontal) {
                        line
                        VStack(spacing: 2) {
                            cardName(tag, large: true)
                            callState
                        }
                    }
                } else {
                    line
                }
            }
            .font(large ? .subheadline.weight(.medium) : .system(size: 17, weight: .medium))
            .foregroundStyle(.secondary)
            .frame(maxWidth: .infinity)
            if !keyboard { // whose keys must not move
                if let reception, barsBelow { ReceptionBars(reception: reception).font(.subheadline) }
                ReceptionNote(reception: reception)
            }
            AudioStatus(voice: voice)
            if let call { LiveCallSound(call: call) }
            if !keyboard { CallTexts(call: call).padding(.top, 4) }
        }
        .announcesGone(reception)
        .frame(maxWidth: .infinity)
        .fixedSize(horizontal: false, vertical: true)
    }

    private func cardName(_ tag: CardTag, large: Bool) -> some View {
        CardName(tag: tag, dotSize: large ? 13 : 15)
            .fixedSize(horizontal: !large && tag.label.count <= 5, vertical: true)
            .accessibilityElement(children: .ignore)
            .accessibilityLabel(Text(verbatim: tag.label))
            .accessibilityAddTraits(.isStaticText)
            .accessibilityIdentifier("call.card")
    }

    private var callState: some View {
        Group {
            if center.switching {
                HStack(spacing: 6) {
                    ProgressView()
                        .controlSize(.mini)
                    Text("正在切换…")
                }
                .accessibilityIdentifier("call.switching")
            } else if let call {
                if call.state == "held" {
                    Text("已保持")
                        .accessibilityIdentifier("call.held")
                } else {
                    CallDuration(call: call)
                        .accessibilityIdentifier("call.duration")
                }
            } else if let progress = center.connectingRedial {
                RedialStatus(progress: progress, attempt: center.displayedRedialAttempt(progress.attempt))
            } else {
                Text(center.dialing ? "正在呼叫…" : "正在接通…")
                    .accessibilityIdentifier("call.connecting")
            }
        }
    }

    private func queueControls(_ call: LiveCall) -> some View {
        let cue = voice.queueSuggestion
        return QueuePromptPanel(queue: call.queue, muted: center.muted || center.requestedMute,
                                busy: center.changingQueue, pending: center.queuePending, takingBack: takingBack,
                                music: cue.musicSuggested, cloudDetail: cloudDetail, initial: call.queueFeatures == true ? cue.keyOffer : nil,
                                replay: replayTarget == nil ? nil : replay, replayFailed: replayFailed,
                                playing: voice.replayPlaying, play: {
            guard replayTarget?.generation == call.generation else { return }
            if replayFailed { replayRetry += 1; return }
            if voice.replayPlaying { voice.stopQueueReplay() }
            else if let replay, !voice.playQueueReplay(replay) { model.showToast("现在放不了，可以直接接手") }
        }, dismiss: { cue.dismiss(call.generation) }) { initial in
            guard isCurrent else { return }
            if call.queue != nil || center.queuePending { takeBack(call.generation) }
            else { startQueue(call.generation, offer: initial) }
        }
        .disabled(model.isOffline || !model.freshStatus || center.switching)
        .padding(.horizontal, 4)
    }

    private func waitingActiveStrip(large: Bool) -> some View {
        let activeName = model.names.name(number, server: call?.name)
        let held = call?.state == "held"
        let state = center.redialing ? "自动重拨" : center.dialing ? "正在呼叫" : call == nil ? "正在接通" : held ? "已保持" : "通话中"
        let layout = large ? AnyLayout(VStackLayout(alignment: .leading, spacing: 2)) : AnyLayout(HStackLayout(spacing: 7))
        return VStack(spacing: 0) {
            HStack(spacing: 7) {
                layout {
                    Text(verbatim: "\(state) · \(activeName)")
                        .font(.subheadline.weight(.medium))
                        .foregroundStyle(.primary)
                        .lineLimit(large ? 2 : 1)
                        .multilineTextAlignment(.leading)
                    HStack(spacing: 7) {
                        if let call, !held {
                            if !large { stripDot }
                            CallDuration(call: call)
                                .font(.subheadline.weight(.medium))
                                .foregroundStyle(.secondary)
                                .accessibilityIdentifier("call.duration")
                        }
                        if let tag = model.cardTag(for: cardID) {
                            if !large || (call != nil && !held) { stripDot }
                            Text(verbatim: tag.label)
                                .font(.subheadline)
                                .foregroundStyle(.secondary)
                                .accessibilityIdentifier("call.card")
                        }
                    }
                }
                Spacer(minLength: 0)
                if center.redialing {
                    Button("停止重拨", role: .destructive) { if isCurrent { _ = center.endCall() } }
                        .frame(minHeight: 44)
                }
            }
            .padding(.horizontal, 20)
            .padding(.vertical, 10)
            Rectangle()
                .fill(Color(uiColor: .separator))
                .frame(height: 0.5)
        }
    }

    private var stripDot: some View {
        Text("·")
            .foregroundStyle(.tertiary)
            .accessibilityHidden(true)
    }

    private func waitingBody(_ waiting: CallCenter.WaitingCall, large: Bool) -> some View {
        let waitingName = model.names.name(waiting.call.number, server: waiting.call.name)
        let waitingPhone = phoneText(waiting.call.number)
        return VStack(spacing: large ? 6 : 8) {
            HStack(spacing: 5) {
                Text("新来电")
                if let cardName = model.callCardName(waiting.cardID) {
                    Text("·")
                        .foregroundStyle(.tertiary)
                        .accessibilityHidden(true)
                    Text(verbatim: cardName)
                }
            }
            .font(large ? .subheadline.weight(.medium) : .system(size: 17, weight: .medium))
            .foregroundStyle(.secondary)

            if !large {
                AvatarView(name: waitingName, path: waiting.call.avatar, size: 96)
                    .padding(.vertical, 8)
            }

            Text(verbatim: waitingName)
                .font(large ? .title2.bold() : .system(size: 40, weight: .bold))
                .tracking(-0.5)
                .foregroundStyle(.primary)
                .lineLimit(2)
                .minimumScaleFactor(0.75)
                .accessibilityAddTraits(.isHeader)

            if phoneText(waitingName) != waitingPhone {
                Text(verbatim: waitingPhone)
                    .font(large ? .subheadline : .system(size: 17))
                    .foregroundStyle(.secondary)
                    .monospacedDigit()
                    .padding(.top, 2)
            }
            CallTexts(call: waiting.call).padding(.top, 4)
            if model.declineGoesToAssistant(waiting) {
                Text("拒接后交给 AI")
                    .font(.subheadline)
                    .foregroundStyle(.secondary)
            }
        }
        .padding(.vertical, 10)
        .fixedSize(horizontal: false, vertical: true)
    }

    private func heldBar(_ held: CallCenter.HeldCall, large: Bool) -> some View {
        let name = model.names.name(held.call.number, server: held.call.name)
        let swap: () -> Void = {
            guard center.canHoldCurrent, center.heldCall?.call.generation == held.call.generation else { return }
            model.swapCalls(center)
        }
        return HStack(spacing: 10) {
            HStack(spacing: 12) {
                if !large { AvatarView(name: name, path: held.call.avatar, size: 42) }
                VStack(alignment: .leading, spacing: 3) {
                    Text("已保持 · \(name)").font(.body.weight(.medium)).lineLimit(large ? 2 : 1)
                    if let card = model.callCardName(held.cardID) {
                        Text(verbatim: card).font(.subheadline).foregroundStyle(.secondary)
                    }
                }
            }
            .frame(maxWidth: .infinity, alignment: .leading)
            .contentShape(Rectangle())
            .onTapGesture(perform: swap)
            Button("切换", action: swap)
                .buttonStyle(.bordered)
                .buttonBorderShape(.capsule)
                .dynamicTypeSize(...DynamicTypeSize.xxxLarge)
                .accessibilityHint("切换到这通电话")
                .disabled(!center.canHoldCurrent)
            Button {
                guard center.heldCall?.call.generation == held.call.generation else { return }
                model.endHeld(center)
            } label: {
                Image(systemName: "phone.down.fill").font(.body.weight(.semibold))
                    .foregroundStyle(.white)
                    .frame(width: 44, height: 44)
                    .background(Color(.systemRed), in: Circle())
            }
            .accessibilityLabel("挂断已保持的通话")
        }
        .buttonStyle(.plain)
        .multilineTextAlignment(.leading)
        .disabled(model.isOffline || center.switching)
        .padding(.horizontal, 14)
        .padding(.vertical, 12)
        .background(Color(uiColor: .secondarySystemGroupedBackground), in: RoundedRectangle(cornerRadius: 26, style: .continuous))
        .padding(.horizontal, 20)
    }

    @ViewBuilder
    private func waitingDock(_ waiting: CallCenter.WaitingCall, large: Bool) -> some View {
        let holds = call?.state != "held"
        let content = HStack(alignment: .top, spacing: large ? 12 : 22) {
            Button {
                model.answerWaiting(center, holdCurrent: false)
            } label: {
                WaitingCallLabel(title: "挂断并接听", symbols: [
                    .init(name: "phone.down.fill", size: 17, color: Color(.systemRed)),
                    .init(name: "phone.fill", size: 17, color: Color(.systemGreen)),
                ])
            }
            .accessibilityLabel("挂断并接听")

            Button {
                Task { await model.declineWaiting(center) }
            } label: {
                WaitingCallLabel(title: "拒接", symbols: [.init(name: "phone.down.fill", size: 29)], color: Color(.systemRed))
            }
            .accessibilityLabel("拒接")

            Button {
                model.answerWaiting(center, holdCurrent: true)
            } label: {
                WaitingCallLabel(title: holds ? "保持并接听" : "接听", symbols: holds ? [
                    .init(name: "pause.fill", size: 13, weight: .bold),
                    .init(name: "phone.fill", size: 23),
                ] : [.init(name: "phone.fill", size: 29)], color: Color(.systemGreen))
            }
            .accessibilityLabel(holds ? "保持并接听" : "接听")
            .disabled(!center.canHoldCurrent)
        }
        .buttonStyle(PhonePressStyle())
        .disabled(model.isOffline)

        if #available(iOS 26, *) {
            GlassEffectContainer(spacing: 24) {
                content
            }
        } else {
            content
        }
    }

    @ViewBuilder
    private func controlGrid(large: Bool) -> some View {
        let grid = Grid(horizontalSpacing: large ? 14 : 20, verticalSpacing: large ? 12 : 22) {
            GridRow(alignment: .top) {
                PhoneControlButton(title: "静音", icon: "mic.slash.fill", selected: center.muted || call?.queue != nil || center.queuePending) {
                    center.setMuted(!center.requestedMute)
                }
                .disabled(voice.link == nil || call?.state == "held" || call?.queue != nil || center.queuePending || center.changingQueue)

                PhoneControlButton(title: "拨号键盘", icon: "circle.grid.3x3.fill", shortTitle: large ? "键盘" : nil) {
                    if let call { center.protectFromVoicemail(generation: call.generation) }
                    keyboard = true
                }
                .disabled(call?.state != "active" || call?.queue != nil || center.queuePending || center.changingQueue)

                SpeakerButton(voice: voice)
            }
            GridRow(alignment: .top) {
                PhoneControlButton(title: "保持", icon: "pause.fill", selected: call?.state == "held") {
                    model.toggleHold(center, cardID: cardID, generation: call?.generation)
                }
                .disabled(model.isOffline || call == nil || center.switching)

                PhoneControlButton(title: (center.redialing || center.continuingRedial) ? "停止重拨" : "挂断", icon: "phone.down.fill", color: Color(.systemRed)) {
                    if isCurrent { _ = center.endCall() }
                }
                .disabled(model.isOffline && !center.redialing && !center.continuingRedial && !center.answering)

                moreMenu
            }
        }

        if #available(iOS 26, *) {
            GlassEffectContainer(spacing: 24) {
                grid
            }
        } else {
            grid
        }
    }

    private var offersQueue: Bool { canOfferQueue && !suggested }
    private var offersRetry: Bool { canRetry && !retryOnPage }

    private var moreMenu: some View {
        // The name opens the menu too, but as one of its own: inside the button's
        // label the round glass would stretch over it.
        VStack(spacing: 0) {
            more { PhoneControlLabel(title: "更多", icon: "ellipsis", showTitle: false) }
                .accessibilityLabel("更多")
                .accessibilityIdentifier("call.more")
            more {
                PhoneControlCaption(title: "更多")
                    .padding(.top, 7)
                    .frame(maxWidth: .infinity)
                    .contentShape(Rectangle())
            }
            .accessibilityHidden(true)
        }
        .disabled(!offersQueue && !offersRetry)
    }

    private func more(@ViewBuilder label: () -> some View) -> some View {
        // A menu does not say that it opened, and a call must not be taken for
        // a mailbox and hung up while somebody reads it.
        let protect: () -> Void = {
            if let call { center.protectFromVoicemail(generation: call.generation) }
        }
        return Menu {
            if let call, offersQueue {
                Button { startQueue(call.generation) } label: {
                    Text("AI 帮我等")
                    Text(cloudDetail)
                    Image(systemName: "hourglass")
                }
            }
            if let call, offersRetry {
                Button("挂断并继续重拨", systemImage: "arrow.clockwise") {
                    guard isCurrent else { return }
                    model.continueRedial(center, cardID: cardID, generation: call.generation, automatic: false)
                }
            }
        } label: {
            label()
        }
        .menuStyle(.button)
        .buttonStyle(PhonePressStyle())
        .menuOrder(.fixed)
        .simultaneousGesture(TapGesture().onEnded { protect() })
        .simultaneousGesture(LongPressGesture(minimumDuration: 0.1).onEnded { _ in protect() })
    }

    private func keypadFooter(large: Bool) -> some View {
        HStack(spacing: 0) {
            Spacer().frame(maxWidth: .infinity)
            PhoneControlButton(title: "挂断", icon: "phone.down.fill", color: Color(.systemRed), showTitle: false) {
                if isCurrent { _ = center.endCall() }
            }
            .disabled(model.isOffline)
            Button("收起键盘") { keyboard = false }
                .font(.body.weight(.medium))
                .lineLimit(typeSize.isAccessibilitySize ? nil : 1)
                .minimumScaleFactor(0.7)
                .foregroundStyle(.primary)
                .frame(maxWidth: .infinity, minHeight: 44)
        }
    }
}

struct PhonePressStyle: ButtonStyle {
    func makeBody(configuration: Configuration) -> some View {
        configuration.label
            .scaleEffect(configuration.isPressed ? 0.94 : 1.0)
            .animation(.spring(duration: 0.2), value: configuration.isPressed)
    }
}

struct PhoneControlButton: View {
    let title: String
    let icon: String
    var color: Color?
    var selected = false
    var showTitle = true
    /// Shown where the title would not fit; VoiceOver still says the title.
    var shortTitle: String?
    /// What the button does that its title does not say.
    var detail: String?
    let action: () -> Void

    var body: some View {
        Button(action: action) {
            PhoneControlLabel(title: shortTitle ?? title, icon: icon, color: color, selected: selected,
                              showTitle: showTitle, detail: detail)
        }
        .buttonStyle(PhonePressStyle())
        .accessibilityLabel(title)
        .accessibilityHint(detail ?? "")
        .accessibilityAddTraits(selected ? .isSelected : [])
    }
}

private struct PhoneControlCaption: View {
    @Environment(\.dynamicTypeSize) private var typeSize
    @Environment(\.isEnabled) private var isEnabled
    let title: String

    var body: some View {
        Text(title)
            .font(typeSize.isAccessibilitySize ? .caption : .footnote.weight(.medium))
            .foregroundStyle(isEnabled ? Color.primary : Color(uiColor: .tertiaryLabel))
            .lineLimit(typeSize.isAccessibilitySize ? 2 : 1)
            .minimumScaleFactor(0.8)
    }
}

/// The round ground of a call's button, grey while the button cannot be pressed.
private struct PhoneCircle: ViewModifier {
    @Environment(\.isEnabled) private var isEnabled
    var color: Color?
    var selected = false

    func body(content: Content) -> some View {
        if let color {
            content.background(color.opacity(isEnabled ? 1 : 0.45), in: Circle())
        } else if !isEnabled {
            content.background(Color(uiColor: .tertiarySystemFill), in: Circle())
        } else if selected {
            content.background(.primary, in: Circle())
        } else if #available(iOS 26, *) {
            content.glassEffect(.regular.interactive(), in: .circle)
        } else {
            content.background(Color(uiColor: .secondarySystemGroupedBackground), in: Circle())
        }
    }
}

/// One of the three answers to a second call.
private struct WaitingCallLabel: View {
    struct Symbol {
        let name: String
        let size: CGFloat
        var weight = Font.Weight.medium
        var color = Color.white
    }
    @Environment(\.dynamicTypeSize) private var typeSize
    @Environment(\.isEnabled) private var isEnabled
    let title: String
    let symbols: [Symbol]
    var color: Color?

    var body: some View {
        let scale: CGFloat = typeSize.isAccessibilitySize ? 0.8 : 1
        let disabled = color == nil ? Color(uiColor: .tertiaryLabel) : .white.opacity(0.55)
        VStack(spacing: 7) {
            HStack(spacing: 4) {
                ForEach(symbols, id: \.name) { symbol in
                    Image(systemName: symbol.name)
                        .font(.system(size: symbol.size * scale, weight: symbol.weight))
                        .foregroundStyle(isEnabled ? symbol.color : disabled)
                }
            }
            .frame(width: 76 * scale, height: 76 * scale)
            .modifier(PhoneCircle(color: color))
            PhoneControlCaption(title: title)
        }
        .frame(maxWidth: .infinity)
        .contentShape(Rectangle())
    }
}

struct PhoneControlLabel: View {
    @Environment(\.dynamicTypeSize) private var typeSize
    @Environment(\.isEnabled) private var isEnabled
    let title: String
    let icon: String
    var color: Color?
    var selected = false
    var showTitle = true
    var detail: String?

    var body: some View {
        let large = typeSize.isAccessibilitySize
        let size: CGFloat = large ? 62 : 78
        let iconColor: Color = {
            if color != nil { return .white.opacity(isEnabled ? 1 : 0.55) }
            if !isEnabled { return Color(uiColor: .tertiaryLabel) }
            if selected { return Color(uiColor: .systemBackground) }
            return .primary
        }()
        VStack(spacing: 7) {
            Image(systemName: icon)
                .font(.system(size: color != nil ? (large ? 24 : 29) : (large ? 22 : 27), weight: .medium))
                .foregroundStyle(iconColor)
                .frame(width: size, height: size)
                .modifier(PhoneCircle(color: color, selected: selected))
            if showTitle {
                VStack(spacing: 2) {
                    PhoneControlCaption(title: title)
                    if let detail {
                        Text(detail)
                            .font(.caption)
                            .foregroundStyle(isEnabled ? Color.secondary : Color(uiColor: .tertiaryLabel))
                            .multilineTextAlignment(.center)
                    }
                }
            }
        }
        .frame(maxWidth: .infinity)
        .contentShape(Rectangle())
    }
}

/// Turns the speaker on and off, or opens the iPhone's list of devices while
/// there is a headset or car to choose, as the Phone app's button does.
struct SpeakerButton: View {
    let voice: VoiceEngine
    var body: some View {
        Group {
            if voice.hasAccessory {
                PhoneControlLabel(title: "音频", icon: voice.output == .accessory ? "headphones" : "speaker.wave.3.fill",
                                  selected: voice.speaker)
                    .accessibilityHidden(true)
                    .overlay { AudioRoutePicker(output: voice.output) }
            } else {
                PhoneControlButton(title: "免提", icon: "speaker.wave.3.fill", selected: voice.speaker) {
                    voice.toggleSpeaker()
                }
            }
        }
        .disabled(voice.link == nil)
    }
}

struct AudioStatus: View {
    let voice: VoiceEngine
    var body: some View {
        Group {
            switch voice.link?.state {
            case .retrying, .open:
                if voice.link?.recovering == true {
                    // A call that just ended drops its audio a moment before the screen changes.
                    if voice.link?.showsTrouble == true { warning("手机到家里的网络不好，正在重连声音…") }
                } else if let failure = voice.audioNotice {
                    warning(failure)
                    Button("重新打开声音") { voice.restartEngine() }.buttonStyle(.bordered)
                } else if let failure = voice.failure { warning(failure) }
            case .lost where voice.link?.showsTrouble == true:
                warning(voice.link?.notice ?? "声音断了，电话还没挂")
                Button("重新连接") { voice.link?.reconnect() }.buttonStyle(.bordered)
            case .lost:
                EmptyView()
            default:
                if let failure = voice.failure { warning(failure) }
            }
        }
        .font(.callout)
    }

    private func warning(_ text: String) -> some View {
        Text(text).foregroundStyle(Color.warningOrange)
    }
}

extension AppModel {
    /// How the voice of a call gets through. Nothing is said of one on hold, nor
    /// while its sound reconnects, which `AudioStatus` tells.
    func reception(_ call: LiveCall, voice: VoiceEngine) -> CallReception? {
        let link = voice.link
        guard call.state == "active", link?.recovering != true, link?.state != .lost else { return nil }
        return CallReception(freshStatus && !isOffline ? call.quality : nil,
                             link: link?.state == .open ? link?.level : nil)
    }
}

/// The signal of the worst part of the way between the far end and here.
struct ReceptionBars: View {
    let reception: CallReception

    var body: some View {
        let (bars, label) = switch reception.level {
        case .good: (1.0, "通话信号良好")
        case .fair: (0.5, "通话信号不稳")
        case .poor: (0.25, "通话信号很差")
        case nil: (0.0, "没有通话信号")
        }
        Image(systemName: "cellularbars", variableValue: bars)
            .foregroundStyle(reception.note == nil ? AnyShapeStyle(.secondary) : AnyShapeStyle(Color.warningOrange))
            .accessibilityLabel(label)
            .accessibilityIdentifier("call.quality")
    }
}

/// Whose signal is bad, in words; nothing while all is well.
struct ReceptionNote: View {
    let reception: CallReception?

    var body: some View {
        if let note = reception?.note {
            Text(verbatim: note)
                .font(.callout)
                .foregroundStyle(Color.warningOrange)
                .multilineTextAlignment(.center)
                .accessibilityIdentifier("call.quality.note")
        }
    }
}

extension View {
    /// Has VoiceOver say that the other side cannot be heard any more. Goes on
    /// something that is there all the time, which the note is not.
    func announcesGone(_ reception: CallReception?) -> some View {
        onChange(of: reception?.isGone == true) { _, gone in
            if gone, let note = reception?.note { AccessibilityNotification.Announcement(note).post() }
        }
    }
}

struct RedialStatus: View {
    let progress: RedialProgress
    let attempt: Int

    var body: some View {
        Group {
            if progress.nextAt != nil {
                Text("第 \(attempt) 次没打通，马上再拨")
            } else {
                Text("自动重拨 · 第 \(attempt) 次")
            }
        }
        .monospacedDigit()
        .accessibilityIdentifier("call.redial")
    }
}

struct CallDuration: View {
    let call: LiveCall
    var prefix = ""
    @State private var fallback = Date.now

    var body: some View {
        TimelineView(.periodic(from: .now, by: 1)) { clock in
            let elapsed = max(0, Int(clock.date.timeIntervalSince(call.answeredAt ?? fallback)))
            Text(verbatim: prefix + String(format: "%02d:%02d", elapsed / 60, elapsed % 60))
                .monospacedDigit()
        }
    }
}

/// Codec and sample rate of a call, for those who turned it on in the settings.
struct CallSound: View {
    static let preference = "showsCallSound"
    let text: String

    var body: some View {
        Text(verbatim: text)
            .font(.footnote)
            .monospacedDigit()
            .foregroundStyle(.secondary)
            .accessibilityIdentifier("call.sound")
    }
}

struct LiveCallSound: View {
    @AppStorage(CallSound.preference) private var shows = false
    let call: LiveCall

    var body: some View {
        if shows, let sound = call.sound { CallSound(text: sound) }
    }
}

struct CallMinimizeButton: View {
    let title: String
    let action: () -> Void

    var body: some View {
        Button(action: action) {
            Image(systemName: "chevron.down")
                .font(.headline)
                .frame(maxWidth: .infinity, minHeight: 44)
                .contentShape(Rectangle())
        }
        .buttonStyle(.plain)
        .accessibilityLabel(title)
        .simultaneousGesture(DragGesture().onEnded { gesture in
            if gesture.translation.height > 45 { action() }
        })
    }
}

struct CallSheet<Content: View>: View {
    @Environment(AppModel.self) private var model
    @ViewBuilder let content: Content

    var body: some View {
        VStack(spacing: 0) {
            CallMinimizeButton(title: "收起") { model.callPage = nil }
            content
        }
        .multilineTextAlignment(.center)
        .background(Color(uiColor: .systemGroupedBackground).ignoresSafeArea())
    }
}

struct CallScroll<Content: View>: View {
    @Environment(AppModel.self) private var model
    @Environment(\.dynamicTypeSize) private var typeSize
    @State private var beganAtTop = false
    var alignment: Alignment = .center
    var bounces = true
    /// Whether the end is in view, or was before more was added below it.
    var following: Binding<Bool>?
    @ViewBuilder let content: (CGSize) -> Content

    var body: some View {
        GeometryReader { geometry in
            ScrollView {
                content(geometry.size)
                    .padding(.horizontal, 16)
                    .frame(maxWidth: .infinity, minHeight: geometry.size.height, alignment: alignment)
            }
            .scrollBounceBehavior(bounces ? .always : .basedOnSize)
            .onScrollPhaseChange { previous, phase, context in
                // Asked only once a finger has scrolled: text that arrives below
                // must not end the following of itself.
                if phase == .interacting {
                    following?.wrappedValue = false
                } else if phase == .idle {
                    let below = context.geometry.contentSize.height - context.geometry.contentOffset.y - context.geometry.containerSize.height
                    // Large text has a note below the last line.
                    following?.wrappedValue = below <= (typeSize.isAccessibilitySize ? 160 : 60)
                }
                guard bounces else { return }
                let offset = context.geometry.contentOffset.y + context.geometry.contentInsets.top
                if phase == .tracking { beganAtTop = offset <= 1 }
                if previous == .interacting && beganAtTop && offset < -60 { model.callPage = nil }
            }
        }
        .clipped()
    }
}

extension CallScroll {
    init(alignment: Alignment, bounces: Bool = true, following: Binding<Bool>? = nil,
         @ViewBuilder content: @escaping () -> Content) {
        self.init(alignment: alignment, bounces: bounces, following: following) { _ in content() }
    }
}
