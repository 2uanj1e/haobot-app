import HandoffKit
import SwiftUI

extension CallRules.Action {
    var title: String {
        switch self {
        case .ring: "始终响铃"
        case .assistant: "交给 AI"
        case .hangup: "直接挂断"
        }
    }

    var explanation: String {
        switch self {
        case .ring: "AI 不会自动接这个号码的来电。免打扰时仍然静音。"
        case .assistant: "AI 能接时就直接接听，不等响铃。"
        case .hangup: "这个号码来电时直接挂断，通话记录里会写明原因。"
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
    @State private var original: CallRules.Rule?
    @State private var draft: CallRules.Rule
    @State private var hidden: Bool
    @State private var saving = false
    @State private var error: String?

    // nil starts a blank rule. An empty incoming number means a hidden caller.
    init(store: CallRulesStore, number: String?) {
        self.store = store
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
                let layout = typeSize.isAccessibilitySize
                    ? AnyLayout(VStackLayout(alignment: .leading, spacing: 12))
                    : AnyLayout(HStackLayout(spacing: 12))
                layout {
                    if !hidden {
                        TextField("号码", text: $draft.number)
                            .keyboardType(.phonePad)
                            .textContentType(.telephoneNumber)
                            .accessibilityIdentifier("rule.number")
                    }
                    Toggle("隐藏号码", isOn: $hidden)
                        .fixedSize(horizontal: !typeSize.isAccessibilitySize, vertical: true)
                }
                .disabled(model.isOffline || saving)
            } footer: {
                OfflineEditFooter()
            }
            Section {
                if typeSize.isAccessibilitySize {
                    actions.pickerStyle(.inline)
                } else {
                    actions.pickerStyle(.segmented)
                }
            } header: {
                Text("来电时")
            } footer: {
                Text(draft.action.explanation)
            }
            .disabled(model.isOffline || saving)
            Section {
                TextField("备注", text: $draft.note, axis: .vertical)
                    .disabled(model.isOffline || saving)
            } footer: {
                Text("最多 40 个字")
                    .foregroundStyle(rule.note.unicodeScalars.count > 40 ? Color.red : .secondary)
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
        .alert("没能保存", isPresented: Binding(
            get: { error != nil }, set: { if !$0 { error = nil } }
        ), presenting: error) { _ in
            Button("知道了") { error = nil }
        } message: { text in
            Text(verbatim: text)
        }
        .modifier(PageFeedback())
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
        guard canSave, var next = store.rules else { return }
        if let original {
            guard let index = next.rules.firstIndex(of: original) else {
                error = "这条规则已经改过，请重新打开"
                return
            }
            next.rules[index] = rule
        } else {
            next.rules.append(rule)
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
