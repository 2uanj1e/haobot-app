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
    @Environment(\.scenePhase) private var scenePhase
    @State private var preview = BarkSoundPreview()
    let store: SettingsStore
    let kind: BarkSoundKind

    private var canPreview: Bool { scenePhase == .active && preview.canPlay(model) }

    var body: some View {
        List {
            if let bark = store.bark {
                Section {
                    ForEach(kind == .call ? bark.sounds : [""] + bark.sounds, id: \.self) { sound in
                        row(sound, selected: sound == kind.selection(bark))
                    }
                } header: {
                    Text("铃声在本机播放，首次试听需联网下载。")
                } footer: {
                    OfflineEditFooter()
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
            if !sound.isEmpty {
                Button {
                    preview.play(sound, store: store, model: model)
                } label: {
                    Group {
                        if preview.loading == sound { ProgressView() }
                        else { Image(systemName: "play.circle").font(.title2) }
                    }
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
