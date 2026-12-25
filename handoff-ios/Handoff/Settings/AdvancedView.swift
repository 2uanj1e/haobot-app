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
                Text("在通话页面和通话记录里标出对方声音的编码和采样率，例如 EVS · 32 kHz")
            }
            Section {
                NavigationLink("日志", value: SettingsPage.log)
            } footer: {
                Text("家里的号小助最近做了什么、出过什么问题")
            }
        }
        .listStyle(.insetGrouped)
        .navigationTitle("高级")
        .navigationBarTitleDisplayMode(.inline)
        .modifier(PageFeedback())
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
        .refreshable { if !model.isOffline { await store.load() } }
        .modifier(PageFeedback())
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
                Text(event.at.formatted(date: .abbreviated, time: .shortened))
                    .font(.subheadline)
                    .foregroundStyle(.secondary)
                Text(verbatim: event.displayText)
            }
        }
        .accessibilityElement(children: .combine)
    }
}
