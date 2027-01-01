import SwiftUI

extension VerticalAlignment {
    private enum FirstLine: AlignmentID {
        static func defaultValue(in context: ViewDimensions) -> CGFloat { context[VerticalAlignment.center] }
    }
    /// The middle of a text's first line, for an icon beside text that goes on below it.
    static let firstLine = VerticalAlignment(FirstLine.self)
}

extension View {
    /// The text whose first line an icon beside it is centred on, however many lines follow.
    func marksFirstLine() -> some View {
        alignmentGuide(.firstLine) { text in
            (text.height - (text[.lastTextBaseline] - text[.firstTextBaseline])) / 2
        }
    }
}

/// An icon and its title. The system's own style centres the icons in a column
/// that is set apart from the text in the other rows; here they start with it.
/// Otherwise the same: large symbols, and a row no higher for its icon.
struct RowLabelStyle: LabelStyle {
    var spacing: CGFloat = 12

    func makeBody(configuration: Configuration) -> some View {
        HStack(alignment: .firstLine, spacing: spacing) {
            configuration.icon
                .imageScale(.large)
                .padding(.vertical, -4)
            configuration.title
                .marksFirstLine()
                .alignmentGuide(.listRowSeparatorLeading) { $0[.leading] }
        }
    }
}

/// A warning at the head of a form.
struct WarningLabel: View {
    /// The symbol's own empty side, so that it starts with the text below.
    @ScaledMetric(relativeTo: .body) private var symbolMargin = 1.3
    let text: String

    var body: some View {
        Label(text, systemImage: "exclamationmark.triangle.fill")
            .labelStyle(RowLabelStyle(spacing: 8))
            .foregroundStyle(Color.warningOrange)
            .padding(.leading, -symbolMargin)
    }
}
