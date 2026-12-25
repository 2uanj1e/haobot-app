import HandoffKit
import SwiftUI

/// Whether the computer at home or the module makes this card's calls.
struct VoiceLineSection: View {
    @Environment(AppModel.self) private var model
    @State private var asked: VoiceLine?
    let library: Library
    let card: Card
    let voice: CardVoice
    let store: CardStore

    private var blocked: Bool {
        model.isOffline || !voice.blocked.isEmpty || store.switchingLine
    }

    var body: some View {
        Section {
            ForEach(VoiceLine.allCases, id: \.self) { line in
                Button { if line != voice.line { asked = line } } label: {
                    HStack {
                        Text(line.name).foregroundStyle(Color.primary)
                        Spacer(minLength: 8)
                        if line == voice.line {
                            if voice.label != "正常" { Text(voice.label).foregroundStyle(.secondary) }
                            Image(systemName: "checkmark").foregroundStyle(Color.accentColor).accessibilityHidden(true)
                        }
                    }
                    .contentShape(Rectangle())
                }
                .buttonStyle(.plain)
                .disabled(blocked && line != voice.line)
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
            VStack(alignment: .leading, spacing: 4) {
                if !voice.detail.isEmpty {
                    Text(verbatim: voice.detail + (voice.since.map { "（\(start($0)) 开始）" } ?? ""))
                }
                if voice.state == .switching {
                    Text("正在切换，一般要一两分钟")
                } else if !model.isOffline, !voice.blocked.isEmpty {
                    Text(verbatim: voice.blocked)
                }
                OfflineEditFooter(text: voice.detail.isEmpty ? "走主机声音更清楚；主机登记不上时，可以先改成走模组。" : nil)
            }
        }
        .headerProminence(.increased)
        .alert((asked == voice.line ? "再试一次" : "改成") + (asked?.name ?? "") + "？",
               isPresented: Binding(get: { asked != nil }, set: { if !$0 { asked = nil } }), presenting: asked) { line in
            Button(line == voice.line ? "再试一次" : "切换") { change(line) }.disabled(blocked)
            Button("取消", role: .cancel) {}
        } message: { line in
            Text(line.cost)
        }
        .onChange(of: card.id) { asked = nil }
        .onChange(of: model.isOffline) { if model.isOffline { asked = nil } }
    }

    private func start(_ date: Date) -> String {
        date.formatted(date: Calendar.current.isDateInToday(date) ? .omitted : .abbreviated, time: .shortened)
    }

    private func change(_ line: VoiceLine) {
        Task {
            if await store.setLine(line) { await model.run { try await library.sync(.status) } }
        }
    }
}
