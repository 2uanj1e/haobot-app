import HandoffKit
import SwiftUI

/// Which card a message or call belongs to. Cards are numbered 1, 2, … in the gateway's
/// order, which follows when each card was first seen, so a card keeps its number and colour.
struct CardTag: Equatable {
    let label: String
    let slot: Int

    var number: Int { slot + 1 }
    var spoken: String { "卡 \(number)：\(label)" }
}

extension Library {
    /// With two or more cards every record names its card. One card needs no tag.
    func cardTag(for cardID: String) -> CardTag? {
        guard cards.count >= 2, let slot = cards.firstIndex(where: { $0.id == cardID }) else { return nil }
        return CardTag(label: cards[slot].smsLabel, slot: slot)
    }

    var cardTags: [CardTag] {
        guard cards.count >= 2 else { return [] }
        return cards.enumerated().map { CardTag(label: $1.smsLabel, slot: $0) }
    }
}

extension AppModel {
    func cardTag(for cardID: String) -> CardTag? { session.library?.cardTag(for: cardID) }
}

extension Color {
    static let warningOrange = Color(uiColor: UIColor { traits in
        traits.userInterfaceStyle == .dark ? .systemOrange : UIColor(red: 181 / 255, green: 83 / 255, blue: 0, alpha: 1)
    })

    /// Each card keeps one colour everywhere. White digits stay readable on every one of them,
    /// and none is red, green or the accent blue, which already mean missed, call and unread.
    static func card(_ slot: Int) -> Color {
        let colors: [UIColor] = [
            UIColor { $0.userInterfaceStyle == .dark
                ? UIColor(red: 94 / 255, green: 92 / 255, blue: 230 / 255, alpha: 1)
                : UIColor(red: 88 / 255, green: 86 / 255, blue: 214 / 255, alpha: 1) },
            UIColor(red: 199 / 255, green: 83 / 255, blue: 0, alpha: 1),
            UIColor(red: 10 / 255, green: 124 / 255, blue: 134 / 255, alpha: 1),
            UIColor(red: 194 / 255, green: 24 / 255, blue: 91 / 255, alpha: 1),
        ]
        return Color(uiColor: colors[slot % colors.count])
    }
}

extension CardState.Tone {
    /// For the words that say how the card is.
    var color: Color {
        switch self {
        case .warning: .warningOrange
        case .bad: .red
        case .off: .secondary
        case .good: .green
        }
    }
}

/// The card's number on a coloured disc.
struct CardDot: View {
    let tag: CardTag
    var size: CGFloat = 18

    var body: some View {
        Circle()
            .fill(Color.card(tag.slot))
            .frame(width: size, height: size)
            // Over the disc, so that the line it stands in takes its baseline from the text beside it.
            .overlay {
                Text(verbatim: "\(tag.number)")
                    .font(.system(size: size * 0.64, weight: .bold).monospacedDigit())
                    .minimumScaleFactor(0.5)
                    .foregroundStyle(.white)
            }
            .accessibilityHidden(true)
    }
}

extension View {
    /// Puts the card's number on the avatar's lower trailing edge, ringed in the page colour.
    func cardCorner(_ tag: CardTag?) -> some View {
        overlay(alignment: .bottomTrailing) {
            if let tag {
                CardDot(tag: tag)
                    .padding(2)
                    .background(Color(uiColor: .systemBackground), in: Circle())
                    .offset(x: 4, y: 4)
            }
        }
    }
}

/// The card's number and its name, as the legend and the detail pages show it.
struct CardName: View {
    @Environment(\.dynamicTypeSize) private var typeSize
    /// The disc grows with the text beside it, so its digit stays readable at large sizes.
    @ScaledMetric(relativeTo: .footnote) private var scale: CGFloat = 1
    let tag: CardTag
    var dotSize: CGFloat = 16

    var body: some View {
        HStack(spacing: 5) {
            CardDot(tag: tag, size: dotSize * min(scale, 2.4))
            Text(verbatim: tag.label)
                .lineLimit(typeSize.isAccessibilitySize ? nil : 1)
        }
        .accessibilityElement(children: .ignore)
        .accessibilityLabel(Text(verbatim: tag.spoken))
    }
}

/// Says which card each number on the avatars stands for, above the rows of a list.
struct CardLegend: View {
    let tags: [CardTag]

    var body: some View {
        ViewThatFits(in: .horizontal) {
            HStack(spacing: 16) { names }
            VStack(alignment: .leading, spacing: 6) { names }
        }
        .font(.footnote)
        .foregroundStyle(.secondary)
        .frame(maxWidth: .infinity, alignment: .leading)
        .accessibilityElement(children: .combine)
        .accessibilityIdentifier("card.legend")
        .listRowInsets(EdgeInsets(top: 2, leading: 16, bottom: 8, trailing: 16))
        .listRowSeparator(.hidden)
    }

    private var names: some View {
        ForEach(tags, id: \.slot) { CardName(tag: $0) }
    }
}
