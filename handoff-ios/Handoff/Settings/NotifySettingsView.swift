import HandoffKit
import SwiftUI

enum BarkSoundKind: String, CaseIterable {
    case call = "来电铃声"
    case sms = "短信铃声"

    func selection(_ bark: BarkSettings) -> String {
        self == .call ? bark.callSound : bark.smsSound
    }

    func label(_ sound: String) -> String {
        sound.isEmpty ? "Bark 默认" : Self.names[sound] ?? sound
    }

    /// The server keeps the file names; the web page shows the same names.
    private static let names = [
        "alarm": "闹钟", "anticipate": "期待", "bell": "铃铛", "birdsong": "鸟鸣", "bloom": "绽放",
        "calypso": "卡里普索", "chime": "风铃", "choo": "火车", "descent": "下降", "electronic": "电子音",
        "fanfare": "号角", "glass": "玻璃", "gotosleep": "入睡", "healthnotification": "健康提醒", "horn": "喇叭",
        "ladder": "阶梯", "mailsent": "邮件发出", "minuet": "小步舞曲", "multiwayinvitation": "多人通话",
        "newmail": "新邮件", "newsflash": "快讯", "noir": "黑色电影", "paymentsuccess": "付款成功", "shake": "摇一摇",
        "sherwoodforest": "舍伍德森林", "silence": "无声", "spell": "咒语", "suspense": "悬念", "telegraph": "电报",
        "tiptoes": "踮脚", "typewriters": "打字机", "update": "更新"
    ]
}

struct NotifySettingsView: View {
    @Environment(AppModel.self) private var model
    @Environment(\.scenePhase) private var scenePhase
    let store: SettingsStore

    private let switches = [("sms", "短信"), ("ringing", "来电"), ("missed", "未接来电"), ("summaries", "AI 代接后的小结")]

    var body: some View {
        List {
            Section {
                if let rules = store.rules {
                    ForEach(switches, id: \.0) { key, title in
                        Toggle(isOn: Binding(get: { rules[key] ?? false }, set: { on in
                            Task { await store.setRule(key, on) }
                        })) {
                            VStack(alignment: .leading, spacing: 2) {
                                Text(verbatim: title)
                                if let note = leftOut(key, rules) {
                                    Text(verbatim: note).font(.footnote).foregroundStyle(.secondary)
                                }
                            }
                        }
                        .disabled(model.isOffline)
                    }
                    // Kept as "skip" on the server; one that doesn't know it has no such notice.
                    if let skipped = rules["skipOutages"] {
                        Toggle("SIM 卡接不到电话", isOn: Binding(get: { !skipped }, set: { on in
                            Task { await store.setRule("skipOutages", !on) }
                        }))
                        .disabled(model.isOffline)
                    }
                } else {
                    MissingSetting(store: store)
                }
            } footer: {
                if store.rules != nil { Text("Bark 和其他推送渠道都按这里的来") }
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
        .task(id: [scenePhase == .active, model.isOffline]) {
            if scenePhase == .active, !model.isOffline { await store.loadClassifier() }
        }
        .modifier(PageFeedback.settings)
    }

    /// What the web page leaves out of a switch that is on, or it would look broken.
    private func leftOut(_ key: String, _ rules: [String: Bool]) -> String? {
        let kinds: [String] = switch key {
        case "sms": store.skippedCategories
        case "summaries": store.skippedCallCategories
        default: []
        }
        guard rules[key] == true, !kinds.isEmpty else { return nil }
        if key == "sms", store.classifiesSMS == false {
            return kinds.contains("_unclassified") ? "短信分类没开，现在一条短信都不会推" : nil
        }
        let text = kinds.count > 3 ? "有 \(kinds.count) 类不通知"
            : "不含" + kinds.map { $0 == "_unclassified" ? "还没分类的" : $0 }.joined(separator: "、")
        // An urgent call is told of whatever its kind, unless the web page says otherwise.
        return key == "summaries" && rules["skipUrgentToo"] != true ? text + "，除非紧急" : text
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
                }
            }
        }
        .listStyle(.insetGrouped)
        .navigationTitle(kind.rawValue)
        .navigationBarTitleDisplayMode(.inline)
        .onChange(of: canPreview) { if !canPreview { preview.stop() } }
        .onDisappear { preview.stop() }
        .modifier(PageFeedback.settings)
    }

    /// One tap chooses the sound and plays it once. Offline it only plays.
    private func row(_ sound: String, selected: Bool) -> some View {
        Button {
            if !model.isOffline { Task { await store.setBarkSound(sound, call: kind == .call) } }
            if sound.isEmpty { preview.stop() } else { preview.play(sound, store: store, model: model) }
        } label: {
            HStack {
                Text(verbatim: kind.label(sound)).foregroundStyle(Color.primary)
                Spacer()
                // The first time, the sound comes from the internet.
                if preview.loading == sound { ProgressView() }
                if selected { Image(systemName: "checkmark").accessibilityHidden(true) }
            }
            .contentShape(Rectangle())
        }
        .accessibilityAddTraits(selected ? .isSelected : [])
        .disabled(model.isOffline && (sound.isEmpty || !canPreview))
    }
}
