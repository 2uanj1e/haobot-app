import HandoffKit
import SwiftUI

/// What only helps to look into how the calls and the gateway work.
struct AdvancedView: View {
    @AppStorage(CallSound.preference) private var showsCallSound = false

    var body: some View {
        List {
            Section {
                Toggle("显示通话编码", isOn: $showsCallSound)
                    .accessibilityIdentifier("settings.callSound")
            } footer: {
                Text("例如 EVS · 32 kHz")
            }
            Section {
                NavigationLink("日志", value: SettingsPage.log)
            }
        }
        .listStyle(.insetGrouped)
        .navigationTitle("高级")
        .navigationBarTitleDisplayMode(.inline)
        .modifier(PageFeedback(offline: nil))
    }
}

/// The gateway's latest events.
struct LogView: View {
    @Environment(AppModel.self) private var model
    let store: SettingsStore

    var body: some View {
        List {
            Section {
                if store.hasLoadedEvents {
                    if store.events.isEmpty { Text("还没有记录").foregroundStyle(.secondary) }
                    ForEach(store.events) { event in row(event) }
                } else {
                    MissingSetting(store: store)
                }
            }
        }
        .listStyle(.insetGrouped)
        .navigationTitle("日志")
        .navigationBarTitleDisplayMode(.inline)
        .task(id: model.link) { if !model.isOffline { await store.loadEvents() } }
        .refreshable { if !model.isOffline { await store.loadEvents() } }
        .modifier(PageFeedback(offline: "连不上家里"))
    }

    private func row(_ event: LogEvent) -> some View {
        HStack(alignment: .firstTextBaseline) {
            if event.level == "warn" {
                Image(systemName: "exclamationmark.triangle.fill").foregroundStyle(.orange)
                    .accessibilityLabel("警告")
            } else if event.level == "error" {
                Image(systemName: "exclamationmark.circle.fill").foregroundStyle(.red)
                    .accessibilityLabel("错误")
            }
            VStack(alignment: .leading, spacing: 4) {
                Text(threadTimeText(event.at, now: .now))
                    .font(.subheadline)
                    .foregroundStyle(.secondary)
                Text(verbatim: event.displayText)
            }
        }
        .accessibilityElement(children: .combine)
    }
}
