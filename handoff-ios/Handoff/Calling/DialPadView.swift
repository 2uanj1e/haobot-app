import HandoffKit
import SwiftUI
import AudioToolbox
import UIKit

// System DTMF tones used by the Phone app keypad (1200 is 0, 1210 *, 1211 #).
private let keyTone: [String: SystemSoundID] = [
    "0": 1200, "1": 1201, "2": 1202, "3": 1203, "4": 1204, "5": 1205,
    "6": 1206, "7": 1207, "8": 1208, "9": 1209, "*": 1210, "#": 1211,
]

private let keyLetters = [
    "2": "ABC", "3": "DEF", "4": "GHI", "5": "JKL", "6": "MNO", "7": "PQRS", "8": "TUV", "9": "WXYZ",
]

struct DialPadView: View {
    @Environment(AppModel.self) private var model
    @Environment(\.dynamicTypeSize) private var typeSize
    @ScaledMetric(relativeTo: .largeTitle) private var displaySize: CGFloat = 44
    @AppStorage("lastCallCardID") private var lastID = ""
    @AppStorage("lastDialedNumber") private var lastNumber = ""
    @State private var selection: String?
    @State private var number = ""
    /// Why the last paste or tap on the green key did nothing. Typing clears it.
    @State private var problem: String?
    @State private var directory = DialDirectory()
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
                let pad = PhoneKeyLayout(size: area.size, display: displayHeight)
                // Keep the picker, the number and who it is above the grid. The
                // controls stay fixed even when a small screen needs to scroll.
                let spare = max(0, area.size.height - 5 * pad.diameter - 4 * pad.rowGap)
                let bottom = max(0, min(60, spare - displayHeight))
                VStack(spacing: 0) {
                    CallScroll(alignment: .bottom, bounces: false) {
                        VStack(spacing: 0) {
                            display(pad)
                                .padding(.vertical, 8)
                                .frame(minHeight: spare - bottom)
                            PhoneKeys(pad: pad, tones: true, letters: true, longPressZero: {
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
        .onChange(of: number) { problem = nil }
        .task(id: Source(people: model.names.people, calls: library.calls)) {
            directory = await Self.directory(Source(people: model.names.people, calls: library.calls))
        }
    }

    private nonisolated struct Source: Equatable {
        let people: [NameBook.Person]
        let calls: [CallRecord]
    }

    @concurrent private static func directory(_ source: Source) async -> DialDirectory {
        DialDirectory(people: source.people, calls: source.calls)
    }

    private var matchHeight: CGFloat { typeSize.isAccessibilitySize ? 64 : 52 }

    /// The row for a match is always kept free: keys must not move under a typing finger.
    private var displayHeight: CGFloat {
        let picker: CGFloat = library.cards.count > 1 ? (typeSize.isAccessibilitySize ? 86 : 52) : 0
        return picker + 82 + matchHeight
    }

    private func display(_ pad: PhoneKeyLayout) -> some View {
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
            Text(verbatim: number.isEmpty ? "输入号码" : groupedNumber)
                .font(.system(size: min(displaySize, 48)).monospacedDigit())
                .foregroundStyle(number.isEmpty ? Color.secondary : Color.primary)
                // On one line, or a long number would push the keys down. As in the
                // Phone app it shrinks first and then loses its beginning.
                .lineLimit(1)
                .minimumScaleFactor(0.55)
                .truncationMode(.head)
                .frame(width: pad.width) // in line with the outer keys, like the match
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
            ZStack { // which takes its height with nothing in it, too
                if let warning {
                    Text(warning)
                        .font(.callout)
                        .foregroundStyle(.secondary)
                        .multilineTextAlignment(.center)
                        .lineLimit(2)
                        .minimumScaleFactor(0.7)
                        .dynamicTypeSize(...DynamicTypeSize.xxLarge)
                } else {
                    DialMatches(matches: directory.matches(number)) { number = $0.number }
                }
            }
            .frame(width: pad.width, height: matchHeight)
        }
    }

    /// phoneText groups a number but leaves out its +86.
    private var groupedNumber: String {
        let grouped = phoneText(number)
        guard number.hasPrefix("+") else { return grouped }
        return number.hasPrefix("+86") && number.count > 3 && grouped != number ? "+86 " + grouped : number
    }

    private var hasSymbols: Bool { number.contains("*") || number.contains("#") }

    private var warning: String? {
        if let issue = library.callIssue(cardID: card?.id) { return issue }
        if let problem { return problem }
        if hasSymbols { return "带 * 或 # 的号码打不了" }
        if number.count(where: \.isNumber) > 20 { return "号码太长，最多 20 位" }
        return nil
    }

    private var canRedial: Bool {
        guard model.canDial, library.callIssue(cardID: card?.id) == nil, let to = dialNumber(from: number) else { return false }
        return to.count(where: \.isNumber) >= 5
    }

    private func dialControls(_ pad: PhoneKeyLayout) -> some View {
        HStack(spacing: pad.columnGap) {
            Button {
                dial(redial: true)
            } label: {
                // The arrow stands in line with the other two keys, its name hangs below.
                Image(systemName: "arrow.clockwise")
                    .font(.title3.weight(.semibold))
                    .overlay(alignment: .bottom) {
                        Text("自动重拨")
                            .font(.footnote.weight(.medium))
                            .fixedSize()
                            .alignmentGuide(.bottom) { $0[.top] - 4 }
                    }
                    .dynamicTypeSize(...DynamicTypeSize.xxLarge)
                    .frame(width: pad.diameter, height: pad.diameter)
                    .contentShape(Rectangle())
            }
            .accessibilityLabel("自动重拨")
            .accessibilityHint("立即拨号，未接通时自动再拨，直到接通或手动停止。")
            .disabled(!canRedial)
            // With no number a tap only fills in the last one, which needs no card.
            DialButton(title: "拨号", diameter: pad.diameter,
                       enabled: number.isEmpty || (model.canDial && library.callIssue(cardID: card?.id) == nil)) { dial() }
                .font(.system(size: pad.diameter * 0.4))
            DeleteKey(number: $number, diameter: pad.diameter)
        }
    }

    private func pasteNumber() {
        guard let text = UIPasteboard.general.string, let pasted = pastedNumber(in: text) else {
            problem = "没找到能拨的号码"
            return
        }
        problem = nil
        number = pasted
    }

    private func dial(redial: Bool = false) {
        if number.isEmpty {
            number = lastDialedNumber(in: library.calls, fallback: lastNumber) ?? ""
            return
        }
        guard model.canDial, let card, library.callIssue(cardID: card.id) == nil else { return }
        guard let destination = dialNumber(from: number) else {
            if !hasSymbols, number.count(where: \.isNumber) < 3 { problem = "号码至少 3 位" }
            return
        }
        model.dial(destination, cardID: card.id, redial: redial)
    }
}

/// Who the typed keys may mean, best first. A tap puts the number on the dial pad.
private struct DialMatches: View {
    let matches: [DialDirectory.Match]
    let pick: (DialDirectory.Match) -> Void

    var body: some View {
        if let best = matches.first {
            HStack(spacing: 0) {
                Button { pick(best) } label: { row(best) }
                    .buttonStyle(.plain)
                    .accessibilityLabel(Text(verbatim: [best.name, phoneText(best.number), reason(best)].joined(separator: "，")))
                    .accessibilityHint("填入这个号码")
                    .accessibilityIdentifier("dial.match")
                if matches.count > 1 {
                    Menu {
                        ForEach(matches.dropFirst()) { match in
                            Button { pick(match) } label: {
                                Text(verbatim: match.name)
                                Text(verbatim: phoneText(match.number))
                            }
                        }
                    } label: {
                        Image(systemName: "chevron.down")
                            .font(.footnote.weight(.semibold))
                            .foregroundStyle(.secondary)
                            .frame(width: 44, height: 44)
                            .contentShape(Rectangle())
                    }
                    .accessibilityLabel("其他匹配的联系人")
                    .accessibilityIdentifier("dial.matches")
                }
            }
            .padding(.leading, 8)
            .padding(.trailing, matches.count > 1 ? 2 : 14)
            .padding(.vertical, 4)
            .background(Color(uiColor: .secondarySystemGroupedBackground), in: Capsule())
            .dynamicTypeSize(...DynamicTypeSize.xxLarge)
        }
    }

    /// The name and number come first: what matched is shortened, then left out, to fit them.
    private func row(_ match: DialDirectory.Match) -> some View {
        ViewThatFits(in: .horizontal) {
            row(match, tag: reason(match))
            row(match, tag: String(reason(match).prefix { $0 != " " }))
            row(match, tag: nil)
        }
        .contentShape(Rectangle())
    }

    private func row(_ match: DialDirectory.Match, tag: String?) -> some View {
        HStack(spacing: 10) {
            AvatarView(name: match.name, path: match.avatar, size: 34)
            VStack(alignment: .leading, spacing: 0) {
                Text(verbatim: match.name)
                    .font(.body.weight(.semibold))
                Text(verbatim: phoneText(match.number))
                    .font(.footnote.monospacedDigit())
                    .foregroundStyle(.secondary)
            }
            .lineLimit(1)
            .frame(maxWidth: .infinity, alignment: .leading)
            if let tag {
                Text(verbatim: tag)
                    .font(.caption.weight(.medium))
                    .foregroundStyle(.secondary)
                    .lineLimit(1)
                    .padding(.horizontal, 8)
                    .padding(.vertical, 3)
                    .background(Color(uiColor: .tertiarySystemFill), in: Capsule())
            }
        }
    }

    private func reason(_ match: DialDirectory.Match) -> String {
        switch match.reason {
        case .number: "号码"
        case .pinyin(let letters): "拼音 " + letters
        case .initials(let letters): "首字母 " + letters
        case .letters(let letters): "名字 " + letters
        }
    }
}

private struct NumberEditMenu: UIViewRepresentable {
    let copyNumber: (() -> Void)?
    let pasteNumber: () -> Void

    func makeUIView(context: Context) -> MenuView { MenuView() }

    func updateUIView(_ view: MenuView, context: Context) {
        view.copyNumber = copyNumber
        view.pasteNumber = pasteNumber
    }

    /// Shows the system's own Copy and Paste. After its Paste iOS does not ask
    /// whether the app may read what another app copied; after a button of ours it does.
    final class MenuView: UIView, UIEditMenuInteractionDelegate {
        var copyNumber: (() -> Void)?
        var pasteNumber: () -> Void = {}
        private lazy var interaction = UIEditMenuInteraction(delegate: self)

        init() {
            super.init(frame: .zero)
            addInteraction(interaction)
            addGestureRecognizer(UILongPressGestureRecognizer(target: self, action: #selector(showMenu)))
        }

        required init?(coder: NSCoder) { fatalError("init(coder:) is not used") }

        override var canBecomeFirstResponder: Bool { true }

        override func canPerformAction(_ action: Selector, withSender sender: Any?) -> Bool {
            switch action {
            case #selector(copy(_:)): copyNumber != nil
            case #selector(paste(_:)): UIPasteboard.general.hasStrings
            default: false
            }
        }

        override func copy(_ sender: Any?) { copyNumber?() }
        override func paste(_ sender: Any?) { pasteNumber() }

        @objc private func showMenu(_ gesture: UILongPressGestureRecognizer) {
            guard gesture.state == .began, copyNumber != nil || UIPasteboard.general.hasStrings else { return }
            becomeFirstResponder()
            let point = CGPoint(x: bounds.midX, y: bounds.minY)
            interaction.presentEditMenu(with: UIEditMenuConfiguration(identifier: nil, sourcePoint: point))
        }

        func editMenuInteraction(_ interaction: UIEditMenuInteraction, menuFor configuration: UIEditMenuConfiguration,
                                 suggestedActions: [UIMenuElement]) -> UIMenu? {
            UIMenu(children: suggestedActions)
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
    var width: CGFloat { 3 * diameter + 2 * columnGap }

    /// `display` is the height that the dial pad's number and match take over the keys.
    init(size: CGSize, accessibility: Bool = false, inCall: Bool = false, display: CGFloat = 0) {
        let rows: CGFloat = inCall ? 4 : 5
        let reserve: CGFloat = inCall ? (accessibility ? 270 : 180) : display + 24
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
    /// To spell a name with. In a call the keys only send tones.
    var letters = false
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
        let size = min(digitSize, pad.diameter * 0.65)
        // The font draws its star high, as if after a word.
        let shift = key == "*" ? size * 0.18 : letters && key != "#" ? pad.diameter * -0.07 : 0
        let digit = Text(verbatim: key)
            .font(.system(size: size).monospacedDigit())
            .lineLimit(1)
            .minimumScaleFactor(0.7)
            .offset(y: shift)
            .frame(width: pad.diameter, height: pad.diameter)
            .overlay(alignment: .bottom) {
                if letters, let text = keyLetters[key] {
                    Text(verbatim: text)
                        .font(.system(size: pad.diameter * 0.13, weight: .semibold))
                        .tracking(1.5)
                        .padding(.bottom, pad.diameter * 0.12)
                        .accessibilityHidden(true)
                }
            }
            .background(Color(uiColor: .tertiarySystemFill), in: Circle())
            .contentShape(Rectangle())
        if key == "0", let longPressZero {
            digit
                .overlay(alignment: .bottom) {
                    Text("+")
                        .font(.system(size: pad.diameter * 0.22, weight: .medium))
                        .padding(.bottom, pad.diameter * 0.088) // level with the letters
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

extension Library {
    func callIssue(cardID: String?) -> String? {
        guard let card = cards.first(where: { $0.id == cardID }) else { return "没找到 SIM 卡" }
        return card.callIssue(named: cards.count > 1)
    }
}

struct CallbackButton: View {
    @Environment(AppModel.self) private var model
    let call: CallRecord
    let library: Library

    var body: some View {
        if let number = dialNumber(from: call.number) {
            let issue = library.callIssue(cardID: call.deviceId)
            DialButton(title: "回拨", diameter: 44, enabled: model.canDial && issue == nil) {
                model.dial(number, cardID: call.deviceId)
            }
            .font(.body)
            .dynamicTypeSize(...DynamicTypeSize.accessibility1) // the circle does not grow
            .accessibilityHint(issue ?? "")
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
