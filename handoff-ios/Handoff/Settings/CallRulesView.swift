import HandoffKit
import SwiftUI

struct CallRulesView: View {
    private enum Editor: Hashable { case add, edit(String) }

    @Environment(AppModel.self) private var model
    @Environment(\.dynamicTypeSize) private var typeSize
    /// What the system leaves beside its own arrows, as in the rows above.
    @ScaledMetric(relativeTo: .body) private var chevronMargin = 2.0
    @Environment(\.scenePhase) private var scenePhase
    @State private var editor: Editor?
    @State private var saving = false
    let store: CallRulesStore
    /// Nil until it is loaded.
    let assistant: AssistantSettings?

    private var readOnly: Bool { model.isOffline || saving }

    var body: some View {
        List {
            if let rules = store.rules {
                declineSection(rules)
                quietSection(rules)
                numberSection(rules)
            } else {
                Section {
                    if model.isOffline {
                        Text("连上家里才能看").foregroundStyle(.secondary)
                    } else if let notice = store.notice {
                        Text(verbatim: notice).foregroundStyle(.secondary)
                        Button("再试一次") { Task { await store.load() } }
                    } else {
                        ProgressView()
                    }
                }
            }
        }
        .listStyle(.insetGrouped)
        .navigationTitle("来电处理")
        .navigationBarTitleDisplayMode(.inline)
        .navigationDestination(item: $editor) { target in
            switch target {
            case .add: RuleEditor(store: store, number: nil, assistant: assistant)
            case .edit(let number): RuleEditor(store: store, number: number, assistant: assistant)
            }
        }
        .task(id: scenePhase) { if scenePhase == .active { await reload() } }
        .onReceive(NotificationCenter.default.publisher(for: .focusQuietDidChange)) { _ in
            if scenePhase == .active { Task { await reload() } }
        }
        .refreshable { await reload() }
        .modifier(PageFeedback.settings)
    }

    private func declineSection(_ rules: CallRules) -> some View {
        let obstacle = rules.decline == "assistant" ? assistant?.obstacle : nil
        return Section {
            ForEach(["assistant", "hangup"], id: \.self) { choice in
                let selected = rules.decline == choice
                Button {
                    update { $0.decline = choice }
                } label: {
                    HStack {
                        Text(choice == "assistant" ? "交给 AI 问清来意" : "直接挂断")
                            .fixedSize(horizontal: false, vertical: true)
                            .foregroundStyle(model.isOffline ? Color.secondary : .primary)
                        Spacer()
                        if selected {
                            Image(systemName: "checkmark").foregroundStyle(Color.accentColor).accessibilityHidden(true)
                        }
                    }
                    .contentShape(Rectangle())
                }
                .accessibilityAddTraits(selected ? .isSelected : [])
                .disabled(readOnly)
            }
            if obstacle != nil {
                Button("去设置 AI 代接") { model.settingsPath.append(.assistant) }
                    .disabled(model.isOffline)
            }
        } header: {
            Text("拒接时")
        } footer: {
            if let obstacle { Text("\(obstacle)，现在拒接会直接挂断").foregroundStyle(Color.warningOrange) }
        }
    }

    private func quietSection(_ rules: CallRules) -> some View {
        Section {
            TimelineView(.periodic(from: .now, by: 1)) { clock in
                quietNow(rules.quietState(clock.date), now: clock.date)
            }
            Group {
                Toggle("每天定时", isOn: Binding(get: { rules.quiet.enabled }, set: { enabled in
                    update { $0.quiet.enabled = enabled }
                }))
                if rules.quiet.enabled {
                    timePicker("从", rules.quiet, \.from)
                    timePicker("到", rules.quiet, \.to)
                }
            }
            .disabled(readOnly)
            NavigationLink("跟随 iPhone 专注模式", value: SettingsPage.followFocus)
        } header: {
            Text("免打扰")
        } footer: {
            Text((BeijingTime.isLocal(at: .now) ? "" : "按北京时间。") + "来电不响，AI 能接就直接接，接不了算未接")
                .fixedSize(horizontal: false, vertical: true)
        }
    }

    private func quietNow(_ state: CallRules.QuietState?, now: Date) -> some View {
        let temporary = state?.source == .focus || state?.source == .manual
        let toggle = Button(temporary ? "结束免打扰" : state == nil ? "现在开始免打扰" : "到点后也继续免打扰") {
            save { await store.setQuietNow(!temporary) }
        }
        .disabled(readOnly)
        .accessibilityIdentifier("quiet.toggle")
        return Group {
            if let state {
                VStack(alignment: .leading, spacing: 6) {
                    Text(quietStatus(state))
                        .accessibilityIdentifier("quiet.status")
                    Text(quietDeadline(state, now: now))
                        .font(.subheadline).foregroundStyle(.secondary)
                    // Borderless, so that a tap on the status above does nothing.
                    toggle
                        .buttonStyle(.borderless)
                        .frame(minHeight: 44)
                }
                .fixedSize(horizontal: false, vertical: true)
            } else {
                toggle
            }
        }
    }

    private func timePicker(_ title: String, _ quiet: CallRules.Quiet,
                            _ key: WritableKeyPath<CallRules.Quiet, String>) -> some View {
        DatePicker(title, selection: Binding(
            get: { BeijingTime.date(quiet[keyPath: key]) },
            set: { value in update { $0.quiet[keyPath: key] = BeijingTime.string(value) } }
        ), displayedComponents: .hourAndMinute)
        .datePickerStyle(.compact)
        .environment(\.timeZone, BeijingTime.zone)
    }

    private func quietDeadline(_ state: CallRules.QuietState, now: Date) -> String {
        guard let until = state.until else { return "直到手动结束" }
        let latest = state.source == .focus
        guard BeijingTime.isLocal(at: until) else {
            return (latest ? "最迟至北京时间 " : "至北京时间 ") + BeijingTime.deadline.string(from: until)
        }
        return (latest ? "最晚到" : "到") + BeijingTime.spoken(until, now: now)
    }

    private func quietStatus(_ state: CallRules.QuietState) -> String {
        switch state.source {
        case .focus: "正在免打扰，跟着专注模式"
        case .manual: "正在免打扰，手动开的"
        case .schedule: "正在免打扰，按时间段"
        }
    }

    private func numberSection(_ rules: CallRules) -> some View {
        Section("号码规则") {
            // A pending PUT may briefly contain two copies of a number
            // before the server rejects a duplicate and the store rolls back.
            ForEach(Array(rules.rules.enumerated()), id: \.offset) { _, rule in
                Button { editor = .edit(rule.number) } label: {
                    ruleRow(rule)
                }
                .buttonStyle(.plain)
                .disabled(readOnly)
                .swipeActions(edge: .trailing, allowsFullSwipe: false) {
                    if !readOnly {
                        Button("删除", role: .destructive) {
                            update { $0.rules.removeAll { $0 == rule } }
                        }
                    }
                }
            }
            Button("添加号码规则") { editor = .add }
                .disabled(readOnly)
        }
    }

    private func ruleRow(_ rule: CallRules.Rule) -> some View {
        let layout = typeSize.isAccessibilitySize
            ? AnyLayout(VStackLayout(alignment: .leading, spacing: 3))
            : AnyLayout(HStackLayout(spacing: 12))
        let number = rule.number.isEmpty ? "隐藏号码" : phoneText(rule.number)
        let name = rule.number.isEmpty ? number : model.names.name(rule.number, server: nil)
        let details = [name == number ? "" : number, rule.note].filter { !$0.isEmpty }.joined(separator: " · ")
        return HStack(spacing: 10) {
            layout {
                VStack(alignment: .leading, spacing: 3) {
                    Text(verbatim: name)
                    if !details.isEmpty {
                        Text(verbatim: details).font(.subheadline).foregroundStyle(.secondary)
                    }
                }
                .frame(maxWidth: .infinity, alignment: .leading)
                Text(rule.action.title).foregroundStyle(.secondary)
            }
            Image(systemName: "chevron.forward").font(.footnote.weight(.semibold)).foregroundStyle(.tertiary)
                .padding(.trailing, chevronMargin)
                .accessibilityHidden(true)
        }
        .fixedSize(horizontal: false, vertical: true)
        .contentShape(Rectangle())
        .accessibilityElement(children: .combine)
    }

    private func reload() async {
        guard !readOnly else { return }
        await store.load()
        if store.rules != nil, let notice = store.notice { model.showToast(notice) }
    }

    private func update(_ change: (inout CallRules) -> Void) {
        guard !readOnly, var next = store.rules else { return }
        change(&next)
        guard next != store.rules else { return }
        save { await store.save(next) }
    }

    private func save(_ operation: @escaping @MainActor () async -> Void) {
        guard !readOnly else { return }
        saving = true
        Task {
            await operation()
            saving = false
            if let notice = store.notice { model.showToast(notice) }
        }
    }
}

/// How to have a Focus mode of the iPhone turn quiet hours on and off.
struct FollowFocusView: View {
    @Environment(\.openURL) private var openURL

    var body: some View {
        List {
            Section {
                Text("1. 在「快捷指令」的「自动化」中点 ＋，选择「睡眠」「勿扰模式」或「工作」等专注模式。")
                Text("2. 选「打开时」和「立即运行」，添加「设置来电免打扰」，设为「开」。")
                Text("3. 为同一模式再建一条，选「关闭时」和「立即运行」，将同一操作设为「关」。")
                // Not ShortcutsLink: it calls this app by its product name, Handoff.
                Button("打开快捷指令") {
                    if let url = URL(string: "shortcuts://") { openURL(url) }
                }
                .accessibilityIdentifier("quiet.shortcuts")
            } footer: {
                Text("万一没跟着关，最多 16 小时后自动结束")
            }
        }
        .listStyle(.insetGrouped)
        .navigationTitle("跟随 iPhone 专注模式")
        .navigationBarTitleDisplayMode(.inline)
        .modifier(PageFeedback(offline: nil))
    }
}

// Anchor the clock to one ordinary date in Shanghai. The gateway stores
// only HH:mm, independent of the phone's current zone and calendar.
private enum BeijingTime {
    static let zone = TimeZone(identifier: "Asia/Shanghai")!

    /// The phone's own clock shows the same time, so there is no need to name the zone.
    static func isLocal(at date: Date) -> Bool {
        TimeZone.current.secondsFromGMT(for: date) == zone.secondsFromGMT(for: date)
    }

    /// Follows 「到」: the clock alone for today, the date only after tomorrow.
    static func spoken(_ date: Date, now: Date) -> String {
        switch calendar.dateComponents([.day], from: calendar.startOfDay(for: now), to: calendar.startOfDay(for: date)).day {
        case 0: " " + string(date)
        case 1: "明天 " + string(date)
        default: " " + deadline.string(from: date)
        }
    }

    static let deadline: DateFormatter = {
        let formatter = DateFormatter()
        formatter.locale = Locale(identifier: "zh_CN")
        formatter.timeZone = zone
        formatter.dateFormat = "M月d日 HH:mm"
        return formatter
    }()
    static let calendar: Calendar = {
        var value = Calendar(identifier: .gregorian)
        value.timeZone = zone
        return value
    }()

    static func date(_ time: String) -> Date {
        let components = DateComponents(year: 2001, month: 1, day: 1,
                                        hour: Int(time.prefix(2)), minute: Int(time.suffix(2)))
        return calendar.date(from: components) ?? .now
    }

    static func string(_ date: Date) -> String {
        String(format: "%02d:%02d", calendar.component(.hour, from: date), calendar.component(.minute, from: date))
    }
}
