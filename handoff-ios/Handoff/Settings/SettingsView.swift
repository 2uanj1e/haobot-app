import HandoffKit
import SwiftUI

enum SettingsPage: Hashable {
    case assistant, callRules, notifications, about, ringDelay, recordings
    case text(AssistantTextField), limit(AssistantLimit), sound(SoundKind)
}

struct SettingsView: View {
    @Environment(AppModel.self) private var model
    @Environment(\.openURL) private var openURL
    @State private var store: SettingsStore
    @State private var confirmingUnpair = false
    let library: Library

    init(api: API, library: Library) {
        _store = State(initialValue: SettingsStore(api: api))
        self.library = library
    }

    var body: some View {
        @Bindable var model = model
        NavigationStack(path: $model.settingsPath) {
            List {
                Section {
                    remoteRow("AI 代接", icon: "waveform", color: .indigo, page: .assistant,
                              loaded: store.assistant != nil, value: store.assistant.map { $0.enabled ? "开" : "关" })
                    NavigationLink(value: SettingsPage.callRules) {
                        Label {
                            Text("来电处理")
                        } icon: {
                            SettingsIcon(symbol: "phone.fill", color: .green)
                        }
                    }
                    .disabled(model.callRules == nil || (model.isOffline && model.callRules?.rules == nil))
                    remoteRow("通知", icon: "bell.fill", color: .red, page: .notifications, loaded: store.rules != nil)
                } footer: {
                    OfflineEditFooter()
                }
                Section {
                    Toggle(isOn: Binding(get: { model.contacts.enabled }, set: { on in
                        Task { await model.run { try await model.contacts.setEnabled(on) } }
                    })) {
                        Label {
                            Text("显示通讯录里的名字")
                        } icon: {
                            SettingsIcon(symbol: "person.crop.square.fill", color: .green)
                        }
                    }
                    .disabled(model.contacts.denied || model.contacts.requesting)
                    if model.contacts.denied {
                        Button("没有通讯录权限，在设置里打开") {
                            if let url = URL(string: UIApplication.openSettingsURLString) { openURL(url) }
                        }
                    }
                }
                Section {
                    NavigationLink(value: SettingsPage.about) {
                        Label {
                            Text("关于")
                        } icon: {
                            SettingsIcon(symbol: "info", color: .gray)
                        }
                    }
                }
                Section {
                    Button(role: .destructive) { confirmingUnpair = true } label: {
                        Label {
                            Text("断开这台手机")
                        } icon: {
                            SettingsIcon(symbol: "minus.circle.fill", color: .red)
                        }
                    }
                }
            }
            .listStyle(.insetGrouped)
            .navigationTitle("设置")
            .toolbarTitleDisplayMode(.inlineLarge)
            .modifier(PageFeedback())
            .navigationDestination(for: SettingsPage.self, destination: destination)
        }
        .alert("断开这台手机？", isPresented: $confirmingUnpair) {
            Button("断开", role: .destructive) {
                confirmingUnpair = false
                Task { await model.session.unpair() }
            }
            Button("取消", role: .cancel) {}
        } message: {
            Text("手机上存的短信和通话记录会删掉，家里的还在")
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

    @ViewBuilder private func remoteRow(_ title: String, icon: String, color: Color, page: SettingsPage,
                                        loaded: Bool, value: String? = nil) -> some View {
        if loaded || model.isOffline {
            let canPreviewSounds = page == .notifications && store.bark?.sounds.isEmpty == false
            NavigationLink(value: page) {
                Label {
                    if let value { FieldRow(label: title, value: value) }
                    else { Text(title) }
                } icon: {
                    SettingsIcon(symbol: icon, color: color)
                }
            }
            .disabled(model.isOffline && !canPreviewSounds)
        } else {
            Label {
                FieldRow(label: title) { MissingSetting(store: store) }
            } icon: {
                SettingsIcon(symbol: icon, color: color)
            }
            .disabled(model.isOffline)
        }
    }

    @ViewBuilder private func destination(_ page: SettingsPage) -> some View {
        switch page {
        case .assistant: AssistantSettingsView(store: store)
        case .recordings: RecordingRetentionView(store: store)
        case .callRules:
            if let rules = model.callRules {
                CallRulesView(store: rules, assistantEnabled: store.assistant?.enabled)
            }
        case .notifications: NotifySettingsView(store: store)
        case .sound(let kind): SoundPicker(store: store, kind: kind)
        case .about: AboutView(store: store)
        case .ringDelay:
            if let settings = store.assistant {
                NumberSettingPicker.ringDelay(settings.ringDelaySec, hasMultipleCards: library.cards.count >= 2) {
                    await store.save(["ringDelaySec": $0])
                }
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
            Text("未连接").foregroundStyle(.secondary)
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
