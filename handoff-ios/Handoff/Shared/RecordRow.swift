import SwiftUI

/// A conversation or a call in its list. Both pages put the picture, the name and the time
/// in the same place and make every row as high as the next, so that only what the rows say
/// changes from one tab to the other.
struct RecordRow<Details: View>: View {
    @Environment(\.dynamicTypeSize) private var typeSize
    let name: String
    let avatar: String?
    let card: CardTag?
    let time: String
    var nameColor: Color = .primary
    var isUnread = false
    @ViewBuilder let details: Details

    var body: some View {
        let large = typeSize.isAccessibilitySize
        let header = large
            ? AnyLayout(VStackLayout(alignment: .leading, spacing: 3))
            : AnyLayout(HStackLayout(alignment: .firstTextBaseline, spacing: 6))
        HStack(alignment: large ? .firstLine : .center, spacing: 12) {
            AvatarView(name: name, path: avatar)
                .cardCorner(card)
                .overlay(alignment: .leading) {
                    if isUnread {
                        // In the page's margin: the picture starts where the title does.
                        Circle().fill(Color.accentColor).frame(width: 10, height: 10).offset(x: -13)
                    }
                }
            VStack(alignment: .leading, spacing: 2) {
                header {
                    Text(verbatim: name)
                        .font(.body.weight(.semibold))
                        .foregroundStyle(nameColor)
                        .lineLimit(large ? nil : 1)
                        .marksFirstLine()
                        .frame(maxWidth: .infinity, alignment: .leading)
                    Text(time)
                        .font(.subheadline)
                        .foregroundStyle(.secondary)
                        .fixedSize(horizontal: !large, vertical: true)
                }
                if large {
                    details
                } else {
                    // Two lines, whatever stands in them.
                    Text(verbatim: "字\n字")
                        .font(.subheadline)
                        .hidden()
                        .frame(maxWidth: .infinity, alignment: .leading)
                        .overlay(alignment: .topLeading) {
                            VStack(alignment: .leading, spacing: 2) { details }
                                .fixedSize(horizontal: false, vertical: true)
                        }
                }
            }
        }
    }
}

extension View {
    /// The system draws a line above the first row too, unless something stands over it in the list.
    func recordRowInsets(first: Bool) -> some View {
        listRowInsets(EdgeInsets(top: 10, leading: 16, bottom: 11, trailing: 16))
            .alignmentGuide(.listRowSeparatorLeading) { _ in 58 }
            .listRowSeparator(first ? .hidden : .automatic, edges: .top)
    }
}
