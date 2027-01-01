import HandoffKit
import SwiftUI

struct CodeRow: View {
    @Environment(\.dynamicTypeSize) private var typeSize
    var title: String? = nil
    var time: String? = nil
    let code: String
    var open: (() -> Void)? = nil
    let copy: () -> Void

    var body: some View {
        let layout = typeSize.isAccessibilitySize
            ? AnyLayout(VStackLayout(alignment: .leading, spacing: 6))
            : AnyLayout(HStackLayout(spacing: 12))
        layout {
            if let open {
                Button(action: open) { label.contentShape(Rectangle()) }
                    .buttonStyle(.plain)
            } else {
                label
            }
            CopyCodeButton(copy: copy)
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
            Text(codeText(code))
                .font(.title.weight(.semibold))
                .monospacedDigit()
                .accessibilityLabel(Text(verbatim: code.filter { !$0.isWhitespace }))
                .speechSpellsOutCharacters()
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
