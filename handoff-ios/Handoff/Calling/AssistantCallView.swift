import HandoffKit
import SwiftUI

struct AssistantCallView: View {
    @Environment(AppModel.self) private var model
    @Environment(\.dynamicTypeSize) private var typeSize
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
                CallScroll(alignment: .top) {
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
                    if let last = ai.lines.indices.last { proxy.scrollTo(last) }
                }
            }
            AudioStatus(voice: voice)
            controls
                .padding(.horizontal, 12)
                .padding(.vertical, 8)
                .fixedSize(horizontal: false, vertical: true)
            if !typeSize.isAccessibilitySize { footnote.padding(.horizontal) }
        }
    }

    private var isCurrent: Bool {
        guard case let .assistant(id, current, _) = center.phase else { return false }
        return id == cardID && current.generation == call.generation
    }

    private var controls: some View {
        HStack(alignment: .top, spacing: 8) {
            CallButton(title: "旁听", icon: center.listening ? "speaker.wave.2.fill" : "ear",
                       selected: center.listening) {
                let listen = !center.listening
                if listen { model.recording.pause() }
                Task { if isCurrent { await center.listen(listen) } }
            }
            .disabled(!center.listening && model.isOffline)
            CallButton(title: "我来接", icon: "phone.fill", color: .green) {
                if isCurrent { model.takeOver(center) }
            }
            .disabled(model.isOffline)
            if center.listening { SpeakerButton(voice: voice) }
            CallButton(title: "挂断", icon: "phone.down.fill", color: .red) {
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
                if !sameCard {
                    Text("接听时当前 AI 代接将继续进行")
                        .font(.caption)
                        .foregroundStyle(.secondary)
                }
            }

            HStack(spacing: 8) {
                Button {
                    Task { await model.declineWaiting(center) }
                } label: {
                    Text("拒接")
                        .font(.subheadline.weight(.medium))
                        .foregroundStyle(Color(uiColor: .systemRed))
                        .frame(maxWidth: .infinity, minHeight: 36)
                        .background(Color(uiColor: .systemRed).opacity(0.14), in: Capsule())
                }
                .buttonStyle(.plain)

                Button {
                    model.answerWaiting(center, holdCurrent: false)
                } label: {
                    Text(sameCard ? "结束并接听" : "结束 AI 接听")
                        .font(.subheadline.weight(.medium))
                        .foregroundStyle(.primary)
                        .lineLimit(1)
                        .minimumScaleFactor(0.85)
                        .frame(maxWidth: .infinity, minHeight: 36)
                        .background(Color(uiColor: .tertiarySystemFill), in: Capsule())
                }
                .buttonStyle(.plain)

                Button {
                    model.answerWaiting(center, holdCurrent: true)
                } label: {
                    Text(sameCard ? "保持并接听" : "直接接听")
                        .font(.subheadline.weight(.medium))
                        .foregroundStyle(.white)
                        .lineLimit(1)
                        .minimumScaleFactor(0.85)
                        .frame(maxWidth: .infinity, minHeight: 36)
                        .background(Color(uiColor: .systemGreen), in: Capsule())
                }
                .buttonStyle(.plain)
            }
            .disabled(model.isOffline || model.requestingCall)
        }
        .padding(14)
        .frame(maxWidth: .infinity, alignment: .leading)
        .multilineTextAlignment(.leading)

        if #available(iOS 26, *) {
            cardContent
                .glassEffect(.regular, in: RoundedRectangle(cornerRadius: 18))
        } else {
            cardContent
                .background(Color(uiColor: .secondarySystemGroupedBackground), in: RoundedRectangle(cornerRadius: 18))
        }
    }

    private var footnote: some View {
        Text("旁听时对方听不到你。点『我来接』后 AI 会停下，由你接着说。")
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
