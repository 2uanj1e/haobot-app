import HandoffKit
import SwiftUI

/// The class 0 SMS (闪信) that came with a call: plain text on its page, never
/// a pop-up. All of a long one is in the messages.
struct CallTexts: View {
    @Environment(AppModel.self) private var model
    @Environment(\.dynamicTypeSize) private var typeSize
    let call: LiveCall?

    var body: some View {
        let large = typeSize.isAccessibilitySize
        if let call, !call.flash.isEmpty {
            VStack(spacing: 10) {
                ForEach(Array(call.flash.enumerated()), id: \.offset) { _, flash in
                    VStack(spacing: 3) {
                        Text(verbatim: flash.text)
                            .font(large ? .footnote : .callout)
                            .lineLimit(large ? nil : 5)
                        Text(verbatim: source(flash))
                            .font(.caption)
                            .foregroundStyle(.secondary)
                    }
                    .accessibilityElement(children: .combine)
                    .accessibilityIdentifier("call.text")
                }
            }
            .multilineTextAlignment(.center)
            .fixedSize(horizontal: false, vertical: true)
            .padding(.horizontal, 12)
        }
    }

    private func source(_ flash: FlashText) -> String {
        guard let from = flash.from else { return "对方发来的短信" }
        return "短信来自 " + model.names.name(from, server: flash.name)
    }
}
