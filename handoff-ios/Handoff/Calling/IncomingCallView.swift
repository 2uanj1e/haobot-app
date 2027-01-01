import HandoffKit
import SwiftUI

struct IncomingCallView: View {
    @Environment(AppModel.self) private var model
    @Environment(\.dynamicTypeSize) private var typeSize
    /// A little more than either of the two choices about the AI needs, so they are equally wide.
    @ScaledMetric(relativeTo: .subheadline) private var choiceWidth = 84.0
    @State private var sending = false
    @State private var decliningOther = false
    let center: CallCenter
    let cardID: String
    let call: LiveCall
    let aiAt: Date?
    let silent: Bool

    var body: some View {
        let large = typeSize.isAccessibilitySize
        VStack(spacing: 0) {
            CallMinimizeButton(title: "收起") {
                if center.isRinging(cardID, call) { model.callPage = nil }
            }
            .accessibilityIdentifier("incoming.hide")
            .disabled(sending)
            // Keep the scroll viewport and action hit targets disjoint.
            ScrollView {
                VStack(spacing: large ? 12 : 24) {
                    // A call that the AI takes at once does not ring either.
                    if silent, model.callRules?.rules?.isQuiet(.now) == true {
                        Label("免打扰中，没有响铃", systemImage: "moon.fill")
                            .font(.subheadline)
                    }
                    CallIdentity(cardID: cardID, number: call.number, call: call, incoming: true)
                    CallTexts(call: call)
                    if let waiting = center.waitingCall { otherCaller(waiting) }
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
                PhoneControlButton(title: "拒接", icon: "phone.down.fill", color: Color(.systemRed),
                                   detail: model.declineGoesToAssistant ? "交给 AI" : nil) {
                    send { await model.decline(center) }
                }
                PhoneControlButton(title: "接听", icon: "phone.fill", color: Color(.systemGreen)) {
                    if isCurrent { model.answer(center) }
                }
            }
            .padding(.horizontal, 20)
            .padding(.vertical, large ? 8 : 24)
            .fixedSize(horizontal: false, vertical: true)
            .disabled(actionsDisabled)
        }
        .scrollBounceBehavior(.basedOnSize)
        .multilineTextAlignment(.center)
        .background(Color(uiColor: .systemGroupedBackground).ignoresSafeArea())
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

    /// Somebody else rings, too. The page is of the first call; the other one is
    /// asked about once that is answered.
    private func otherCaller(_ waiting: CallCenter.WaitingCall) -> some View {
        let layout = typeSize.isAccessibilitySize ? AnyLayout(VStackLayout()) : AnyLayout(HStackLayout(spacing: 12))
        let name = model.names.name(waiting.call.number, server: waiting.call.name)
        let card = model.callCardName(waiting.cardID).map { " · " + $0 } ?? ""
        return layout {
            Text(verbatim: "还有一通来电 · " + name + card)
                .fixedSize(horizontal: false, vertical: true)
                .accessibilityIdentifier("incoming.other")
            Button(model.declineGoesToAssistant(waiting) ? "拒接，交给 AI" : "拒接") {
                decliningOther = true
                Task {
                    await model.declineWaiting(center)
                    decliningOther = false
                }
            }
            .buttonStyle(.bordered)
            .buttonBorderShape(.capsule)
            .tint(.red)
            .accessibilityLabel(Text(verbatim: "拒接 " + name))
            .accessibilityHint(model.declineGoesToAssistant(waiting) ? "交给 AI" : "")
            .disabled(actionsDisabled || decliningOther)
        }
        .font(.subheadline)
    }

    private func assistantControls(_ date: Date) -> some View {
        let layout = typeSize.isAccessibilitySize ? AnyLayout(VStackLayout()) : AnyLayout(HStackLayout())
        let choice = min(choiceWidth, typeSize.isAccessibilitySize ? 240 : 100) // both must fit on a narrow screen
        return VStack(spacing: 10) {
            TimelineView(.periodic(from: .now, by: 1)) { clock in
                let left = max(0, Int(ceil(date.timeIntervalSince(clock.date))))
                Text(left == 0 ? "AI 正在接…" : "\(left) 秒后 AI 接")
                    .font(typeSize.isAccessibilitySize ? .footnote : .body)
                    .monospacedDigit()
                    .fixedSize(horizontal: false, vertical: true)
            }
            layout {
                // Declining does the same then.
                if !model.declineGoesToAssistant {
                    Button { send { await center.assistantNow() } } label: { Text("让 AI 现在接").frame(minWidth: choice) }
                }
                Button { send { await center.skipAssistant() } } label: { Text("这次不用 AI").frame(minWidth: choice) }
            }
            .lineLimit(nil)
            .fixedSize(horizontal: false, vertical: true)
            .buttonStyle(.bordered)
            .buttonBorderShape(.capsule)
            .controlSize(.large)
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
