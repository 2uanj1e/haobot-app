import AppIntents
import HandoffKit
import SwiftUI

struct CallRulesView: View {
    private enum Editor: Hashable { case add, edit(String) }

    @Environment(AppModel.self) private var model
    @Environment(\.dynamicTypeSize) private var typeSize
    @Environment(\.scenePhase) private var scenePhase
    @State private var editor: Editor?
    @State private var saving = false
    let store: CallRulesStore
    let assistantEnabled: Bool?

    private var readOnly: Bool { model.isOffline || saving }

    var body: some View {
        List {
            if let rules = store.rules {
                declineSection(rules)
                quietSection(rules)
                focusSection(rules)
                numberSection(rules)
            } else {
                Section {
                    if model.isOffline {
                        Text("未连接").foregroundStyle(.secondary)
                    } else if let notice = store.notice {
                        Text(verbatim: notice).foregroundStyle(.secondary)
                        Button("再试一次") { Task { await store.load() } }
                    } else {
                        ProgressView()
                    }
                } footer: {
                    OfflineEditFooter()
                }
            }
        }
        .listStyle(.insetGrouped)
        .navigationTitle("来电处理")
        .navigationBarTitleDisplayMode(.inline)
        .toolbar {
            ToolbarItem(placement: .topBarTrailing) {
                Button("添加") { editor = .add }
                    .disabled(readOnly || store.rules == nil)
            }
        }
        .navigationDestination(item: $editor) { target in
            switch target {
            case .add: RuleEditor(store: store, number: nil)
            case .edit(let number): RuleEditor(store: store, number: number)
            }
        }
        .task(id: scenePhase) { if scenePhase == .active { await reload() } }
        .onReceive(NotificationCenter.default.publisher(for: .focusQuietDidChange)) { _ in
            if scenePhase == .active { Task { await reload() } }
        }
        .refreshable { await reload() }
        .modifier(PageFeedback())
    }

    private func declineSection(_ rules: CallRules) -> some View {
        Section {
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
        } header: {
            Text("拒接时")
        } footer: {
            OfflineEditFooter(text: assistantEnabled == false ? "AI 接听没有打开，拒接会直接挂断" : nil)
        }
    }

    private func quietSection(_ rules: CallRules) -> some View {
        Section {
            Toggle("免打扰", isOn: Binding(get: { rules.quiet.enabled }, set: { enabled in
                update { $0.quiet.enabled = enabled }
            }))
            if rules.quiet.enabled {
                timePicker("从", rules.quiet, \.from)
                timePicker("到", rules.quiet, \.to)
            }
        } footer: {
            Text("按北京时间。这段时间来电不响，AI 能接就直接接，接不了算未接。")
                .fixedSize(horizontal: false, vertical: true)
        }
        .disabled(readOnly)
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

    private func focusSection(_ rules: CallRules) -> some View {
        Section {
            TimelineView(.periodic(from: .now, by: 1)) { clock in
                let state = rules.quietState(clock.date)
                let temporary = state?.source == .focus || state?.source == .manual
                VStack(alignment: .leading, spacing: 6) {
                    if model.isOffline {
                        Text("未连接，按上次同步的规则显示").font(.footnote).foregroundStyle(.secondary)
                    }
                    Text(quietStatus(state))
                        .fixedSize(horizontal: false, vertical: true)
                        .accessibilityIdentifier("quiet.status")
                    if let state {
                        Text(quietDeadline(state))
                            .font(.subheadline).foregroundStyle(.secondary)
                            .fixedSize(horizontal: false, vertical: true)
                    }
                    Button(temporary ? "结束免打扰" : "现在开始免打扰") {
                        save { await store.setQuietNow(!temporary) }
                    }
                    .buttonStyle(.borderless)
                    .fixedSize(horizontal: false, vertical: true)
                    .frame(minHeight: 44)
                    .disabled(readOnly)
                    .accessibilityIdentifier("quiet.toggle")
                    if state?.source == .schedule {
                        Text("手动开启后，时间段结束时仍会免打扰。")
                            .font(.footnote).foregroundStyle(.secondary)
                            .fixedSize(horizontal: false, vertical: true)
                    }
                }
            }
            VStack(alignment: .leading, spacing: 8) {
                Text("添加到快捷指令").font(.headline)
                Text("1. 在「快捷指令」的「自动化」中点 ＋，选择「睡眠」「勿扰模式」或「工作」等专注模式。")
                Text("2. 选「打开时」和「立即运行」，添加「号码托管免打扰」，设为「开」。")
                Text("3. 为同一模式再建一条，选「关闭时」和「立即运行」，将同一操作设为「关」。")
                ShortcutsLink()
                    .accessibilityLabel("添加到快捷指令")
                    .accessibilityIdentifier("quiet.shortcuts")
            }
            .font(.subheadline)
            .fixedSize(horizontal: false, vertical: true)
        } header: {
            Text("跟随手机专注模式")
        } footer: {
            Text("快捷指令开启的免打扰最多持续 16 小时。结束后按上方时间段执行。")
                .fixedSize(horizontal: false, vertical: true)
        }
    }

    private func quietDeadline(_ state: CallRules.QuietState) -> String {
        guard let until = state.until else { return "直到手动结束" }
        let prefix = state.source == .focus ? "最迟至北京时间 " : "至北京时间 "
        return prefix + BeijingTime.deadline.string(from: until)
    }

    private func quietStatus(_ state: CallRules.QuietState?) -> String {
        switch state?.source {
        case .focus: "现在免打扰中，来源：专注模式"
        case .manual: "现在免打扰中，来源：手动"
        case .schedule: "现在免打扰中，来源：时间段"
        case nil: "现在未开启免打扰"
        }
    }

    private func numberSection(_ rules: CallRules) -> some View {
        Section("号码规则") {
            if rules.rules.isEmpty {
                Text("还没有号码规则").foregroundStyle(.secondary)
            }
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
        }
    }

    private func ruleRow(_ rule: CallRules.Rule) -> some View {
        let layout = typeSize.isAccessibilitySize
            ? AnyLayout(VStackLayout(alignment: .leading, spacing: 3))
            : AnyLayout(HStackLayout(spacing: 12))
        return layout {
            VStack(alignment: .leading, spacing: 3) {
                Text(verbatim: rule.number.isEmpty ? "隐藏号码" : phoneText(rule.number))
                if !rule.note.isEmpty {
                    Text(verbatim: rule.note).font(.subheadline).foregroundStyle(.secondary)
                }
            }
            .frame(maxWidth: .infinity, alignment: .leading)
            Text(rule.action.title).foregroundStyle(.secondary)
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

// Anchor the clock to one ordinary date in Shanghai. The gateway stores
// only HH:mm, independent of the phone's current zone and calendar.
private enum BeijingTime {
    static let zone = TimeZone(identifier: "Asia/Shanghai")!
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
