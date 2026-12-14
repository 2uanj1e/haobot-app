import HandoffKit
import SwiftUI

enum BarkSoundKind: String, CaseIterable {
    case call = "来电铃声"
    case sms = "短信铃声"

    func selection(_ bark: BarkSettings) -> String {
        self == .call ? bark.callSound : bark.smsSound
    }

    func label(_ sound: String) -> String {
        sound.isEmpty ? "Bark 默认" : sound
    }
}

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
            if let bark = store.bark, !bark.sounds.isEmpty {
                Section {
                    ForEach(BarkSoundKind.allCases, id: \.self) { kind in
                        NavigationLink(value: SettingsPage.barkSound(kind)) {
                            FieldRow(label: kind.rawValue, value: kind.label(kind.selection(bark)))
                        }
                    }
                }
                .disabled(model.isOffline)
            }
        }
        .listStyle(.insetGrouped)
        .navigationTitle("通知")
        .navigationBarTitleDisplayMode(.inline)
        .modifier(PageFeedback())
    }
}

struct BarkSoundPicker: View {
    @Environment(AppModel.self) private var model
    @State private var previewing: String?
    let store: SettingsStore
    let kind: BarkSoundKind

    var body: some View {
        List {
            if let bark = store.bark {
                Section {
                    ForEach(kind == .call ? bark.sounds : [""] + bark.sounds, id: \.self) { sound in
                        row(sound, selected: sound == kind.selection(bark), hasKey: bark.hasKey)
                    }
                } header: {
                    if !bark.hasKey {
                        Text("请先在网页上保存 Bark 设备码，再试听")
                    } else {
                        Text(kind == .call ? "点播放按钮会发送一条连续响铃的 Bark 通知" : "点播放按钮会发送一条 Bark 通知")
                    }
                } footer: {
                    OfflineEditFooter()
                }
            }
        }
        .listStyle(.insetGrouped)
        .navigationTitle(kind.rawValue)
        .navigationBarTitleDisplayMode(.inline)
        .modifier(PageFeedback())
    }

    private func row(_ sound: String, selected: Bool, hasKey: Bool) -> some View {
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
            Button {
                preview(sound)
            } label: {
                Group {
                    if previewing == sound { ProgressView() }
                    else { Image(systemName: "play.circle").font(.title2) }
                }
                .frame(width: 44, height: 44)
                .contentShape(Rectangle())
            }
            .accessibilityLabel("试听 \(kind.label(sound))")
            .disabled(!hasKey || previewing != nil)
        }
        .buttonStyle(.borderless)
        .disabled(model.isOffline)
    }

    private func preview(_ sound: String) {
        guard previewing == nil, !model.isOffline else { return }
        previewing = sound
        Task {
            defer { previewing = nil }
            await model.run {
                try await store.previewBarkSound(sound, call: kind == .call)
                model.showToast("已发送试听通知")
            }
        }
    }
}
