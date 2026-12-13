import HandoffKit
import SwiftUI

struct AssistantTextField: Hashable {
    let title: String
    let key: String
    let value: KeyPath<AssistantSettings, String>
    let limit: Int
    let footer: String

    static let greeting = Self(title: "开场白", key: "greeting", value: \.greeting, limit: 200,
                               footer: "接起来说的第一句话")
    static let owner = Self(title: "怎么称呼你", key: "ownerName", value: \.ownerName, limit: 20,
                            footer: "比如填“张先生”，它会说“我会转告张先生”。不填就不提名字")
    static let instructions = Self(title: "想让它知道的事", key: "instructions", value: \.instructions, limit: 2000,
                                   footer: "比如：快递放门口就行。打来的人可能把这里的话套出去，别写住址、密码")
}

struct AssistantLimit: Hashable {
    let title: String
    let key: String
    let value: KeyPath<AssistantSettings, Int>
    let choices: [Int]

    static let daily = Self(title: "每天最多接几通", key: "dailyLimit", value: \.dailyLimit, choices: [5, 10, 20, 50, 100])
    static let caller = Self(title: "同一个号码每天最多接几通", key: "perCallerMax", value: \.perCallerMax, choices: [1, 2, 3, 5, 10])
    static let duration = Self(title: "每通最长", key: "maxDurationSec", value: \.maxDurationSec, choices: [60, 120, 180, 300, 600])

    func label(_ count: Int) -> String {
        switch self {
        case .duration: count.isMultiple(of: 60) ? "\(count / 60) 分钟" : "\(count) 秒"
        default: "\(count) 通"
        }
    }
}

struct AssistantSettingsView: View {
    @Environment(AppModel.self) private var model
    let store: SettingsStore

    var body: some View {
        List {
            if let settings = store.assistant {
                if !settings.problem.isEmpty {
                    Section {
                        VStack(alignment: .leading, spacing: 6) {
                            Label(settings.setupProblem, systemImage: "exclamationmark.triangle.fill")
                                .foregroundStyle(Color.warningOrange)
                            Text("在电脑上打开号小助网页，进入「AI 接听助手」查看设置。").foregroundStyle(.secondary)
                        }
                        .accessibilityElement(children: .combine)
                    }
                }
                Section {
                    toggle("AI 代接", "enabled", settings.enabled)
                } footer: {
                    OfflineEditFooter(text: "没人接的时候，AI 先替你接，问清楚是谁、什么事")
                }
                Section {
                    NavigationLink(value: SettingsPage.ringDelay) {
                        FieldRow(label: "响多久后接", value: "\(settings.ringDelaySec) 秒")
                    }
                    textLink(.greeting, settings)
                    textLink(.owner, settings)
                    picker("说话风格", "style", settings.style, [("warm", "亲切"), ("formal", "正式"), ("brief", "简短")])
                    textLink(.instructions, settings)
                }
                .disabled(model.isOffline)
                Section {
                    picker("录音", "record", settings.record, [("off", "不录"), ("assistant", "只录 AI 接的"), ("all", "全录")])
                        .disabled(model.isOffline)
                    NavigationLink(value: SettingsPage.recordings) {
                        FieldRow(label: "录音保留几天", value: RecordingRetention.label(settings.keepDays))
                    }
                } footer: {
                    OfflineEditFooter(text: store.recordingUsage?.label)
                }
                Section {
                    numberLink(.daily, settings)
                    numberLink(.caller, settings)
                    numberLink(.duration, settings)
                }
                .disabled(model.isOffline)
                Section {
                    toggle("一开口就说自己是 AI", "discloseAI", settings.discloseAI)
                } footer: {
                    Text("关着的时候，它不会主动说；对方认真问起，它会照实回答")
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
        .navigationTitle("AI 代接")
        .navigationBarTitleDisplayMode(.inline)
        .task(id: model.link) {
            if !model.isOffline { await store.loadRecordingUsage() }
        }
        .modifier(PageFeedback())
    }

    private func toggle(_ title: String, _ key: String, _ current: Bool) -> some View {
        Toggle(title, isOn: Binding(get: { current }, set: { on in
            Task { await store.save([key: on]) }
        }))
        .disabled(model.isOffline)
    }

    private func textLink(_ field: AssistantTextField, _ settings: AssistantSettings) -> some View {
        let saved = settings[keyPath: field.value]
        let preview = saved.isEmpty ? "未填写" : saved
        return NavigationLink(value: SettingsPage.text(field)) {
            FieldRow(label: field.title) { Text(verbatim: preview).lineLimit(1) }
        }
        .accessibilityIdentifier("assistant.text." + field.key)
        .accessibilityLabel(Text(verbatim: field.title))
        .accessibilityValue(Text(verbatim: preview))
    }

    private func numberLink(_ field: AssistantLimit, _ settings: AssistantSettings) -> some View {
        NavigationLink(value: SettingsPage.limit(field)) {
            FieldRow(label: field.title, value: field.label(settings[keyPath: field.value]))
        }
    }

    private func picker(_ title: String, _ key: String, _ current: String, _ choices: [(id: String, text: String)]) -> some View {
        Picker(title, selection: Binding(get: { current }, set: { value in
            Task { await store.save([key: value]) }
        })) {
            ForEach(choices, id: \.id) { Text($0.text).tag($0.id) }
            if !choices.contains(where: { $0.id == current }) { Text(verbatim: current).tag(current) }
        }
        .pickerStyle(.menu)
    }
}

struct AssistantTextEditor: View {
    @Environment(AppModel.self) private var model
    @Environment(\.dismiss) private var dismiss
    @ScaledMetric(relativeTo: .body) private var editorHeight = 140.0
    @State private var draft: String
    @State private var saving = false
    let field: AssistantTextField
    let store: SettingsStore

    init(field: AssistantTextField, initial: String, store: SettingsStore) {
        self.field = field
        self.store = store
        _draft = State(initialValue: initial)
    }

    var body: some View {
        let count = draft.unicodeScalars.count
        let hasChanges = draft != store.assistant?[keyPath: field.value]
        List {
            Section {
                TextEditor(text: $draft)
                    .font(.body)
                    .frame(minHeight: editorHeight)
                    .accessibilityLabel(field.title)
                    .disabled(saving)
            } footer: {
                VStack(alignment: .leading, spacing: 4) {
                    Text(field.footer)
                    Text(verbatim: "\(count) / \(field.limit)")
                        .foregroundStyle(count > field.limit ? Color.red : .secondary)
                    OfflineEditFooter()
                }
            }
        }
        .navigationTitle(field.title)
        .navigationBarTitleDisplayMode(.inline)
        .navigationBarBackButtonHidden(hasChanges || saving)
        .toolbar {
            if hasChanges || saving {
                ToolbarItem(placement: .cancellationAction) {
                    Button("取消") { dismiss() }
                        .disabled(saving)
                }
            }
            ToolbarItem(placement: .confirmationAction) {
                Button("完成") {
                    saving = true
                    Task {
                        let saved = await store.save([field.key: draft])
                        saving = false
                        if saved { dismiss() }
                    }
                }
                .disabled(!hasChanges || count > field.limit || model.isOffline || saving)
            }
        }
        .modifier(PageFeedback())
    }
}
