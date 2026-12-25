import HandoffKit
import SwiftUI
import AudioToolbox
import UIKit

// System DTMF tones used by the Phone app keypad (1200 is 0, 1210 *, 1211 #).
private let keyTone: [String: SystemSoundID] = [
    "0": 1200, "1": 1201, "2": 1202, "3": 1203, "4": 1204, "5": 1205,
    "6": 1206, "7": 1207, "8": 1208, "9": 1209, "*": 1210, "#": 1211,
]

struct DialPadView: View {
    @Environment(AppModel.self) private var model
    @Environment(\.dynamicTypeSize) private var typeSize
    @ScaledMetric(relativeTo: .largeTitle) private var displaySize: CGFloat = 44
    @AppStorage(QueuePreferences.enabled) private var localHints = true
    @AppStorage(QueuePreferences.voicemail) private var checkVoicemail = true
    @AppStorage("lastCallCardID") private var lastID = ""
    @AppStorage("lastDialedNumber") private var lastNumber = ""
    @State private var selection: String?
    @State private var number = ""
    @State private var invalidPaste = false
    let library: Library

    init(library: Library, number: String, cardID: String?) {
        self.library = library
        _number = State(initialValue: number)
        _selection = State(initialValue: cardID)
    }

    private var card: Card? {
        library.cards.first { $0.id == (selection ?? lastID) } ?? library.cards.first
    }

    var body: some View {
        CallSheet {
            GeometryReader { area in
                let pad = PhoneKeyLayout(size: area.size, accessibility: typeSize.isAccessibilitySize)
                // Keep the number and picker above the grid. The controls
                // stay fixed even when a long number or warning needs to scroll.
                let spare = max(0, area.size.height - 5 * pad.diameter - 4 * pad.rowGap)
                let bottom = min(60, spare / 4)
                VStack(spacing: 0) {
                    CallScroll(alignment: .bottom, bounces: false) {
                        VStack(spacing: 0) {
                            display
                                .padding(.vertical, 8)
                                .frame(minHeight: spare - bottom)
                            PhoneKeys(pad: pad, tones: true, longPressZero: {
                                UIImpactFeedbackGenerator(style: .light).impactOccurred()
                                number.append(number.isEmpty ? "+" : "0")
                            }) { number.append($0) }
                        }
                    }
                    dialControls(pad)
                        .padding(.top, pad.rowGap)
                        .padding(.bottom, bottom)
                }
            }
        }
        .onChange(of: number) { invalidPaste = false }
    }

    private var display: some View {
        VStack(spacing: 8) {
            if library.cards.count > 1 {
                Picker("SIM 卡", selection: Binding(get: { card?.id ?? "" }, set: { selection = $0 })) {
                    ForEach(library.cards) { Text($0.smsLabel).tag($0.id) }
                }
                .pickerStyle(.menu)
                .tint(card.flatMap { library.cardTag(for: $0.id) }.map { Color.card($0.slot) })
                .frame(minHeight: 44)
                .accessibilityIdentifier("dial.card")
                .accessibilityValue(card?.smsLabel ?? "")
            }
            Text(verbatim: number.isEmpty ? "输入号码" : number.hasPrefix("+") ? number : phoneText(number))
                .font(.system(size: min(displaySize, 48)).monospacedDigit())
                .foregroundStyle(number.isEmpty ? Color.secondary : Color.primary)
                .minimumScaleFactor(0.65)
                .fixedSize(horizontal: false, vertical: true)
                .frame(maxWidth: .infinity)
                .overlay {
                    NumberEditMenu(copyNumber: number.isEmpty ? nil : { model.copy(number) },
                                   pasteNumber: pasteNumber)
                        .accessibilityHidden(true)
                }
                .accessibilityIdentifier("dial.number")
                .accessibilityActions {
                    if !number.isEmpty { Button("拷贝") { model.copy(number) } }
                    if UIPasteboard.general.hasStrings { Button("粘贴", action: pasteNumber) }
                }
            if let issue = callIssue(card) {
                Text(issue).font(.callout).foregroundStyle(.secondary)
            } else if invalidPaste {
                Text("粘贴的号码格式不正确").font(.callout).foregroundStyle(.secondary)
            } else if number.contains("*") || number.contains("#") || number.count(where: \.isNumber) > 20 {
                Text("请输入 3 到 20 位数字，国际号码以 + 开头").font(.callout).foregroundStyle(.secondary)
            } else if canRedial {
                Group {
                    if #available(iOS 26, *), localHints && checkVoicemail {
                        Text("未接通或识别到语音信箱时继续重拨")
                    } else {
                        Text("自动重拨会一直拨到接通或手动停止")
                    }
                }
                .font(.footnote).foregroundStyle(.secondary)
            }
        }
    }

    private var canRedial: Bool {
        guard model.canDial, callIssue(card) == nil, let to = dialNumber(from: number) else { return false }
        return to.count(where: \.isNumber) >= 5
    }

    private func dialControls(_ pad: PhoneKeyLayout) -> some View {
        HStack(spacing: pad.columnGap) {
            Button {
                dial(redial: true)
            } label: {
                VStack(spacing: 4) {
                    Image(systemName: "arrow.clockwise").font(.title3.weight(.semibold))
                    Text("自动重拨").font(.footnote.weight(.medium)).lineLimit(1).minimumScaleFactor(0.7)
                }
                .dynamicTypeSize(...DynamicTypeSize.xxLarge)
                .frame(width: pad.diameter, height: pad.diameter)
                .contentShape(Rectangle())
            }
            .accessibilityLabel("自动重拨")
            .accessibilityHint("立即拨号，未接通时自动再拨，直到接通或手动停止。")
            .disabled(!canRedial)
            DialButton(title: "拨号", diameter: pad.diameter, enabled: true) { dial() }
                .font(.system(size: pad.diameter * 0.4))
            DeleteKey(number: $number, diameter: pad.diameter)
        }
    }

    private func pasteNumber() {
        guard let text = UIPasteboard.general.string, let pasted = dialNumber(from: text) else {
            invalidPaste = true
            return
        }
        invalidPaste = false
        number = pasted
    }

    private func dial(redial: Bool = false) {
        if number.isEmpty {
            number = lastDialedNumber(in: library.calls, fallback: lastNumber) ?? ""
            return
        }
        guard model.canDial, let card, callIssue(card) == nil,
              let destination = dialNumber(from: number) else { return }
        model.dial(destination, cardID: card.id, redial: redial)
    }
}

private struct NumberEditMenu: UIViewRepresentable {
    let copyNumber: (() -> Void)?
    let pasteNumber: () -> Void

    func makeCoordinator() -> Coordinator { Coordinator(self) }

    func makeUIView(context: Context) -> UIView {
        let view = UIView()
        let coordinator = context.coordinator
        view.addInteraction(coordinator.interaction)
        view.addGestureRecognizer(UILongPressGestureRecognizer(target: coordinator, action: #selector(Coordinator.showMenu)))
        return view
    }

    func updateUIView(_ view: UIView, context: Context) {
        context.coordinator.menu = self
    }

    final class Coordinator: NSObject, UIEditMenuInteractionDelegate {
        var menu: NumberEditMenu
        lazy var interaction = UIEditMenuInteraction(delegate: self)

        init(_ menu: NumberEditMenu) { self.menu = menu }

        @objc func showMenu(_ gesture: UILongPressGestureRecognizer) {
            guard gesture.state == .began, let view = gesture.view,
                  menu.copyNumber != nil || UIPasteboard.general.hasStrings else { return }
            let point = CGPoint(x: view.bounds.midX, y: view.bounds.minY)
            interaction.presentEditMenu(with: UIEditMenuConfiguration(identifier: nil, sourcePoint: point))
        }

        func editMenuInteraction(_ interaction: UIEditMenuInteraction, menuFor configuration: UIEditMenuConfiguration,
                                 suggestedActions: [UIMenuElement]) -> UIMenu? {
            var actions: [UIAction] = []
            if let copy = menu.copyNumber {
                actions.append(UIAction(title: "拷贝") { _ in copy() })
            }
            if UIPasteboard.general.hasStrings {
                actions.append(UIAction(title: "粘贴") { [menu] _ in menu.pasteNumber() })
            }
            return UIMenu(children: actions)
        }
    }
}

private struct DeleteKey: View {
    @Binding var number: String
    let diameter: CGFloat
    @GestureState private var isPressed = false
    @State private var repeatTask: Task<Void, Never>?

    var body: some View {
        Image(systemName: "delete.left.fill")
            .font(.system(size: diameter * 0.34))
            .frame(width: diameter, height: diameter)
            .contentShape(Rectangle())
            .opacity(number.isEmpty || isPressed ? 0.4 : 1)
            .gesture(DragGesture(minimumDistance: 0)
                .updating($isPressed) { _, pressed, _ in pressed = true }
                .onChanged { _ in startDeleting() }
                .onEnded { _ in stopDeleting() })
            // GestureState also resets when the system cancels the touch.
            .onChange(of: isPressed) { if !isPressed { stopDeleting() } }
            .onDisappear { stopDeleting() }
            .accessibilityLabel("删除")
            .accessibilityRemoveTraits(.isImage)
            .accessibilityAddTraits(.isButton)
            .accessibilityAction { deleteOne() }
            .accessibilityAction(named: "全部删除") {
                stopDeleting()
                number.removeAll()
            }
            .disabled(number.isEmpty)
    }

    private func deleteOne(haptic: Bool = true) {
        guard !number.isEmpty else { return }
        number.removeLast()
        if number.isEmpty { stopDeleting() }
        if haptic { UIImpactFeedbackGenerator(style: .light).impactOccurred() }
    }

    private func startDeleting() {
        guard repeatTask == nil, !number.isEmpty else { return }
        deleteOne()
        guard !number.isEmpty else { return }
        let accelerateAt = ContinuousClock.now + .milliseconds(1000)
        repeatTask = Task { @MainActor in
            var delay: Duration = .milliseconds(350)
            while !number.isEmpty {
                do { try await Task.sleep(for: delay) } catch { return }
                guard !Task.isCancelled else { return }
                deleteOne(haptic: false)
                delay = ContinuousClock.now >= accelerateAt ? .milliseconds(35) : .milliseconds(70)
            }
        }
    }

    private func stopDeleting() {
        repeatTask?.cancel()
        repeatTask = nil
    }
}

// The available height already excludes the sheet handle and, in a call,
// the fixed hang-up row. Tighten row spacing before shrinking the keys.
struct PhoneKeyLayout {
    let diameter: CGFloat
    let columnGap: CGFloat
    let rowGap: CGFloat

    init(size: CGSize, accessibility: Bool, inCall: Bool = false) {
        let rows: CGFloat = inCall ? 4 : 5
        let reserve: CGFloat = inCall ? (accessibility ? 270 : 180) : (accessibility ? 184 : 152)
        let budget = size.height - reserve
        let widthLimit = min(90, (size.width * 0.205).rounded())
        diameter = max(44, min(widthLimit, floor((budget - (rows - 1) * 8) / rows)))
        columnGap = min(34, (size.width * 0.075).rounded())
        rowGap = max(8, min(28, floor((budget - rows * diameter) / (rows - 1))))
    }
}

struct PhoneKeys: View {
    @ScaledMetric(relativeTo: .largeTitle) private var digitSize: CGFloat = 36
    let pad: PhoneKeyLayout
    private let keys = ["1","2","3","4","5","6","7","8","9","*","0","#"]
    // The dial pad plays the Phone app's key tones; the in-call keypad stays
    // silent so system sounds never compete with the voice engine.
    var tones = false
    var longPressZero: (() -> Void)?
    let press: (String) -> Void

    private func tap(_ key: String) {
        if tones, let id = keyTone[key] { AudioServicesPlaySystemSound(id) }
        press(key)
    }

    var body: some View {
        Grid(horizontalSpacing: pad.columnGap, verticalSpacing: pad.rowGap) {
            ForEach(0..<4) { row in
                GridRow {
                    ForEach(0..<3) { column in
                        let key = keys[row * 3 + column]
                        phoneKey(key)
                            .accessibilityIdentifier("key." + key)
                    }
                }
            }
        }
    }

    @ViewBuilder private func phoneKey(_ key: String) -> some View {
        let digit = Text(verbatim: key)
            .font(.system(size: min(digitSize, pad.diameter * 0.65)).monospacedDigit())
            .lineLimit(1)
            .minimumScaleFactor(0.7)
            .frame(width: pad.diameter, height: pad.diameter)
            .background(Color(uiColor: .tertiarySystemFill), in: Circle())
            .contentShape(Rectangle())
        if key == "0", let longPressZero {
            digit
                .overlay(alignment: .bottom) {
                    Text("+")
                        .font(.system(size: pad.diameter * 0.22, weight: .medium))
                        .padding(.bottom, pad.diameter * 0.04)
                }
                .gesture(LongPressGesture().exclusively(before: TapGesture()).onEnded { gesture in
                    switch gesture {
                    case .first: longPressZero()
                    case .second: tap(key)
                    }
                })
                .accessibilityRepresentation {
                    Button("0") { tap(key) }
                        .accessibilityHint("长按输入加号")
                        .accessibilityAction(named: "长按 0", longPressZero)
                }
        } else {
            Button { tap(key) } label: { digit }
                .buttonStyle(.plain)
        }
    }
}

private func callIssue(_ card: Card?) -> String? {
    guard let card else { return "没找到 SIM 卡" }
    return card.state.tone == .good ? nil : card.state.label
}

struct CallbackButton: View {
    @Environment(AppModel.self) private var model
    let call: CallRecord
    let library: Library

    var body: some View {
        if let number = dialNumber(from: call.number) {
            let issue = callIssue(library.cards.first { $0.id == call.deviceId })
            VStack(spacing: 4) {
                DialButton(title: "回拨", diameter: 44, enabled: model.canDial && issue == nil) {
                    model.dial(number, cardID: call.deviceId)
                }
                .font(.body)
                if let issue {
                    Text(issue).font(.caption).foregroundStyle(.secondary)
                }
            }
        }
    }
}

private struct DialButton: View {
    let title: String
    let diameter: CGFloat
    let enabled: Bool
    let action: () -> Void

    var body: some View {
        Button(action: action) {
            Image(systemName: "phone.fill")
                .foregroundStyle(.white)
                .frame(minWidth: diameter, minHeight: diameter)
                .background(enabled ? Color.green : Color.gray, in: Circle())
                .contentShape(Rectangle())
        }
        .buttonStyle(.plain)
        .accessibilityLabel(title)
        .disabled(!enabled)
    }
}
