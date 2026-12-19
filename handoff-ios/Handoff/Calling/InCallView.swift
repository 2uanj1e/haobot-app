import HandoffKit
import SwiftUI

struct InCallView: View {
    @Environment(AppModel.self) private var model
    @Environment(\.dynamicTypeSize) private var typeSize
    @State private var keyboard = false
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

    var body: some View {
        CallSheet {
            CallScroll { size in
                VStack(spacing: keyboard ? 8 : (typeSize.isAccessibilitySize ? 10 : 20)) {
                    CallIdentity(cardID: cardID, number: number, call: call, compact: keyboard || typeSize.isAccessibilitySize)
                    if let call {
                        CallDuration(call: call)
                            .font(.title2).foregroundStyle(.secondary)
                            .accessibilityIdentifier("call.duration")
                    } else {
                        Text("正在接通…").font(.title2)
                            .accessibilityIdentifier("call.connecting")
                    }
                    AudioStatus(voice: voice)
                    if keyboard {
                        let pad = PhoneKeyLayout(size: size, accessibility: typeSize.isAccessibilitySize, inCall: true)
                        PhoneKeys(pad: pad) { key in
                            guard isCurrent else { return }
                            voice.playKey(key)
                            _ = center.sendDigits(key)
                        }
                        .disabled(model.isOffline || call == nil)
                        Button("收起键盘") { keyboard = false }
                            .buttonStyle(.bordered)
                            .frame(minHeight: 44)
                    } else {
                        Spacer(minLength: 12)
                        HStack(alignment: .top, spacing: 8) {
                            CallButton(title: "静音", icon: "mic.slash.fill", selected: center.muted) {
                                center.setMuted(!center.requestedMute)
                            }
                            .disabled(voice.link == nil)
                            CallButton(title: "拨号键盘", icon: "circle.grid.3x3.fill") { keyboard = true }
                                .disabled(call == nil)
                            SpeakerButton(voice: voice)
                        }
                    }
                }
            }
            CallButton(title: "挂断", icon: "phone.down.fill", color: .red) {
                if isCurrent { _ = center.endCall() }
            }
            .frame(maxWidth: 144)
            .disabled(model.isOffline)
            .padding(.vertical, typeSize.isAccessibilitySize ? 6 : 16)
            .fixedSize(horizontal: false, vertical: true)
        }
    }
}

struct SpeakerButton: View {
    let voice: VoiceEngine
    var body: some View {
        CallButton(title: "免提", icon: "speaker.wave.3.fill", selected: voice.speaker) {
            voice.toggleSpeaker()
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
                    if voice.link?.showsTrouble == true { Text("网络不好，正在重连声音…") }
                } else if let failure = voice.audioNotice {
                    Text(failure)
                    Button("重新打开声音") { voice.restartEngine() }.buttonStyle(.bordered)
                } else if let failure = voice.failure { Text(failure) }
            case .lost where voice.link?.showsTrouble == true:
                Text(voice.link?.notice ?? "声音断了，电话还没挂")
                Button("重新连接") { voice.link?.reconnect() }
                    .buttonStyle(.bordered)
                    .tint(.accentColor)
            case .lost:
                EmptyView()
            default:
                if let failure = voice.failure { Text(failure) }
            }
        }
        .foregroundStyle(Color.warningOrange)
        .font(.callout)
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
    @State private var beganAtTop = false
    var alignment: Alignment = .center
    var bounces = true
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
    init(alignment: Alignment, bounces: Bool = true, @ViewBuilder content: @escaping () -> Content) {
        self.init(alignment: alignment, bounces: bounces) { _ in content() }
    }
}
