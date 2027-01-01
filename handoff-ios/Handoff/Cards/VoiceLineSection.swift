import HandoffKit
import SwiftUI

/// Whether the computer at home or the module makes this card's calls.
struct VoiceLineSection: View {
    @Environment(AppModel.self) private var model
    @Environment(\.dynamicTypeSize) private var typeSize
    @State private var asked: VoiceLine?
    let library: Library
    let card: Card
    let voice: CardVoice
    let store: CardStore

    private var blocked: Bool {
        model.isOffline || !voice.blocked.isEmpty || store.switchingLine
    }

    var body: some View {
        let layout = typeSize.isAccessibilitySize
            ? AnyLayout(VStackLayout(alignment: .leading, spacing: 3))
            : AnyLayout(HStackLayout(spacing: 8))
        Section {
            ForEach(VoiceLine.allCases, id: \.self) { line in
                Button { if line != voice.line { asked = line } } label: {
                    HStack {
                        layout {
                            VStack(alignment: .leading, spacing: 3) {
                                Text(line.name).foregroundStyle(Color.primary)
                                Text(line.hint).font(.subheadline).foregroundStyle(.secondary).accessibilityHidden(true)
                            }
                            .frame(maxWidth: .infinity, alignment: .leading)
                            if let word = exception(line) {
                                Text(word).foregroundStyle(voice.state == .down ? Color.red : .warningOrange)
                            }
                        }
                        if line == voice.line {
                            Image(systemName: "checkmark").foregroundStyle(Color.accentColor).accessibilityHidden(true)
                        }
                    }
                    .contentShape(Rectangle())
                }
                .buttonStyle(.plain)
                .disabled(blocked && line != voice.line)
                .accessibilityHint(line.hint)
                .accessibilityAddTraits(line == voice.line ? .isSelected : [])
            }
            if voice.canRetry, let line = voice.line {
                // A host line that didn't register starts afresh; otherwise the module has to restart.
                Button("再试一次") { if voice.using == .host { change(line) } else { asked = line } }
                    .disabled(blocked)
            }
        } header: {
            Text("通话线路")
        } footer: {
            let whyBlocked = model.isOffline ? "" : voice.blocked
            if voice.state == .switching {
                // What home says now is only that the module is restarting.
                Text("正在切换，一般要一两分钟")
            } else if !voice.detail.isEmpty || !whyBlocked.isEmpty {
                VStack(alignment: .leading, spacing: 4) {
                    if !voice.detail.isEmpty {
                        Text(verbatim: voice.detail + (voice.since.map { "（\(start($0)) 开始）" } ?? ""))
                    }
                    if !whyBlocked.isEmpty { Text(verbatim: whyBlocked) }
                }
            }
        }
        .alert(question, isPresented: Binding(get: { asked != nil }, set: { if !$0 { asked = nil } }), presenting: asked) { line in
            Button(line == voice.line ? "再试一次" : "切换") { change(line) }.disabled(blocked)
            Button("取消", role: .cancel) {}
        } message: { line in
            Text(line.cost)
        }
        .onChange(of: card.id) { asked = nil }
        .onChange(of: model.isOffline) { if model.isOffline { asked = nil } }
    }

    /// What is out of the ordinary about the line. A line that works needs no word.
    private func exception(_ line: VoiceLine) -> String? {
        guard let chosen = voice.line else { return nil }
        switch voice.state {
        case .down, .switching, .starting: return line == chosen ? voice.label : nil
        // The host's line could not start, so the module fills in for it.
        case .ok: return line == voice.using && line != chosen ? "暂时在用" : nil
        case .off: return nil
        }
    }

    private var question: String {
        asked == voice.line ? "重启模组再试一次？" : "改成\(asked?.name ?? "")？"
    }

    private func start(_ date: Date) -> String {
        date.formatted(date: Calendar.current.isDateInToday(date) ? .omitted : .abbreviated, time: .shortened)
    }

    private func change(_ line: VoiceLine) {
        let again = line == voice.line
        Task {
            guard await store.setLine(line) else { return }
            // It may fail again so soon that the page never seems to change.
            if again { model.showToast("正在重试") }
            await model.run { try await library.sync(.status) }
        }
    }
}
