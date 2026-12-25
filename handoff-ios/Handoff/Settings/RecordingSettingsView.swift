import HandoffKit
import SwiftUI

/// Which calls are recorded and how long recordings stay. The server keeps
/// both with the assistant's settings, but they are about every call.
struct RecordingSettingsView: View {
    static let choices = [(id: "off", text: "不录"), (id: "assistant", text: "只录 AI 接的"), (id: "all", text: "全录")]

    @Environment(AppModel.self) private var model
    let store: SettingsStore

    static func label(_ record: String) -> String {
        choices.first { $0.id == record }?.text ?? record
    }

    var body: some View {
        List {
            if let settings = store.assistant {
                Section {
                    Picker("录哪些电话", selection: Binding(get: { settings.record }, set: { value in
                        Task { await store.save(["record": value]) }
                    })) {
                        ForEach(Self.choices, id: \.id) { Text($0.text).tag($0.id) }
                        if !Self.choices.contains(where: { $0.id == settings.record }) {
                            Text(verbatim: settings.record).tag(settings.record)
                        }
                    }
                    .pickerStyle(.menu)
                    .disabled(model.isOffline)
                    NavigationLink(value: SettingsPage.retention) {
                        FieldRow(label: "录音保留几天", value: RecordingRetention.label(settings.keepDays))
                    }
                } footer: {
                    OfflineEditFooter(text: store.recordingUsage?.label)
                }
            } else {
                Section {
                    MissingSetting(store: store)
                } footer: {
                    OfflineEditFooter()
                }
            }
        }
        .listStyle(.insetGrouped)
        .navigationTitle("通话录音")
        .navigationBarTitleDisplayMode(.inline)
        .task(id: model.link) {
            if !model.isOffline { await store.loadRecordingUsage() }
        }
        .modifier(PageFeedback())
    }
}
