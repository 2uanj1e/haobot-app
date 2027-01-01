import HandoffKit
import SwiftUI

struct RecordingRetentionView: View {
    @Environment(AppModel.self) private var model
    @State private var busy = false
    @State private var preview: RecordingPreview?
    let store: SettingsStore

    var body: some View {
        List {
            if let current = store.assistant?.keepDays {
                Section {
                    ForEach(RecordingRetention.options(current: current), id: \.self) { days in
                        Button {
                            select(days)
                        } label: {
                            HStack {
                                Text(RecordingRetention.label(days)).foregroundStyle(Color.primary)
                                Spacer()
                                if current == days {
                                    Image(systemName: "checkmark").accessibilityHidden(true)
                                }
                            }
                            .contentShape(Rectangle())
                        }
                        .accessibilityAddTraits(current == days ? .isSelected : [])
                        .disabled(model.isOffline || busy)
                    }
                } footer: {
                    if let usage = store.recordingUsage { Text(verbatim: usage.label) }
                }
            }
        }
        .navigationTitle("录音保留几天")
        .navigationBarTitleDisplayMode(.inline)
        .toolbar {
            if busy { ToolbarItem(placement: .topBarTrailing) { ProgressView() } }
        }
        .task(id: model.link) {
            if !model.isOffline { await store.loadRecordingUsage() }
        }
        .onChange(of: model.isOffline) { preview = nil }
        .onChange(of: model.callPage) { if model.callPage != nil { preview = nil } }
        .alert("缩短录音保留期限？",
               isPresented: Binding(get: { preview != nil }, set: { if !$0 { preview = nil } }), presenting: preview) { plan in
            Button("删除并更改", role: .destructive) { select(plan.keepDays, confirming: plan) }
            Button("取消", role: .cancel) {}
        } message: { plan in
            Text(verbatim: plan.message)
        }
        .modifier(PageFeedback.settings)
    }

    private func select(_ days: Int, confirming plan: RecordingPreview? = nil) {
        guard !busy, !model.isOffline, let current = store.assistant?.keepDays, current != days else { return }
        busy = true
        Task {
            defer { busy = false }
            var confirmed = plan
            if plan == nil && RecordingRetention.shortens(from: current, to: days) {
                do {
                    let result = try await store.recordingPreview(days: days)
                    guard !model.isOffline, model.callPage == nil, store.assistant?.keepDays == current else { return }
                    guard !result.deletes else {
                        preview = result
                        return
                    }
                    // Nothing goes now, so there is nothing to ask. The gateway
                    // still refuses if a recording has grown old enough meanwhile.
                    confirmed = result
                } catch {
                    if !model.isOffline, let text = operationErrorText(error) {
                        model.showToast(text)
                        if case APIError.rejected = error { await store.load() }
                    }
                    return
                }
            }
            guard !model.isOffline else { return }
            let saved = await store.saveRetention(days, confirming: confirmed)
            if !saved && !model.isOffline { await store.load() }
        }
    }
}
