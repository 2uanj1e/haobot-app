import HandoffKit
import SwiftUI

struct AssistantCallView: View {
    @Environment(AppModel.self) private var model
    @Environment(\.dynamicTypeSize) private var typeSize
    /// Whether new words scroll into view: not while somebody reads back.
    @State private var following = true
    let center: CallCenter
    let voice: VoiceEngine
    let cardID: String
    let call: LiveCall
    let ai: AssistantLive

    var body: some View {
        CallSheet {
            if let waiting = center.waitingCall {
                waitingCard(waiting)
                    .padding(.horizontal, 12)
                    .padding(.top, 8)
                    .padding(.bottom, 4)
                    .fixedSize(horizontal: false, vertical: true)
            }
            ScrollViewReader { proxy in
                CallScroll(alignment: .top, following: $following) {
                    VStack(spacing: 8) {
                        CallIdentity(cardID: cardID, number: call.number, call: call, compact: true)
                        CallTexts(call: call)
                        Group {
                            if ai.phase == "connecting" {
                                Text("AI 正在接起…")
                            } else {
                                let reception = model.reception(call, voice: voice)
                                HStack(spacing: 6) {
                                    CallDuration(call: call, prefix: "AI 已接听 ")
                                    if let reception { ReceptionBars(reception: reception) }
                                }
                                .announcesGone(reception)
                                ReceptionNote(reception: reception)
                                LiveCallSound(call: call)
                            }
                        }
                        .font(typeSize.isAccessibilitySize ? .caption : .body)
                        .foregroundStyle(.secondary)
                        ForEach(Array(ai.lines.enumerated()), id: \.offset) { index, line in
                            TranscriptBubble(line: line).id(index)
                        }
                        if typeSize.isAccessibilitySize { footnote }
                    }
                    .padding(.vertical, 8)
                }
                // Follow the newest words, even when the explanatory note
                // continues below them and can be reached by scrolling.
                .onChange(of: ai.lines, initial: true) {
                    if following, let last = ai.lines.indices.last { proxy.scrollTo(last) }
                }
            }
            AudioStatus(voice: voice)
            controls
                .padding(.horizontal, 4)
                .padding(.vertical, 8)
                .fixedSize(horizontal: false, vertical: true)
        }
    }

    private var isCurrent: Bool {
        guard case let .assistant(id, current, _) = center.phase else { return false }
        return id == cardID && current.generation == call.generation
    }

    private var controls: some View {
        HStack(alignment: .top, spacing: 0) {
            PhoneControlButton(title: "旁听", icon: "ear", selected: center.listening,
                               detail: typeSize.isAccessibilitySize ? nil : "对方听不到你") {
                let listen = !center.listening
                if listen { model.recording.pause() }
                Task { if isCurrent { await center.listen(listen) } }
            }
            .disabled(!center.listening && model.isOffline)
            SpeakerButton(voice: voice)
            PhoneControlButton(title: "我来接", icon: "phone.fill", color: Color(.systemGreen)) {
                if isCurrent { model.takeOver(center) }
            }
            .disabled(model.isOffline)
            PhoneControlButton(title: "挂断", icon: "phone.down.fill", color: Color(.systemRed)) {
                if isCurrent { _ = center.endCall() }
            }
            .disabled(model.isOffline)
        }
        .disabled(model.requestingCall)
    }

    @ViewBuilder
    private func waitingCard(_ waiting: CallCenter.WaitingCall) -> some View {
        let sameCard = waiting.cardID == cardID
        let name = model.names.name(waiting.call.number, server: waiting.call.name)
        let phone = phoneText(waiting.call.number)
        let cardContent = VStack(alignment: .leading, spacing: 10) {
            HStack(spacing: 6) {
                Image(systemName: "phone.arrow.down.left.fill")
                    .font(.caption.weight(.semibold))
                    .foregroundStyle(Color(uiColor: .systemGreen))
                    .accessibilityHidden(true)
                Text("新来电")
                if let cardName = model.callCardName(waiting.cardID) {
                    Text("·")
                        .foregroundStyle(.tertiary)
                        .accessibilityHidden(true)
                    Text(verbatim: cardName)
                }
                Spacer(minLength: 0)
            }
            .font(.caption.weight(.semibold))
            .foregroundStyle(.secondary)

            VStack(alignment: .leading, spacing: 2) {
                Text(verbatim: name)
                    .font(.headline)
                    .foregroundStyle(.primary)
                    .lineLimit(1)
                if phoneText(name) != phone {
                    Text(verbatim: phone)
                        .font(.subheadline)
                        .foregroundStyle(.secondary)
                        .monospacedDigit()
                        .lineLimit(1)
                }
                Group {
                    Text(sameCard ? "保持后 AI 会退出，原来那通转给你" : "另一张卡上的 AI 会继续说")
                    if model.declineGoesToAssistant(waiting) { Text("拒接后交给 AI") }
                }
                .font(.caption)
                .foregroundStyle(.secondary)
            }

            ViewThatFits(in: .horizontal) {
                HStack(spacing: 8) { waitingAnswers(sameCard: sameCard, stacked: false) }
                    .lineLimit(1)
                VStack(spacing: 8) { waitingAnswers(sameCard: sameCard, stacked: true) }
                    .multilineTextAlignment(.center)
            }
            .font(.subheadline.weight(.medium))
            .controlSize(.large)
            .buttonBorderShape(.capsule)
            .disabled(model.isOffline || model.requestingCall)
        }
        .padding(14)
        .frame(maxWidth: .infinity, alignment: .leading)
        .multilineTextAlignment(.leading)
        // The card does not scroll: with larger text its buttons would leave the screen.
        .dynamicTypeSize(...DynamicTypeSize.accessibility2)

        if #available(iOS 26, *) {
            cardContent
                .glassEffect(.regular, in: RoundedRectangle(cornerRadius: 18))
        } else {
            cardContent
                .background(Color(uiColor: .secondarySystemGroupedBackground), in: RoundedRectangle(cornerRadius: 18))
        }
    }

    /// In the order of the call page.
    @ViewBuilder
    private func waitingAnswers(sameCard: Bool, stacked: Bool) -> some View {
        Button { model.answerWaiting(center, holdCurrent: false) } label: {
            Text("挂断并接听").frame(maxWidth: .infinity)
        }
        .buttonStyle(.bordered)
        Button { Task { await model.declineWaiting(center) } } label: {
            Text("拒接").frame(maxWidth: stacked ? .infinity : nil)
        }
        .buttonStyle(.bordered)
        .tint(.red)
        .fixedSize(horizontal: !stacked, vertical: false)
        Button { model.answerWaiting(center, holdCurrent: true) } label: {
            Text(sameCard ? "保持并接听" : "接听").frame(maxWidth: .infinity)
        }
        .buttonStyle(.borderedProminent)
        .tint(.green)
    }

    private var footnote: some View {
        Text("旁听时对方听不到你")
            .font(.footnote)
            .foregroundStyle(.secondary)
            .fixedSize(horizontal: false, vertical: true)
            .padding(.bottom, 8)
    }
}

struct TranscriptBubble: View {
    @Environment(AppModel.self) private var model
    let line: TranscriptLine

    var body: some View {
        let assistant = line.role == "assistant"
        let draft = line.final == false
        Text(verbatim: line.text)
            .multilineTextAlignment(.leading)
            .fixedSize(horizontal: false, vertical: true)
            .padding(.horizontal, 12)
            .padding(.vertical, 8)
            .foregroundStyle(draft ? Color.secondary : (assistant ? .white : .primary))
            .background(assistant && !draft ? Color.accentColor : Color(uiColor: .secondarySystemGroupedBackground),
                        in: RoundedRectangle(cornerRadius: 17))
            .contextMenu { Button("拷贝") { model.copy(line.text) } }
            .padding(assistant ? .leading : .trailing, 32)
            .frame(maxWidth: .infinity, alignment: assistant ? .trailing : .leading)
            .accessibilityLabel(Text(verbatim: "\(assistant ? "AI 助理" : "来电人")，\(line.text)"))
    }
}
