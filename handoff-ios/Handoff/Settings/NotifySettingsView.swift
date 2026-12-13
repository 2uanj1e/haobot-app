import HandoffKit
import SwiftUI

struct NotifySettingsView: View {
    @Environment(AppModel.self) private var model
    let store: SettingsStore

    private let switches = [("sms", "来短信"), ("ringing", "来电话"), ("missed", "没接到"), ("summaries", "AI 接完")]

    var body: some View {
        List {
            Section {
                if let rules = store.rules {
                    ForEach(switches, id: \.0) { key, title in
                        Toggle(title, isOn: Binding(get: { rules[key] ?? false }, set: { on in
                            Task { await store.setRule(key, on) }
                        }))
                        .disabled(model.isOffline)
                    }
                } else {
                    MissingSetting(store: store)
                }
            } footer: {
                OfflineEditFooter(text: "通知由 Bark 发到手机上。")
            }
        }
        .listStyle(.insetGrouped)
        .navigationTitle("通知")
        .navigationBarTitleDisplayMode(.inline)
        .modifier(PageFeedback())
    }
}
