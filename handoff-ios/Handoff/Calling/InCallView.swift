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
        let large = typeSize.isAccessibilitySize
        VStack(spacing: 0) {
            CallMinimizeButton(title: "收起") { model.callPage = nil }
                .foregroundStyle(.secondary)

            if let held = center.heldCall, center.waitingCall == nil {
                heldBar(held)
            }

            if let waiting = center.waitingCall {
                waitingActiveStrip(waiting)
                CallScroll(alignment: .top) { _ in
                    waitingBody(waiting, large: large)
                }
                waitingDock(waiting, large: large)
                    .padding(.horizontal, 22)
                    .padding(.top, 12)
                    .padding(.bottom, large ? 12 : 34)
                    .fixedSize(horizontal: false, vertical: true)
            } else {
                CallScroll(alignment: .top) { size in
                    VStack(spacing: keyboard ? 14 : (large ? 10 : 18)) {
                        activeHeader(large: large)
                        AudioStatus(voice: voice)
                        if keyboard {
                            let pad = PhoneKeyLayout(size: size, accessibility: large, inCall: true)
                            PhoneKeys(pad: pad) { key in
                                guard isCurrent else { return }
                                voice.playKey(key)
                                _ = center.sendDigits(key)
                            }
                            .disabled(model.isOffline || call == nil || call?.state == "held")
                            .padding(.top, 4)
                        }
                    }
                    .padding(.top, keyboard ? 6 : (large ? 10 : 32))
                    .padding(.bottom, 8)
                }
                if keyboard {
                    keypadFooter(large: large)
                        .padding(.horizontal, 24)
                        .padding(.vertical, large ? 8 : 22)
                        .fixedSize(horizontal: false, vertical: true)
                } else {
                    controlGrid(large: large)
                        .padding(.horizontal, 24)
                        .padding(.top, 12)
                        .padding(.bottom, large ? 12 : 34)
                        .fixedSize(horizontal: false, vertical: true)
                }
            }
        }
        .multilineTextAlignment(.center)
        .background(Color(uiColor: .systemGroupedBackground).ignoresSafeArea())
    }

    @ViewBuilder
    private func activeHeader(large: Bool) -> some View {
        let name = model.names.name(number, server: call?.name)
        let phone = phoneText(number)
        let compact = keyboard || large
        VStack(spacing: compact ? 4 : 6) {
            HStack(spacing: 6) {
                if let tag = model.cardTag(for: cardID) {
                    CardName(tag: tag, dotSize: large ? 13 : 15)
                        .accessibilityElement(children: .ignore)
                        .accessibilityLabel(Text(verbatim: tag.label))
                        .accessibilityAddTraits(.isStaticText)
                        .accessibilityIdentifier("call.card")
                    Text("·")
                        .foregroundStyle(.tertiary)
                        .accessibilityHidden(true)
                }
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
                    } else {
                        Text("正在接通…")
                            .accessibilityIdentifier("call.connecting")
                    }
                }
            }
            .font(large ? .subheadline.weight(.medium) : .system(size: 17, weight: .medium))
            .foregroundStyle(.secondary)

            if !compact, let avatar = call?.avatar, !avatar.isEmpty {
                AvatarView(name: name, path: avatar, size: 84)
                    .padding(.vertical, 8)
            }

            Text(verbatim: name)
                .font(large ? .title2.bold() : (keyboard ? .system(size: 28, weight: .bold) : .system(size: 40, weight: .bold)))
                .tracking(compact ? -0.3 : -0.5)
                .foregroundStyle(.primary)
                .lineLimit(2)
                .minimumScaleFactor(0.75)
                .accessibilityAddTraits(.isHeader)

            if phoneText(name) != phone {
                Text(verbatim: phone)
                    .font(keyboard ? .subheadline : .system(size: 17))
                    .foregroundStyle(.secondary)
                    .monospacedDigit()
                    .padding(.top, 2)
            }

            if let call {
                LiveCallSound(call: call)
                    .padding(.top, 2)
            }
        }
        .fixedSize(horizontal: false, vertical: true)
    }

    private func waitingActiveStrip(_ waiting: CallCenter.WaitingCall) -> some View {
        let activeName = model.names.name(number, server: call?.name)
        return VStack(spacing: 0) {
            HStack(spacing: 7) {
                Circle()
                    .fill(Color(uiColor: .systemGreen))
                    .frame(width: 7, height: 7)
                    .accessibilityHidden(true)
                Text("正在通话 · \(activeName)")
                    .font(.subheadline.weight(.medium))
                    .foregroundStyle(.primary)
                    .lineLimit(1)
                if let call {
                    Text("·")
                        .foregroundStyle(.tertiary)
                        .accessibilityHidden(true)
                    CallDuration(call: call)
                        .font(.subheadline.weight(.medium))
                        .foregroundStyle(.secondary)
                        .accessibilityIdentifier("call.duration")
                }
                if let tag = model.cardTag(for: cardID) {
                    Text("·")
                        .foregroundStyle(.tertiary)
                        .accessibilityHidden(true)
                    Text(verbatim: tag.label)
                        .font(.subheadline)
                        .foregroundStyle(.secondary)
                        .accessibilityIdentifier("call.card")
                }
                Spacer(minLength: 0)
            }
            .padding(.horizontal, 20)
            .padding(.vertical, 10)
            Rectangle()
                .fill(Color(uiColor: .separator))
                .frame(height: 0.5)
        }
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

            if !large, let avatar = waiting.call.avatar, !avatar.isEmpty {
                AvatarView(name: waitingName, path: avatar, size: 84)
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

            AudioStatus(voice: voice)
                .padding(.top, 8)
        }
        .padding(.top, large ? 16 : 36)
        .fixedSize(horizontal: false, vertical: true)
    }

    private func heldBar(_ held: CallCenter.HeldCall) -> some View {
        let name = model.names.name(held.call.number, server: held.call.name)
        return VStack(spacing: 0) {
            HStack(spacing: 12) {
                Button {
                    model.swapCalls(center)
                } label: {
                    VStack(alignment: .leading, spacing: 1) {
                        Text("已保持 · \(name)")
                            .font(.subheadline.weight(.semibold))
                            .foregroundStyle(.primary)
                            .lineLimit(1)
                        if let cardName = model.callCardName(held.cardID) {
                            Text(verbatim: cardName)
                                .font(.caption)
                                .foregroundStyle(.secondary)
                        }
                    }
                    .frame(maxWidth: .infinity, alignment: .leading)
                    .contentShape(Rectangle())
                }
                .buttonStyle(.plain)
                .disabled(model.isOffline || center.switching)

                heldSwapButton
                    .disabled(model.isOffline || center.switching)

                Button("挂断") {
                    model.endHeld(center)
                }
                .font(.subheadline.weight(.medium))
                .foregroundStyle(Color(uiColor: .systemRed))
                .padding(.horizontal, 12)
                .padding(.vertical, 6)
                .background(Color(uiColor: .systemRed).opacity(0.14), in: Capsule())
                .disabled(model.isOffline || center.switching)
            }
            .padding(.horizontal, 20)
            .padding(.vertical, 10)
            Rectangle()
                .fill(Color(uiColor: .separator))
                .frame(height: 0.5)
        }
    }

    @ViewBuilder
    private var heldSwapButton: some View {
        let label = Group {
            if center.switching {
                HStack(spacing: 5) {
                    ProgressView()
                        .controlSize(.mini)
                    Text("切换中")
                }
            } else {
                Text("切换")
            }
        }
        if #available(iOS 26, *) {
            Button {
                model.swapCalls(center)
            } label: {
                label
            }
            .font(.subheadline.weight(.medium))
            .foregroundStyle(.primary)
            .buttonStyle(.glass)
            .controlSize(.small)
        } else {
            Button {
                model.swapCalls(center)
            } label: {
                label
            }
            .font(.subheadline.weight(.medium))
            .foregroundStyle(.primary)
            .padding(.horizontal, 12)
            .padding(.vertical, 6)
            .background(Color(uiColor: .secondarySystemGroupedBackground), in: Capsule())
        }
    }

    @ViewBuilder
    private func waitingDock(_ waiting: CallCenter.WaitingCall, large: Bool) -> some View {
        let size: CGFloat = large ? 60 : 76
        let content = HStack(alignment: .top, spacing: large ? 12 : 22) {
            // End & Accept
            Button {
                model.answerWaiting(center, holdCurrent: false)
            } label: {
                VStack(spacing: 7) {
                    waitingCircle(size: size, style: .glass) {
                        HStack(spacing: 4) {
                            Image(systemName: "phone.down.fill")
                                .font(.system(size: large ? 14 : 17, weight: .medium))
                                .foregroundStyle(Color(.systemRed))
                            Image(systemName: "phone.fill")
                                .font(.system(size: large ? 14 : 17, weight: .medium))
                                .foregroundStyle(Color(.systemGreen))
                        }
                    }
                    Text("挂断并接听")
                        .font(large ? .caption : .footnote.weight(.medium))
                        .foregroundStyle(.primary)
                        .lineLimit(1)
                        .minimumScaleFactor(0.8)
                }
                .frame(maxWidth: .infinity)
                .contentShape(Rectangle())
            }
            .buttonStyle(PhonePressStyle())
            .accessibilityLabel("挂断并接听")

            // Decline
            Button {
                Task { await model.declineWaiting(center) }
            } label: {
                VStack(spacing: 7) {
                    waitingCircle(size: size, style: .solid(Color(uiColor: .systemRed))) {
                        Image(systemName: "phone.down.fill")
                            .font(.system(size: large ? 24 : 29, weight: .medium))
                            .foregroundStyle(.white)
                    }
                    Text("拒接")
                        .font(large ? .caption : .footnote.weight(.medium))
                        .foregroundStyle(.primary)
                        .lineLimit(1)
                        .minimumScaleFactor(0.8)
                }
                .frame(maxWidth: .infinity)
                .contentShape(Rectangle())
            }
            .buttonStyle(PhonePressStyle())
            .accessibilityLabel("拒接")

            // Hold & Accept
            Button {
                model.answerWaiting(center, holdCurrent: true)
            } label: {
                VStack(spacing: 7) {
                    waitingCircle(size: size, style: .solid(Color(uiColor: .systemGreen))) {
                        HStack(spacing: 3) {
                            Image(systemName: "pause.fill")
                                .font(.system(size: large ? 10 : 13, weight: .bold))
                                .foregroundStyle(.white)
                            Image(systemName: "phone.fill")
                                .font(.system(size: large ? 19 : 23, weight: .medium))
                                .foregroundStyle(.white)
                        }
                    }
                    Text("保持并接听")
                        .font(large ? .caption : .footnote.weight(.medium))
                        .foregroundStyle(.primary)
                        .lineLimit(1)
                        .minimumScaleFactor(0.8)
                }
                .frame(maxWidth: .infinity)
                .contentShape(Rectangle())
            }
            .buttonStyle(PhonePressStyle())
            .accessibilityLabel("保持并接听")
        }
        .disabled(model.isOffline)

        if #available(iOS 26, *) {
            GlassEffectContainer(spacing: 24) {
                content
            }
        } else {
            content
        }
    }

    private enum WaitingCircleStyle {
        case glass
        case solid(Color)
    }

    @ViewBuilder
    private func waitingCircle<Icon: View>(size: CGFloat, style: WaitingCircleStyle, @ViewBuilder icon: () -> Icon) -> some View {
        switch style {
        case .glass:
            if #available(iOS 26, *) {
                icon()
                    .frame(width: size, height: size)
                    .glassEffect(.regular.interactive(), in: .circle)
            } else {
                icon()
                    .frame(width: size, height: size)
                    .background(Color(uiColor: .secondarySystemGroupedBackground), in: Circle())
            }
        case let .solid(color):
            icon()
                .frame(width: size, height: size)
                .background(color, in: Circle())
        }
    }

    @ViewBuilder
    private func controlGrid(large: Bool) -> some View {
        let grid = Grid(horizontalSpacing: large ? 14 : 24, verticalSpacing: large ? 12 : 18) {
            GridRow {
                PhoneControlButton(title: "静音", icon: "mic.slash.fill", selected: center.muted) {
                    center.setMuted(!center.requestedMute)
                }
                .disabled(voice.link == nil || call?.state == "held")

                PhoneControlButton(title: "拨号键盘", icon: "circle.grid.3x3.fill") {
                    keyboard = true
                }
                .disabled(call == nil || call?.state == "held")

                PhoneControlButton(title: "免提", icon: "speaker.wave.3.fill", selected: voice.speaker) {
                    voice.toggleSpeaker()
                }
                .disabled(voice.link == nil)
            }
            GridRow {
                PhoneControlButton(title: "保持", icon: "pause.fill", selected: call?.state == "held") {
                    model.toggleHold(center, cardID: cardID, generation: call?.generation)
                }
                .disabled(model.isOffline || call == nil || center.switching)

                PhoneControlButton(title: "挂断", icon: "phone.down.fill", color: Color(.systemRed)) {
                    if isCurrent { _ = center.endCall() }
                }
                .disabled(model.isOffline)

                PhoneControlButton(title: center.switching ? "切换中…" : "切换", icon: "arrow.left.arrow.right") {
                    model.swapCalls(center)
                }
                .disabled(model.isOffline || center.heldCall == nil || center.switching)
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

    private func keypadFooter(large: Bool) -> some View {
        HStack(spacing: 12) {
            Spacer().frame(maxWidth: .infinity)
            PhoneControlButton(title: "挂断", icon: "phone.down.fill", color: Color(.systemRed), showTitle: false) {
                if isCurrent { _ = center.endCall() }
            }
            .disabled(model.isOffline)
            Button("收起键盘") { keyboard = false }
                .font(.body.weight(.medium))
                .foregroundStyle(.primary)
                .frame(maxWidth: .infinity, minHeight: 44)
        }
    }
}

private struct PhonePressStyle: ButtonStyle {
    func makeBody(configuration: Configuration) -> some View {
        configuration.label
            .scaleEffect(configuration.isPressed ? 0.94 : 1.0)
            .animation(.spring(duration: 0.2), value: configuration.isPressed)
    }
}

private struct PhoneControlButton: View {
    @Environment(\.dynamicTypeSize) private var typeSize
    @Environment(\.isEnabled) private var isEnabled
    let title: String
    let icon: String
    var color: Color?
    var selected = false
    var showTitle = true
    let action: () -> Void

    var body: some View {
        let large = typeSize.isAccessibilitySize
        let size: CGFloat = large ? 62 : 78
        let iconColor: Color = {
            if color != nil { return .white.opacity(isEnabled ? 1 : 0.55) }
            if !isEnabled { return Color(uiColor: .tertiaryLabel) }
            if selected { return Color(uiColor: .systemBackground) }
            return .primary
        }()
        Button(action: action) {
            VStack(spacing: 7) {
                circle(size: size, large: large, iconColor: iconColor)
                if showTitle {
                    Text(title)
                        .font(large ? .caption : .footnote.weight(.medium))
                        .foregroundStyle(isEnabled ? Color.primary : Color(uiColor: .tertiaryLabel))
                        .lineLimit(1)
                        .minimumScaleFactor(0.85)
                }
            }
            .frame(maxWidth: .infinity)
            .contentShape(Rectangle())
        }
        .buttonStyle(PhonePressStyle())
        .accessibilityLabel(title)
        .accessibilityAddTraits(selected ? .isSelected : [])
    }

    @ViewBuilder
    private func circle(size: CGFloat, large: Bool, iconColor: Color) -> some View {
        let glyph = Image(systemName: icon)
            .font(.system(size: color != nil ? (large ? 24 : 29) : (large ? 22 : 27), weight: .medium))
            .foregroundStyle(iconColor)
            .frame(width: size, height: size)

        if let color {
            glyph.background(color.opacity(isEnabled ? 1 : 0.45), in: Circle())
        } else if !isEnabled {
            glyph.background(Color(uiColor: .tertiarySystemFill), in: Circle())
        } else if selected {
            glyph.background(.primary, in: Circle())
        } else if #available(iOS 26, *) {
            glyph.glassEffect(.regular.interactive(), in: .circle)
        } else {
            glyph.background(Color(uiColor: .secondarySystemGroupedBackground), in: Circle())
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
