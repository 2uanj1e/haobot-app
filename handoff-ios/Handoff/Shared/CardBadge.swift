import HandoffKit
import SwiftUI

extension Library {
    func secondaryCardLabel(for cardID: String) -> String? {
        guard cards.count >= 2, cardID != cards.first?.id else { return nil }
        return cards.first { $0.id == cardID }?.smsLabel
    }
}

extension Color {
    static let warningOrange = Color(uiColor: UIColor { traits in
        traits.userInterfaceStyle == .dark ? .systemOrange : UIColor(red: 181 / 255, green: 83 / 255, blue: 0, alpha: 1)
    })
}

struct CardBadge: View {
    @Environment(\.colorScheme) private var colorScheme
    @Environment(\.dynamicTypeSize) private var typeSize
    let label: String

    var body: some View {
        Text(verbatim: label)
            .font(.caption.weight(.semibold))
            .lineLimit(typeSize.isAccessibilitySize ? nil : 1)
            .fixedSize(horizontal: !typeSize.isAccessibilitySize, vertical: false)
            .padding(.horizontal, 6)
            .padding(.vertical, 2)
            .foregroundStyle(colorScheme == .dark ? Color.white : Color.warningOrange)
            .background(.orange.opacity(colorScheme == .dark ? 0.36 : 0.15), in: Capsule())
    }
}
