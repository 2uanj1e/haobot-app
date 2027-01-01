import HandoffKit
import SwiftUI

/// The gateway at home this phone is paired with.
struct ConnectionView: View {
    @Environment(AppModel.self) private var model
    @State private var confirmingUnpair = false

    static func label(_ link: Live.Link) -> String {
        switch link {
        case .online: "连着"
        case .connecting: "正在连"
        case .offline: "断了"
        }
    }

    var body: some View {
        List {
            Section {
                FieldRow(label: "地址", value: model.session.serverAddress ?? "")
                FieldRow(label: "状态", value: Self.label(model.link))
            } footer: {
                if model.isOffline {
                    Text(model.live?.certificateRejected == true
                         ? "家里的证书过期或不受信任，为了安全没有连。换好证书会自动连上"
                         : "会自动重连。一直连不上，就看看手机有没有网、家里的号码托管开着没有")
                }
            }
            Section {
                Button("移除这台手机", role: .destructive) { confirmingUnpair = true }
            }
        }
        .listStyle(.insetGrouped)
        .navigationTitle("连接")
        .navigationBarTitleDisplayMode(.inline)
        .alert("移除这台手机？", isPresented: $confirmingUnpair) {
            Button("移除", role: .destructive) {
                confirmingUnpair = false
                Task { await model.session.unpair() }
            }
            Button("取消", role: .cancel) {}
        } message: {
            Text("手机上存的短信和通话记录会删掉，家里的还在。要再用得重新扫码")
        }
        .modifier(PageFeedback(offline: nil))
    }
}
