import HandoffKit
import SwiftUI

extension CallRules.Action {
    var title: String {
        switch self {
        case .ring: "只响铃"
        case .assistant: "交给 AI"
        case .hangup: "直接挂断"
        }
    }

    var explanation: String? {
        switch self {
        case .ring: "AI 不自动接。免打扰时也不会响"
        case .assistant: "来电不响，AI 直接接；接不了算未接"
        case .hangup: nil
        }
    }
}

extension CallRules {
    func rule(for number: String) -> Rule? {
        let key = Self.ruleNumber(number)
        return rules.first { Self.ruleNumber($0.number) == key }
    }

    // Match callrules.Clean. Only mainland mobile numbers lose the country
    // prefix. phoneText is for display and treats other prefixes differently.
    static func ruleNumber(_ number: String) -> String {
        let digits = number.filter { !$0.isWhitespace && !"-()".contains($0) }
        for prefix in ["+86", "0086"] where digits.hasPrefix(prefix) {
            let rest = digits.dropFirst(prefix.count)
            if rest.wholeMatch(of: /1[3-9][0-9]{9}/) != nil { return String(rest) }
        }
        return digits
    }
}

struct RuleEditor: View {
    @Environment(AppModel.self) private var model
    @Environment(\.dismiss) private var dismiss
    @Environment(\.dynamicTypeSize) private var typeSize
    let store: CallRulesStore
    private let startsBlank: Bool
    private let assistant: AssistantSettings?
    @State private var original: CallRules.Rule?
    @State private var draft: CallRules.Rule
    @State private var hidden: Bool
    @State private var saving = false
    @State private var failure = "没能保存"
    @State private var error: String?
    @FocusState private var editsNumber: Bool

    // nil starts a blank rule. An empty incoming number means a hidden caller.
    // Without the assistant's settings nothing is said about whether it can answer.
    init(store: CallRulesStore, number: String?, assistant: AssistantSettings? = nil) {
        self.store = store
        self.assistant = assistant
        startsBlank = number == nil
        let key = number.map(CallRules.ruleNumber)
        let existing = key.flatMap { store.rules?.rule(for: $0) }
        _original = State(initialValue: existing)
        _draft = State(initialValue: existing ?? .init(number: key ?? "", action: .ring, note: ""))
        _hidden = State(initialValue: key == "")
    }

    private var rule: CallRules.Rule {
        var value = draft
        value.number = hidden ? "" : CallRules.ruleNumber(value.number)
        value.note = value.note.trimmingCharacters(in: .whitespacesAndNewlines)
        return value
    }

    private var canSave: Bool {
        !saving && !model.isOffline && store.rules != nil && rule != original &&
            (hidden || !rule.number.isEmpty) && rule.note.unicodeScalars.count <= 40
    }

    var body: some View {
        List {
            Section {
                if !hidden {
                    TextField("号码", text: $draft.number)
                        .keyboardType(.phonePad)
                        .textContentType(.telephoneNumber)
                        .focused($editsNumber)
                        .accessibilityIdentifier("rule.number")
                }
                Toggle("隐藏号码的来电", isOn: $hidden)
            }
            .disabled(model.isOffline || saving)
            Section {
                if typeSize.isAccessibilitySize {
                    actions.pickerStyle(.inline)
                } else {
                    actions.pickerStyle(.segmented)
                }
            } header: {
                Text("来电时")
            } footer: {
                if draft.action == .assistant, let obstacle = assistant?.obstacle {
                    Text("\(obstacle)，这个号码打来不响，算未接").foregroundStyle(Color.warningOrange)
                } else if let explanation = draft.action.explanation {
                    Text(explanation)
                }
            }
            .disabled(model.isOffline || saving)
            Section {
                TextField("备注", text: $draft.note, axis: .vertical)
                    .disabled(model.isOffline || saving)
            } footer: {
                if rule.note.unicodeScalars.count > 40 { Text("最多 40 个字").foregroundStyle(.red) }
            }
            if original != nil {
                Section {
                    Button("删除规则", role: .destructive, action: remove)
                        .disabled(model.isOffline || saving)
                }
            }
        }
        .listStyle(.insetGrouped)
        .scrollDismissesKeyboard(.immediately)
        .navigationTitle(original == nil ? "添加规则" : "编辑规则")
        .navigationBarTitleDisplayMode(.inline)
        .navigationBarBackButtonHidden(true)
        .toolbar {
            ToolbarItem(placement: .cancellationAction) {
                Button("取消") { dismiss() }.disabled(saving)
            }
            ToolbarItem(placement: .confirmationAction) {
                Button("保存", action: save).disabled(!canSave)
            }
        }
        .onAppear { if startsBlank && !model.isOffline { editsNumber = true } }
        .alert(failure, isPresented: Binding(
            get: { error != nil }, set: { if !$0 { error = nil } }
        ), presenting: error) { _ in
            Button("知道了") { error = nil }
        } message: { text in
            Text(verbatim: text)
        }
        .modifier(PageFeedback.settings)
    }

    private var actions: some View {
        Picker("规则", selection: $draft.action) {
            ForEach([CallRules.Action.ring, .assistant, .hangup], id: \.self) { action in
                Text(action.title).tag(action)
            }
        }
        .labelsHidden()
    }

    private func save() {
        guard canSave else { return }
        failure = "没能保存"
        commit { rules in
            if let original {
                guard let index = rules.firstIndex(of: original) else { return false }
                rules[index] = rule
            } else {
                rules.append(rule)
            }
            return true
        }
    }

    private func remove() {
        failure = "没能删除"
        commit { rules in
            guard let original, let index = rules.firstIndex(of: original) else { return false }
            rules.remove(at: index)
            return true
        }
    }

    /// The change says whether it found the rule as it was when this page opened.
    private func commit(_ change: (inout [CallRules.Rule]) -> Bool) {
        guard !saving, !model.isOffline, var next = store.rules else { return }
        guard change(&next.rules) else {
            error = "这条规则已经改过，请重新打开"
            return
        }
        saving = true
        Task {
            await store.save(next)
            saving = false
            if let notice = store.notice { error = notice }
            else { dismiss() }
        }
    }
}
