import HandoffKit
import SwiftUI

struct IncomingCallView: View {
    @Environment(AppModel.self) private var model
    @Environment(\.dynamicTypeSize) private var typeSize
    @State private var sending = false
    let center: CallCenter
    let cardID: String
    let call: LiveCall
    let aiAt: Date?
    let silent: Bool

    var body: some View {
        let large = typeSize.isAccessibilitySize
        VStack(spacing: 0) {
            CallMinimizeButton(title: "隐藏") {
                if center.isRinging(cardID, call) { model.callPage = nil }
            }
            .accessibilityIdentifier("incoming.hide")
            .disabled(sending)
            // Keep the scroll viewport and action hit targets disjoint.
            ScrollView {
                VStack(spacing: large ? 12 : 24) {
                    if silent {
                        Label("免打扰中，没有响铃", systemImage: "moon.fill")
                            .font(.subheadline)
                    }
                    CallIdentity(cardID: cardID, number: call.number, call: call, incoming: true)
                    CallTexts(call: call)
                    if let aiAt { assistantControls(aiAt).disabled(actionsDisabled) }
                    // The system's own ringtone is silenced with the side button.
                    if !silent && !model.systemRinging {
                        Button(center.ringerSilenced ? "恢复铃声" : "静音铃声",
                               systemImage: center.ringerSilenced ? "bell.fill" : "bell.slash.fill") {
                            if center.isRinging(cardID, call) { center.toggleRinger() }
                        }
                        .font(.subheadline)
                        .foregroundStyle(.primary)
                        .frame(minHeight: 44)
                        .accessibilityIdentifier("incoming.ringer")
                    }
                }
                .padding(.horizontal, 16)
                .padding(.top, 8)
                .padding(.bottom, 12)
                .frame(maxWidth: .infinity)
            }
            .accessibilityIdentifier("incoming.details")
            .frame(maxHeight: .infinity)
            .clipped()
            HStack(alignment: .top, spacing: 16) {
                CallButton(title: "拒接", icon: "phone.down.fill", color: .red,
                           detail: model.callRules?.rules?.decline == "assistant" ? "交给 AI" : nil) {
                    send { await model.decline(center) }
                }
                CallButton(title: "接听", icon: "phone.fill", color: .green) {
                    if isCurrent { model.answer(center) }
                }
            }
            .padding(.horizontal, 20)
            .padding(.vertical, large ? 8 : 24)
            .fixedSize(horizontal: false, vertical: true)
            .background(.thickMaterial, ignoresSafeAreaEdges: .bottom)
            .disabled(actionsDisabled)
        }
        .scrollBounceBehavior(.basedOnSize)
        .multilineTextAlignment(.center)
        .background {
            ZStack {
                LinearGradient(colors: [.indigo, .black, .teal], startPoint: .topLeading, endPoint: .bottomTrailing)
                Rectangle().fill(.thickMaterial)
            }
            .ignoresSafeArea()
        }
        .environment(\.colorScheme, .dark)
    }

    private var actionsDisabled: Bool { !model.freshStatus || model.isOffline || model.requestingCall || sending }

    private var isCurrent: Bool { model.freshStatus && center.isRinging(cardID, call) }

    private func send(_ action: @escaping @MainActor () async -> Void) {
        guard !sending else { return }
        sending = true
        Task {
            guard isCurrent else { sending = false; return }
            await action()
            sending = false
        }
    }

    private func assistantControls(_ date: Date) -> some View {
        let layout = typeSize.isAccessibilitySize ? AnyLayout(VStackLayout()) : AnyLayout(HStackLayout())
        return VStack(spacing: 10) {
            TimelineView(.periodic(from: .now, by: 1)) { clock in
                let left = max(0, Int(ceil(date.timeIntervalSince(clock.date))))
                Text("AI 将在 \(left) 秒后接")
                    .font(typeSize.isAccessibilitySize ? .footnote : .body)
                    .monospacedDigit()
                    .fixedSize(horizontal: false, vertical: true)
            }
            layout {
                Button("让 AI 现在接") { send { await center.assistantNow() } }
                Button("这次不用 AI") { send { await center.skipAssistant() } }
            }
            .lineLimit(nil)
            .fixedSize(horizontal: false, vertical: true)
            .buttonStyle(.bordered)
            .buttonBorderShape(.capsule)
            .font(typeSize.isAccessibilitySize ? .caption : .subheadline)
        }
    }
}

struct CallIdentity: View {
    @Environment(AppModel.self) private var model
    @Environment(\.dynamicTypeSize) private var typeSize
    let cardID: String
    let number: String
    let call: LiveCall?
    var incoming = false
    var compact = false

    var body: some View {
        let name = model.names.name(number, server: call?.name)
        let phone = phoneText(number)
        let large = typeSize.isAccessibilitySize
        VStack(spacing: large ? 3 : 8) {
            if !compact {
                AvatarView(name: name, path: call?.avatar, size: large ? 52 : 112)
                    .padding(.bottom, large ? 0 : 8)
            }
            Text(verbatim: name)
                .font(large ? .footnote.bold() : compact ? .title2.bold() : .largeTitle.weight(.semibold))
                .accessibilityAddTraits(.isHeader)
            if phoneText(name) != phone {
                Text(verbatim: phone).font(large ? .caption : .title3).foregroundStyle(.secondary)
            }
            if let tag = model.cardTag(for: cardID) {
                HStack(spacing: 5) {
                    if incoming { Text("打到").foregroundStyle(.secondary) }
                    CardName(tag: tag, dotSize: large ? 14 : 18)
                }
                .font(large ? .caption : .subheadline)
                .foregroundStyle(.secondary)
                .accessibilityElement(children: .ignore)
                .accessibilityLabel(Text(verbatim: incoming ? "打到 " + tag.label : tag.label))
                .accessibilityAddTraits(.isStaticText)
                .accessibilityIdentifier("call.card")
            }
        }
        .multilineTextAlignment(.center)
        .fixedSize(horizontal: false, vertical: true)
    }
}

struct CallButton: View {
    @Environment(\.dynamicTypeSize) private var typeSize
    let title: String
    let icon: String
    var color: Color?
    var selected = false
    var detail: String?
    let action: () -> Void

    var body: some View {
        Button(action: action) {
            VStack(spacing: 8) {
                Image(systemName: icon)
                    .resizable()
                    .scaledToFit()
                    .frame(width: 30, height: 30)
                    .foregroundStyle(color != nil || selected ? Color.white : .primary)
                    .frame(minWidth: 68, minHeight: 68)
                    .background(color ?? (selected ? .accentColor : Color(uiColor: .tertiarySystemFill)), in: Circle())
                Text(title).font(typeSize.isAccessibilitySize ? .caption.weight(.medium) : .subheadline.weight(.medium))
                    .lineLimit(nil)
                if let detail { Text(detail).font(.caption).foregroundStyle(.secondary) }
            }
            .multilineTextAlignment(.center)
            .fixedSize(horizontal: false, vertical: true)
            .frame(maxWidth: .infinity)
            .contentShape(Rectangle())
        }
        .buttonStyle(.plain)
        .accessibilityLabel(title)
        .accessibilityHint(detail ?? "")
        .accessibilityAddTraits(selected ? .isSelected : [])
    }
}
