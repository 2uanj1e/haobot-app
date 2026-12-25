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
                FieldRow(label: "服务器", value: model.session.serverAddress ?? "")
                FieldRow(label: "状态", value: Self.label(model.link))
            }
            Section {
                Button("断开这台手机", role: .destructive) { confirmingUnpair = true }
            } footer: {
                Text("手机上存的短信和通话记录会删掉，家里的还在。要再用得重新扫码。")
            }
        }
        .listStyle(.insetGrouped)
        .navigationTitle("连接")
        .navigationBarTitleDisplayMode(.inline)
        .alert("断开这台手机？", isPresented: $confirmingUnpair) {
            Button("断开", role: .destructive) {
                confirmingUnpair = false
                Task { await model.session.unpair() }
            }
            Button("取消", role: .cancel) {}
        } message: {
            Text("手机上存的短信和通话记录会删掉，家里的还在")
        }
        .modifier(PageFeedback())
    }
}
