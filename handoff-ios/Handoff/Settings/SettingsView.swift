import HandoffKit
import SwiftUI

enum SettingsPage: Hashable {
    case callRules, assistant, queueHints, recordings, notifications, connection, advanced, about
    case followFocus, ringDelay, retention, log
    case text(AssistantTextField), limit(AssistantLimit), sound(SoundKind)
}

struct SettingsView: View {
    @Environment(AppModel.self) private var model
    @Environment(\.openURL) private var openURL
    @State private var store: SettingsStore

    init(api: API) {
        _store = State(initialValue: SettingsStore(api: api))
    }

    var body: some View {
        @Bindable var model = model
        let needsSetup = store.assistant.map { $0.enabled && !$0.problem.isEmpty } ?? false
        NavigationStack(path: $model.settingsPath) {
            List {
                Section {
                    link("来电处理", icon: "phone.fill", color: .green, page: .callRules)
                        .disabled(model.callRules == nil || (model.isOffline && model.callRules?.rules == nil))
                    remoteRow("AI 代接", icon: "waveform", color: .indigo, page: .assistant,
                              loaded: store.assistant != nil,
                              value: needsSetup ? "还不能用" : store.assistant.map { $0.enabled ? "开" : "关" }, warns: needsSetup)
                    link("排队和重拨", icon: "hourglass", color: .teal, page: .queueHints)
                    remoteRow("通话录音", icon: "record.circle", color: .orange, page: .recordings,
                              loaded: store.assistant != nil, value: store.assistant.map { RecordingSettingsView.label($0.record) })
                }
                Section {
                    remoteRow("通知", icon: "bell.fill", color: .red, page: .notifications, loaded: store.rules != nil)
                    Toggle(isOn: Binding(get: { model.contacts.enabled }, set: { on in
                        Task { await model.run { try await model.contacts.setEnabled(on) } }
                    })) {
                        Label {
                            Text("显示通讯录里的名字")
                        } icon: {
                            SettingsIcon(symbol: "person.crop.square.fill", color: .green)
                        }
                        .labelStyle(RowLabelStyle())
                    }
                    .disabled(model.contacts.denied || model.contacts.requesting)
                    if model.contacts.denied {
                        Button("没有通讯录权限，去 iPhone 设置里打开") {
                            if let url = URL(string: UIApplication.openSettingsURLString) { openURL(url) }
                        }
                    }
                }
                Section {
                    link("连接", icon: "network", color: .blue, page: .connection,
                         value: model.link == .online ? nil : ConnectionView.label(model.link))
                    link("高级", icon: "slider.horizontal.3", color: .gray, page: .advanced)
                    link("关于", icon: "info", color: .gray, page: .about)
                }
            }
            .listStyle(.insetGrouped)
            .navigationTitle("设置")
            .toolbarTitleDisplayMode(.inlineLarge)
            .modifier(PageFeedback.settings)
            .navigationDestination(for: SettingsPage.self, destination: destination)
        }
        .task(id: model.link) { if !model.isOffline { await store.load() } }
        // For calls whose push can't be opened (before the first unlock), or
        // that the live status reports first. Each readable push updates it too.
        .onChange(of: store.bark?.callSound, initial: true) { _, sound in
            if let sound { UserDefaults.standard.set(sound, forKey: CallKitBridge.ringtoneKey) }
        }
        .onChange(of: store.notice) {
            if let notice = store.notice {
                model.showToast(notice)
                store.clearNotice()
            }
        }
    }

    private func link(_ title: String, icon: String, color: Color, page: SettingsPage,
                      value: String? = nil, warns: Bool = false) -> some View {
        NavigationLink(value: page) {
            Label {
                if let value, warns { FieldRow(label: title) { Text(verbatim: value).foregroundStyle(Color.warningOrange) } }
                else if let value { FieldRow(label: title, value: value) }
                else { Text(title) }
            } icon: {
                SettingsIcon(symbol: icon, color: color)
            }
            .labelStyle(RowLabelStyle())
        }
    }

    @ViewBuilder private func remoteRow(_ title: String, icon: String, color: Color, page: SettingsPage,
                                        loaded: Bool, value: String? = nil, warns: Bool = false) -> some View {
        if loaded || model.isOffline {
            link(title, icon: icon, color: color, page: page, value: value, warns: warns)
                .disabled(model.isOffline && !loaded)
        } else {
            Label {
                FieldRow(label: title) { MissingSetting(store: store) }
            } icon: {
                SettingsIcon(symbol: icon, color: color)
            }
            .labelStyle(RowLabelStyle())
            .disabled(model.isOffline)
        }
    }

    @ViewBuilder private func destination(_ page: SettingsPage) -> some View {
        switch page {
        case .assistant: AssistantSettingsView(store: store)
        case .queueHints: QueueSuggestionSettings()
        case .recordings: RecordingSettingsView(store: store)
        case .retention: RecordingRetentionView(store: store)
        case .callRules:
            if let rules = model.callRules {
                CallRulesView(store: rules, assistant: store.assistant)
            }
        case .followFocus: FollowFocusView()
        case .notifications: NotifySettingsView(store: store)
        case .sound(let kind): SoundPicker(store: store, kind: kind)
        case .connection: ConnectionView()
        case .advanced: AdvancedView()
        case .log: LogView(store: store)
        case .about: AboutView()
        case .ringDelay:
            if let settings = store.assistant {
                NumberSettingPicker.ringDelay(settings.ringDelaySec) { await store.save(["ringDelaySec": $0]) }
            }
        case .limit(let field):
            if let settings = store.assistant {
                NumberSettingPicker(title: field.title, choices: field.choices, current: settings[keyPath: field.value],
                                    label: field.label) { await store.save([field.key: $0]) }
            }
        case .text(let field):
            if let settings = store.assistant {
                AssistantTextEditor(field: field, initial: settings[keyPath: field.value], store: store)
            }
        }
    }
}

struct MissingSetting: View {
    @Environment(AppModel.self) private var model
    let store: SettingsStore

    var body: some View {
        if model.isOffline {
            Text("连上家里才能看").foregroundStyle(.secondary)
        } else if store.hasLoaded {
            Button("再试一次") { Task { await store.load() } }
                .disabled(model.isOffline)
        } else {
            ProgressView()
        }
    }
}

private struct SettingsIcon: View {
    let symbol: String
    let color: Color
    @ScaledMetric(relativeTo: .body) private var size = 29.0

    var body: some View {
        Image(systemName: symbol)
            .font(.body.weight(.semibold))
            .foregroundStyle(.white)
            .frame(width: size, height: size)
            .background(color, in: RoundedRectangle(cornerRadius: size / 4))
            .accessibilityHidden(true)
    }
}
