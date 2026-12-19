import HandoffKit
import SwiftUI

struct AboutView: View {
    @Environment(AppModel.self) private var model
    let store: SettingsStore

    var body: some View {
        List {
            Section {
                FieldRow(label: "服务器", value: model.session.serverAddress ?? "")
                FieldRow(label: "连接", value: connection)
                FieldRow(label: "版本", value: Bundle.main.object(forInfoDictionaryKey: "CFBundleShortVersionString") as? String ?? "")
            }
            Section {
                Text("来电和短信铃声来自开源项目 Bark（github.com/Finb/Bark），按 MIT 许可使用。")
                    .font(.subheadline)
                    .foregroundStyle(.secondary)
            }
            if store.hasLoadedEvents {
                Section("最近的记录") {
                    ForEach(store.events) { event in
                        HStack(alignment: .firstTextBaseline) {
                            if event.level == "warn" {
                                Image(systemName: "exclamationmark.triangle.fill").foregroundStyle(.orange)
                                    .accessibilityLabel("警告")
                            } else if event.level == "error" {
                                Image(systemName: "exclamationmark.circle.fill").foregroundStyle(.red)
                                    .accessibilityLabel("错误")
                            }
                            VStack(alignment: .leading, spacing: 4) {
                                Text(event.at.formatted(date: .abbreviated, time: .shortened))
                                    .font(.subheadline)
                                    .foregroundStyle(.secondary)
                                Text(verbatim: event.displayText)
                            }
                        }
                        .accessibilityElement(children: .combine)
                    }
                }
            }
        }
        .listStyle(.insetGrouped)
        .navigationTitle("关于")
        .navigationBarTitleDisplayMode(.inline)
        .refreshable { if !model.isOffline { await store.load() } }
        .modifier(PageFeedback())
    }

    private var connection: String {
        switch model.link {
        case .online: "连着"
        case .connecting: "正在连"
        case .offline: "断了"
        }
    }
}
