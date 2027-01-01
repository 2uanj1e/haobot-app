import SwiftUI

private struct OfflineBanner: View {
    let text: String

    var body: some View {
        Text(verbatim: text)
            .font(.subheadline)
            .multilineTextAlignment(.center)
            .foregroundStyle(.secondary)
            .fixedSize(horizontal: false, vertical: true)
            .frame(maxWidth: .infinity)
            .padding(.horizontal)
            .padding(.vertical, 8)
            .background(.bar, ignoresSafeAreaEdges: [])
            .accessibilityIdentifier("offline.banner")
    }
}

struct PageFeedback: ViewModifier {
    @Environment(AppModel.self) private var model
    /// What being offline means for the page. A page it means nothing for passes nil.
    var offline: String? = "连不上家里，下面是手机上存的"

    /// For pages whose controls wait for the connection.
    static let settings = PageFeedback(offline: "连不上家里，连上才能改")

    func body(content: Content) -> some View {
        let banner = model.isOffline ? offline : nil
        content
            .safeAreaInset(edge: .top, spacing: banner == nil ? 0 : 8) {
                if let banner { OfflineBanner(text: banner) }
            }
            .overlay(alignment: .bottom) {
                ZStack {
                    if let toast = model.toast {
                        Text(toast)
                            .font(.callout)
                            .multilineTextAlignment(.center)
                            .padding(.horizontal, 20)
                            .padding(.vertical, 10)
                            .background(.regularMaterial, in: RoundedRectangle(cornerRadius: 20, style: .continuous))
                            .padding()
                            .transition(.opacity)
                            .allowsHitTesting(false)
                    }
                }
                .animation(.easeInOut(duration: 0.2), value: model.toast)
            }
    }
}
