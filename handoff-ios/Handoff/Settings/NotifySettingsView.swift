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
        case (.call, Ringtone.system): "iPhone 的电话铃声"
        case (.sms, ""): "iPhone 默认提示音"
        default: Self.names[sound] ?? sound
        }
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
    @Environment(\.openURL) private var openURL
    @State private var push: PushState?
    @State private var pushUnreadable = false
    let store: SettingsStore

    private let switches = [("sms", "短信"), ("ringing", "来电"), ("missed", "未接来电"), ("summaries", "AI 代接后的小结")]

    var body: some View {
        List {
            // Known at once and in the way of everything below.
            if push == .notificationsOff {
                Section {
                    Button("没有通知权限，去 iPhone 设置里打开") {
                        if let url = URL(string: UIApplication.openNotificationSettingsURLString) { openURL(url) }
                    }
                }
            }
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
                if let rules = store.rules {
                    VStack(alignment: .leading, spacing: 4) {
                        Text("所有手机和推送渠道都按这里的来")
                        if store.bark?.stillPushes == true { Text("Bark 也会推一遍") }
                        // The gateway rings the phones whatever this switch says.
                        if rules["ringing"] == false { Text("「来电」关着，这个 App 照样会响，只是免打扰和 AI 代接时不通知；其他渠道都不推来电") }
                    }
                }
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
            // Last, so that the switches stay put when it comes and goes. Working needs no word.
            if !model.isOffline { pushProblem }
        }
        .listStyle(.insetGrouped)
        .navigationTitle("通知")
        .navigationBarTitleDisplayMode(.inline)
        // Again on return from the iPhone's settings, and when the link comes back.
        .task(id: [scenePhase == .active, model.isOffline]) {
            if scenePhase == .active { await loadPush() }
        }
        .task(id: [scenePhase == .active, model.isOffline]) {
            if scenePhase == .active, !model.isOffline { await store.loadClassifier() }
        }
        .modifier(PageFeedback.settings)
    }

    private func loadPush() async {
        let off = await Notifications.turnedOff()
        if off { push = .notificationsOff } else if push == .notificationsOff { push = nil }
        pushUnreadable = false
        guard !model.isOffline, let api = model.session.api else { return }
        do {
            push = PushState(try await api.pushStatus(), notificationsOff: off)
        } catch {
            guard !Task.isCancelled, !off else { return }
            push = nil
            pushUnreadable = true
        }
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

    @ViewBuilder private var pushProblem: some View {
        switch push {
        case nil:
            if pushUnreadable {
                Section {
                    FieldRow(label: "没读到推送状态") { Button("再试一次") { Task { await loadPush() } } }
                }
            }
        case .working, .notificationsOff:
            EmptyView()
        case .noKey:
            problem("锁屏收不到来电和通知", fix: "在电脑上打开号码托管网页，到「设置 → 通知」的「号码托管 App」里补上密钥")
        case .failed(let reason, let at):
            problem((at.map { threadTimeText($0, now: .now) + " " } ?? "最近一次") + "没推送成功：\(reason)")
        case .notRegistered:
            problem("这台 iPhone 还收不到推送，关掉 App 再打开一次")
        }
    }

    private func problem(_ text: String, fix: String? = nil) -> some View {
        Section {
            VStack(alignment: .leading, spacing: 6) {
                Label(text, systemImage: "exclamationmark.triangle.fill").foregroundStyle(Color.warningOrange)
                if let fix { Text(verbatim: fix).foregroundStyle(.secondary) }
            }
            .accessibilityElement(children: .combine)
        }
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
                    if let note = footnote(bark) { Text(verbatim: note) }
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

    private func footnote(_ bark: BarkSettings) -> String? {
        guard kind == .call, bark.stillPushes, bark.callSound == Ringtone.system else { return nil }
        return "Bark 用不了 iPhone 的铃声，会响「\(kind.label(Ringtone.defaultCall))」"
    }

    /// One tap chooses the sound and plays it once. Offline it only plays.
    private func row(_ sound: String, selected: Bool) -> some View {
        Button {
            if !model.isOffline { Task { await store.setBarkSound(sound, call: kind == .call) } }
            preview.play(sound, model: model)
        } label: {
            HStack {
                Text(verbatim: kind.label(sound)).foregroundStyle(Color.primary)
                Spacer()
                if selected { Image(systemName: "checkmark").accessibilityHidden(true) }
            }
            .contentShape(Rectangle())
        }
        .accessibilityAddTraits(selected ? .isSelected : [])
        .disabled(model.isOffline && (SoundPreview.file(sound) == nil || !canPreview))
    }
}
