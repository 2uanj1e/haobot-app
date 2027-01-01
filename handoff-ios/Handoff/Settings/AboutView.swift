import SwiftUI

struct AboutView: View {
    var body: some View {
        List {
            Section {
                FieldRow(label: "版本", value: Bundle.main.object(forInfoDictionaryKey: "CFBundleShortVersionString") as? String ?? "")
            }
            Section("开源许可") {
                Text("来电和短信铃声来自 Bark，按 MIT 许可使用")
                    .font(.subheadline)
                    .foregroundStyle(.secondary)
                Link("github.com/Finb/Bark", destination: URL(string: "https://github.com/Finb/Bark")!)
            }
        }
        .listStyle(.insetGrouped)
        .navigationTitle("关于")
        .navigationBarTitleDisplayMode(.inline)
        .modifier(PageFeedback(offline: nil))
    }
}
