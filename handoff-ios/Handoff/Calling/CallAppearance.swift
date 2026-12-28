import HandoffKit
import SwiftUI

struct CallPortrait: View {
    let name: String
    let number: String
    let path: String?
    let size: CGFloat

    var body: some View {
        Group {
            if let path, !path.isEmpty {
                AvatarView(name: name, path: path, size: size)
            } else {
                ZStack {
                    Circle().fill(LinearGradient(colors: [Color(.systemGray2), Color(.systemGray)],
                                                 startPoint: .top, endPoint: .bottom))
                    if name == phoneText(number) || name.isEmpty {
                        Image(systemName: "person.fill")
                            .font(.system(size: size * 0.52, weight: .regular))
                    } else {
                        let shortName = name.count == 2 && name.unicodeScalars.allSatisfy { $0.properties.isIdeographic }
                        Text(verbatim: shortName ? name : String(name.prefix(1)))
                            .font(.system(size: size * (shortName ? 0.33 : 0.45), weight: .medium, design: .rounded))
                    }
                }
                .foregroundStyle(.white)
            }
        }
        .frame(width: size, height: size)
        .clipShape(Circle())
        .overlay { Circle().strokeBorder(.primary.opacity(0.06), lineWidth: 0.5) }
        .accessibilityHidden(true)
    }
}

struct QueuePromptPanel: View {
    @Environment(\.dynamicTypeSize) private var type
    let queue: CallQueue?
    let muted: Bool
    let busy: Bool
    let pending: Bool
    let music: Bool
    let cloudDetail: String
    let initial: QueueKeyOffer?
    let replay: QueueReplay?
    let replayFailed: Bool
    let playing: Bool
    let play: () -> Void
    let action: (QueueKeyOffer?) -> Void

    private var detail: String {
        if pending { return busy ? "麦克风已关闭" : "麦克风已关闭，请接手或稍候" }
        guard let queue else { return cloudDetail }
        let mic = muted ? "接手后仍静音" : "麦克风已关闭"
        if queue.greeting == "playing" { return "正在请客服稍等 · " + mic }
        if queue.greeting == "played" { return "已播放稍等提示 · " + mic }
        if queue.greeting == "interrupted" { return "稍等提示已中断 · " + mic }
        if let key = queue.lastKey, queue.presses > 0 {
            return "已按 \(queue.presses) 次，最近按 \(key) · \(mic)"
        }
        return mic
    }

    private var title: String {
        if pending { return busy ? "正在开启排队…" : "等待确认排队状态" }
        if queue?.state == "human" { return "可能已接通人工客服" }
        return queue?.title ?? (music ? "听到等候音乐" : "正在等人工？")
    }

    var body: some View {
        let attention = queue?.needsOwner == true || pending
        let offer = queue == nil && !pending ? initial : nil
        let large = type.isAccessibilitySize
        let layout = large || offer != nil ? AnyLayout(VStackLayout(alignment: .leading, spacing: 12))
                                                             : AnyLayout(HStackLayout(spacing: 12))
        VStack(alignment: .leading, spacing: 12) {
            layout {
                VStack(alignment: .leading, spacing: 5) {
                    HStack(spacing: 6) {
                        Image(systemName: attention ? "phone.fill" : music ? "music.note" : "waveform")
                            .foregroundStyle(attention ? Color.green : Color.blue)
                            .accessibilityHidden(true)
                        Text(title)
                            .font(.headline)
                            .accessibilityIdentifier("call.queue.status")
                    }
                    if !large { Text(detail).font(.subheadline).foregroundStyle(.secondary) }
                }
                .multilineTextAlignment(.leading)
                .frame(maxWidth: .infinity, alignment: .leading)
                if let offer {
                    let actions = large ? AnyLayout(VStackLayout(alignment: .leading))
                                        : AnyLayout(HStackLayout(spacing: 12))
                    actions {
                        Button("按 \(offer.key) 并开始等候") { action(offer) }
                            .buttonStyle(.borderedProminent).buttonBorderShape(.capsule)
                            .accessibilityIdentifier("call.queue.firstKey")
                        Button("只等候") { action(nil) }
                            .buttonStyle(.bordered).buttonBorderShape(.capsule)
                    }
                    .font(.body.weight(.semibold))
                    .controlSize(.large)
                    .disabled(busy)
                } else {
                    Button { action(nil) } label: {
                        HStack(spacing: 5) {
                            if busy { ProgressView().controlSize(.small) }
                            Text(queue == nil && !pending ? "AI 帮我等" : "接手")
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
                        Label(playing ? "停止回听" : "回听开场白", systemImage: playing ? "stop.fill" : "play.fill")
                            .frame(minHeight: 44)
                    }
                    .accessibilityIdentifier("call.queue.replay")
                    .disabled(busy)
                }
            } else if replayFailed && queue?.needsOwner == true {
                Button("重新获取开场白", action: play).frame(minHeight: 44)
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
