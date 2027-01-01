import SwiftUI

struct AboutView: View {
    var body: some View {
        List {
            Section {
                FieldRow(label: "版本", value: Bundle.main.object(forInfoDictionaryKey: "CFBundleShortVersionString") as? String ?? "")
            }
        }
        .listStyle(.insetGrouped)
        .navigationTitle("关于")
        .navigationBarTitleDisplayMode(.inline)
        .modifier(PageFeedback(offline: nil))
    }
}
