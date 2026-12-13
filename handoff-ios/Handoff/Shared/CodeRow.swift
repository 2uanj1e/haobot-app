import HandoffKit
import SwiftUI

struct CodeRow: View {
    @Environment(\.dynamicTypeSize) private var typeSize
    var title: String? = nil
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
        VStack(alignment: .leading, spacing: 2) {
            if let title {
                Text(title)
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
    let copy: () -> Void

    var body: some View {
        Button("复制", action: copy)
            .font(.body)
            .buttonStyle(.bordered)
            .buttonBorderShape(.capsule)
            .tint(.accentColor)
    }
}
