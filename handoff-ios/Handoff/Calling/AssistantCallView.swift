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
            ScrollViewReader { proxy in
                CallScroll(alignment: .top) {
                    VStack(spacing: 8) {
                        CallIdentity(cardID: cardID, number: call.number, call: call, compact: true)
                        Group {
                            if ai.phase == "connecting" {
                                Text("AI 正在接起…")
                            } else {
                                CallDuration(call: call, prefix: "AI 已接听 ")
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
