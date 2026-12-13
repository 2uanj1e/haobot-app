import HandoffKit
import SwiftUI

struct DialPadView: View {
    @Environment(AppModel.self) private var model
    @Environment(\.dynamicTypeSize) private var typeSize
    @ScaledMetric(relativeTo: .largeTitle) private var displaySize: CGFloat = 44
    @AppStorage("lastCallCardID") private var lastID = ""
    @State private var selection: String?
    @State private var number = ""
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
                    CallScroll(alignment: .bottom) {
                        VStack(spacing: 0) {
                            display
                                .padding(.vertical, 8)
                                .frame(minHeight: spare - bottom)
                            PhoneKeys(pad: pad) { number.append($0) }
                        }
                    }
                    dialControls(pad)
                        .padding(.top, pad.rowGap)
                        .padding(.bottom, bottom)
                }
            }
        }
    }

    private var display: some View {
        VStack(spacing: 8) {
            if library.cards.count > 1 {
                Picker("SIM 卡", selection: Binding(get: { card?.id ?? "" }, set: { selection = $0 })) {
                    ForEach(library.cards) { Text($0.smsLabel).tag($0.id) }
                }
                .pickerStyle(.menu)
                .frame(minHeight: 44)
                .accessibilityIdentifier("dial.card")
                .accessibilityValue(card?.smsLabel ?? "")
            }
            Text(verbatim: number.isEmpty ? "输入号码" : number.hasPrefix("+") ? number : phoneText(number))
                .font(.system(size: min(displaySize, 48)).monospacedDigit())
                .foregroundStyle(number.isEmpty ? Color.secondary : Color.primary)
                .minimumScaleFactor(0.65)
                .fixedSize(horizontal: false, vertical: true)
                .accessibilityIdentifier("dial.number")
            if let issue = callIssue(card) {
                Text(issue).font(.callout).foregroundStyle(.secondary)
            } else if !number.isEmpty && smsRecipient(number) == nil {
                Text("拨号只能用数字").font(.callout).foregroundStyle(.secondary)
            }
        }
    }

    private func dialControls(_ pad: PhoneKeyLayout) -> some View {
        HStack(spacing: pad.columnGap) {
            Color.clear.frame(width: pad.diameter, height: 1)
            DialButton(title: "拨号", diameter: pad.diameter, enabled: canDial) {
                if let card { model.dial(number, cardID: card.id) }
            }
            .font(.system(size: pad.diameter * 0.4))
            Button {
                if !number.isEmpty { number.removeLast() }
            } label: {
                Image(systemName: "delete.left.fill")
                    .font(.system(size: pad.diameter * 0.34))
                    .frame(width: pad.diameter, height: pad.diameter)
                    .contentShape(Rectangle())
            }
            .buttonStyle(.plain)
            .accessibilityLabel("删除")
            .disabled(number.isEmpty)
        }
    }

    private var canDial: Bool { model.canDial && callIssue(card) == nil && smsRecipient(number) != nil }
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
    let press: (String) -> Void

    var body: some View {
        Grid(horizontalSpacing: pad.columnGap, verticalSpacing: pad.rowGap) {
            ForEach(0..<4) { row in
                GridRow {
                    ForEach(0..<3) { column in
                        let key = keys[row * 3 + column]
                        Button { press(key) } label: {
                            Text(verbatim: key)
                                .font(.system(size: min(digitSize, pad.diameter * 0.65)).monospacedDigit())
                                .lineLimit(1)
                                .minimumScaleFactor(0.7)
                                .frame(width: pad.diameter, height: pad.diameter)
                                .background(Color(uiColor: .tertiarySystemFill), in: Circle())
                                .contentShape(Rectangle())
                        }
                        .buttonStyle(.plain)
                        .accessibilityIdentifier("key." + key)
                    }
                }
            }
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
        if smsRecipient(call.number.filter { !"()".contains($0) }) != nil {
            let issue = callIssue(library.cards.first { $0.id == call.deviceId })
            VStack(spacing: 4) {
                DialButton(title: "回拨", diameter: 44, enabled: model.canDial && issue == nil) {
                    model.dial(call.number, cardID: call.deviceId)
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
