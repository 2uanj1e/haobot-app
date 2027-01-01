import HandoffKit
import SwiftUI

private extension VerticalAlignment {
    private enum Code: AlignmentID {
        static func defaultValue(in context: ViewDimensions) -> CGFloat { context[VerticalAlignment.center] }
    }
    /// The line of the code, which the button that copies it stands in.
    static let code = VerticalAlignment(Code.self)
}

struct CodeRow: View {
    @Environment(\.dynamicTypeSize) private var typeSize
    var title: String? = nil
    var time: String? = nil
    let code: String
    var open: (() -> Void)? = nil
    let copy: () -> Void

    var body: some View {
        if typeSize.isAccessibilitySize {
            VStack(alignment: .leading, spacing: 6) {
                row
                CopyCodeButton(copy: copy)
            }
        } else {
            row.overlay(alignment: Alignment(horizontal: .trailing, vertical: .code)) { CopyCodeButton(copy: copy) }
        }
    }

    @ViewBuilder private var row: some View {
        if let open {
            Button(action: open) { label.contentShape(Rectangle()) }
                .buttonStyle(.plain)
        } else {
            label
        }
    }

    private var label: some View {
        let large = typeSize.isAccessibilitySize
        let heading = large
            ? AnyLayout(VStackLayout(alignment: .leading, spacing: 2))
            : AnyLayout(HStackLayout(alignment: .firstTextBaseline))
        return VStack(alignment: .leading, spacing: 2) {
            if title != nil || time != nil {
                heading {
                    if let title {
                        Text(title)
                            .lineLimit(large ? nil : 1)
                            .frame(maxWidth: .infinity, alignment: .leading)
                    }
                    if let time { Text(time).fixedSize() }
                }
                .font(.subheadline)
                .foregroundStyle(.secondary)
            }
            HStack(spacing: 8) {
                Text(codeText(code))
                    .font(.title.weight(.semibold))
                    .monospacedDigit()
                    .lineLimit(large ? nil : 1)
                    .minimumScaleFactor(0.6)
                    .alignmentGuide(.code) { $0[VerticalAlignment.center] }
                    .accessibilityLabel(Text(verbatim: code.filter { !$0.isWhitespace }))
                    .speechSpellsOutCharacters()
                if !large {
                    // The room of the button that stands over this row.
                    Spacer(minLength: 0)
                    CopyCodeButton(copy: {}).hidden().frame(height: 0)
                }
            }
        }
        .frame(maxWidth: .infinity, alignment: .leading)
    }
}

struct CopyCodeButton: View {
    var title = "拷贝"
    let copy: () -> Void

    var body: some View {
        Button(title, action: copy)
            .font(.body)
            .buttonStyle(.bordered)
            .buttonBorderShape(.capsule)
            .tint(.accentColor)
    }
}
