import SwiftUI

struct OfflineBanner: View {
    var body: some View {
        Text("连不上家里，下面是手机上存的")
            .font(.subheadline)
            .foregroundStyle(.secondary)
            .frame(maxWidth: .infinity)
            .padding(.horizontal)
            .padding(.vertical, 8)
            .background(.bar, ignoresSafeAreaEdges: [])
    }
}

struct PageFeedback: ViewModifier {
    @Environment(AppModel.self) private var model

    func body(content: Content) -> some View {
        content
            .safeAreaInset(edge: .top, spacing: model.isOffline ? 8 : 0) {
                if model.isOffline { OfflineBanner() }
            }
            .overlay(alignment: .bottom) {
                ZStack {
                    if let toast = model.toast {
                        Text(toast)
                            .font(.callout)
                            .multilineTextAlignment(.center)
                            .padding(.horizontal, 20)
                            .padding(.vertical, 10)
                            .background(.regularMaterial, in: Capsule())
                            .padding()
                            .transition(.opacity)
                            .allowsHitTesting(false)
                    }
                }
                .animation(.easeInOut(duration: 0.2), value: model.toast)
            }
    }
}
