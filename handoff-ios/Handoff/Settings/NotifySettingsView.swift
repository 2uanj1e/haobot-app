import HandoffKit
import SwiftUI

/// The two ringtones, kept with Bark's settings on the server.
enum SoundKind: String, CaseIterable {
    case call = "来电铃声"
    case sms = "短信铃声"

    func selection(_ bark: BarkSettings) -> String {
        self == .call ? bark.callSound : bark.smsSound
    }

    /// The iPhone's own sound first: its ringtone, or its notification sound.
    func choices(_ bark: BarkSettings) -> [String] {
        [self == .call ? Ringtone.system : ""] + bark.sounds
    }

    func label(_ sound: String) -> String {
        switch (self, sound) {
        case (.call, Ringtone.system): "跟随 iPhone"
        case (.sms, ""): "系统默认"
        default: sound
        }
    }
}

struct NotifySettingsView: View {
    @Environment(AppModel.self) private var model
    @Environment(\.scenePhase) private var scenePhase
    @Environment(\.openURL) private var openURL
    @State private var push: PushState?
    @State private var pushUnreadable = false
    let store: SettingsStore

    private let switches = [("sms", "来短信"), ("ringing", "来电话"), ("missed", "没接到"), ("summaries", "AI 接完")]

    var body: some View {
        List {
            Section("推送") {
                pushRow
            }
            Section {
                if let rules = store.rules {
                    ForEach(switches, id: \.0) { key, title in
                        Toggle(title, isOn: Binding(get: { rules[key] ?? false }, set: { on in
                            Task { await store.setRule(key, on) }
                        }))
                        .disabled(model.isOffline)
                    }
                    // Kept as "skip" on the server; one that doesn't know it has no such notice.
                    if let skipped = rules["skipOutages"] {
                        Toggle("接不到电话", isOn: Binding(get: { !skipped }, set: { on in
                            Task { await store.setRule("skipOutages", !on) }
                        }))
                        .disabled(model.isOffline)
                    }
                } else {
                    MissingSetting(store: store)
                }
            } footer: {
                OfflineEditFooter(text: store.bark?.stillPushes == true ? "号码托管和 Bark 都会推送。" : "通知由号码托管推送。")
            }
            if let bark = store.bark, !bark.sounds.isEmpty {
                Section {
                    ForEach(SoundKind.allCases, id: \.self) { kind in
                        NavigationLink(value: SettingsPage.sound(kind)) {
                            FieldRow(label: kind.rawValue, value: kind.label(kind.selection(bark)))
                        }
                    }
                }
            }
        }
        .listStyle(.insetGrouped)
        .navigationTitle("通知")
        .navigationBarTitleDisplayMode(.inline)
        // Again on return from the iPhone's settings, and when the link comes back.
        .task(id: [scenePhase == .active, model.isOffline]) {
            if scenePhase == .active { await loadPush() }
        }
        .modifier(PageFeedback())
    }

    private func loadPush() async {
        let off = await Notifications.turnedOff()
        guard let api = model.session.api else { return }
        do {
            push = PushState(try await api.pushStatus(), notificationsOff: off)
            pushUnreadable = false
        } catch {
            guard !Task.isCancelled else { return }
            if off { push = .notificationsOff } else { push = nil; pushUnreadable = true }
        }
    }

    @ViewBuilder private var pushRow: some View {
        switch push {
        case nil:
            if pushUnreadable {
                status("连上家里后才能看", symbol: "wifi.slash", color: .secondary)
            } else {
                ProgressView().frame(maxWidth: .infinity, alignment: .leading)
            }
        case .working:
            status("正常", symbol: "checkmark.circle.fill", color: .green)
        case .notificationsOff:
            Button {
                if let url = URL(string: UIApplication.openNotificationSettingsURLString) { openURL(url) }
            } label: {
                HStack {
                    status("通知被关了，点这里去 iPhone 设置里打开", symbol: "bell.slash.fill", color: .orange)
                    Spacer(minLength: 0)
                    Image(systemName: "chevron.forward").font(.footnote.weight(.semibold)).foregroundStyle(.tertiary)
                        .accessibilityHidden(true)
                }
                .contentShape(Rectangle())
            }
            .buttonStyle(.plain)
        case .noKey:
            status("网页上还没设置推送密钥", symbol: "key.fill", color: .orange)
        case .failed(let reason, let at):
            status("最近一次发送失败：\(reason)" + (at.map { "（\($0.formatted(date: .abbreviated, time: .shortened))）" } ?? ""),
                   symbol: "exclamationmark.triangle.fill", color: .red)
        case .notRegistered:
            status("这台 iPhone 还没登记，稍后再看", symbol: "clock", color: .secondary)
        }
    }

    private func status(_ text: String, symbol: String, color: Color) -> some View {
        Label {
            Text(verbatim: text).foregroundStyle(Color.primary)
        } icon: {
            Image(systemName: symbol).foregroundStyle(color)
        }
        .accessibilityElement(children: .combine)
    }
}

struct SoundPicker: View {
    @Environment(AppModel.self) private var model
    @Environment(\.scenePhase) private var scenePhase
    @State private var preview = SoundPreview()
    let store: SettingsStore
    let kind: SoundKind

    private var canPreview: Bool { scenePhase == .active && preview.canPlay(model) }

    var body: some View {
        List {
            if let bark = store.bark {
                Section {
                    ForEach(kind.choices(bark), id: \.self) { sound in
                        row(sound, selected: sound == kind.selection(bark))
                    }
                } footer: {
                    OfflineEditFooter(text: footnote(bark))
                }
            }
        }
        .listStyle(.insetGrouped)
        .navigationTitle(kind.rawValue)
        .navigationBarTitleDisplayMode(.inline)
        .onChange(of: canPreview) { if !canPreview { preview.stop() } }
        .onDisappear { preview.stop() }
        .modifier(PageFeedback())
    }

    private func footnote(_ bark: BarkSettings) -> String? {
        guard kind == .call else { return nil }
        let own = "「跟随 iPhone」响的是 iPhone 设置里的电话铃声。"
        return bark.stillPushes ? own + "Bark 跟随不了，会响 \(Ringtone.defaultCall)。" : own
    }

    private func row(_ sound: String, selected: Bool) -> some View {
        HStack {
            Button {
                Task { await store.setBarkSound(sound, call: kind == .call) }
            } label: {
                HStack {
                    Text(verbatim: kind.label(sound)).foregroundStyle(Color.primary)
                    Spacer()
                    if selected { Image(systemName: "checkmark").accessibilityHidden(true) }
                }
                .frame(minHeight: 44)
                .contentShape(Rectangle())
            }
            .accessibilityAddTraits(selected ? .isSelected : [])
            .disabled(model.isOffline)
            if SoundPreview.file(sound) != nil {
                Button {
                    preview.play(sound, model: model)
                } label: {
                    Image(systemName: "play.circle").font(.title2)
                        .frame(width: 44, height: 44)
                        .contentShape(Rectangle())
                }
                .accessibilityLabel("试听 \(sound)")
                .disabled(!canPreview)
            }
        }
        .buttonStyle(.borderless)
    }
}
