import HandoffKit
import SwiftUI

struct QueuePromptPanel: View {
    @Environment(\.dynamicTypeSize) private var type
    let queue: CallQueue?
    let muted: Bool
    let busy: Bool
    let pending: Bool
    let takingBack: Bool
    let music: Bool
    let cloudDetail: String
    let initial: QueueKeyOffer?
    let replay: QueueReplay?
    let replayFailed: Bool
    let playing: Bool
    let play: () -> Void
    let dismiss: () -> Void
    let action: (QueueKeyOffer?) -> Void

    private var detail: String {
        if pending { return busy ? "麦克风已关闭" : "麦克风已关闭，可以先接手" }
        guard let queue else { return cloudDetail }
        let mic = muted ? "接手后仍静音" : "麦克风已关闭"
        if queue.greeting == "playing" { return "正在请客服稍等 · " + mic }
        if queue.greeting == "played" { return "已请客服稍等 · " + mic }
        if queue.greeting == "interrupted" { return "请客服稍等的话没说完 · " + mic }
        guard queue.state != "human", let key = queue.lastKey, queue.presses > 0 else { return mic }
        let pressed = queue.presses == 1 ? "AI 按了 \(key) 键" : "AI 按了 \(queue.presses) 次键，最后是 \(key) 键"
        return pressed + " · " + mic
    }

    private var title: String {
        if takingBack { return "正在接手…" }
        if pending { return busy ? "正在交给 AI…" : "不确定 AI 有没有开始等" }
        if queue?.state == "human" { return "可能已接通人工客服" }
        return queue?.title ?? (music ? "听到等候音乐" : "正在等人工？")
    }

    private var heading: some View {
        Text(title)
            .font(.headline)
            .accessibilityIdentifier("call.queue.status")
    }

    var body: some View {
        let attention = queue?.needsOwner == true || pending
        let suggestion = queue == nil && !pending
        let offer = suggestion ? initial : nil
        let large = type.isAccessibilitySize
        let layout = large || offer != nil ? AnyLayout(VStackLayout(alignment: .leading, spacing: 12))
                                                             : AnyLayout(HStackLayout(spacing: 12))
        VStack(alignment: .leading, spacing: 12) {
            if suggestion {
                HStack(spacing: 8) {
                    heading
                        .lineLimit(1)
                        .minimumScaleFactor(0.8)
                        .frame(maxWidth: .infinity, alignment: .leading)
                    Button(action: dismiss) {
                        Image(systemName: "xmark")
                            .font(.body.weight(.medium))
                            .dynamicTypeSize(...DynamicTypeSize.xxxLarge)
                            .foregroundStyle(.secondary)
                            .frame(height: 44)
                            .padding(.horizontal, 15)
                            .contentShape(Rectangle())
                    }
                    .buttonStyle(.plain)
                    .accessibilityLabel("这通电话不再提示")
                    .accessibilityIdentifier("call.queue.dismiss")
                    // Large enough for a finger, yet the row is as high as its text
                    // and the cross ends where the button below it does.
                    .padding(.vertical, -11)
                    .padding(.trailing, -15)
                }
                // Closer to its note, unless the cross would reach into a button there.
                .padding(.bottom, offer != nil && !large ? -8 : 0)
            }
            layout {
                if !suggestion || !large {
                    VStack(alignment: .leading, spacing: 5) {
                        if !suggestion { heading }
                        if !large { Text(detail).font(.subheadline).foregroundStyle(.secondary) }
                    }
                    .multilineTextAlignment(.leading)
                    .frame(maxWidth: .infinity, alignment: .leading)
                }
                if let offer {
                    let actions = large ? AnyLayout(VStackLayout(alignment: .leading))
                                        : AnyLayout(HStackLayout(spacing: 12))
                    actions {
                        Button { action(offer) } label: {
                            Text("按 \(offer.key) 再让 AI 等").frame(maxWidth: large ? .infinity : nil)
                        }
                            .buttonStyle(.borderedProminent).buttonBorderShape(.capsule)
                            .accessibilityIdentifier("call.queue.firstKey")
                        Button { action(nil) } label: {
                            Text("AI 帮我等").frame(maxWidth: large ? .infinity : nil)
                        }
                            .buttonStyle(.bordered).buttonBorderShape(.capsule)
                    }
                    .font(.body.weight(.semibold))
                    .controlSize(.large)
                    .disabled(busy)
                } else {
                    Button { action(nil) } label: {
                        HStack(spacing: 5) {
                            if busy { ProgressView().controlSize(.small) }
                            Text(suggestion ? "AI 帮我等" : "接手")
                                .font(.body.weight(.semibold))
                        }
                        .frame(minHeight: 34)
                        .padding(.horizontal, 3)
                    }
                    .fixedSize()
                    .buttonStyle(.borderedProminent)
                    .buttonBorderShape(.capsule)
                    .tint(attention ? Color.green : Color.blue)
                    .foregroundStyle(.white)
                    .disabled(busy)
                }
                // Above the button, text this large would push it out of sight,
                // and the hint is only there for a while.
                if large {
                    Text(detail).font(.subheadline).foregroundStyle(.secondary).multilineTextAlignment(.leading)
                }
            }
            if let replay, queue?.needsOwner == true {
                Divider()
                if !replay.text.isEmpty {
                    Text(verbatim: replay.text)
                        .font(.body).multilineTextAlignment(.leading)
                        .lineLimit(4).privacySensitive()
                        .accessibilityIdentifier("call.queue.opening")
                }
                if replay.audio != nil {
                    Button(action: play) {
                        Label(playing ? "停止播放" : "听对方刚说的", systemImage: playing ? "stop.fill" : "play.fill")
                            .frame(minHeight: 44)
                    }
                    .accessibilityIdentifier("call.queue.replay")
                    .disabled(busy)
                }
            } else if replayFailed && queue?.needsOwner == true {
                Button("没拿到对方说的话，重试", action: play).frame(minHeight: 44)
            }
        }
        .padding(16)
        .background(Color(uiColor: .secondarySystemGroupedBackground), in: RoundedRectangle(cornerRadius: 26, style: .continuous))
        .overlay {
            RoundedRectangle(cornerRadius: 26, style: .continuous)
                .strokeBorder(.primary.opacity(0.055), lineWidth: 0.5)
        }
        .frame(maxWidth: 425)
        .fixedSize(horizontal: false, vertical: true)
    }
}
