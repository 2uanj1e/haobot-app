import HandoffKit
import SwiftUI

struct RecordingRetentionView: View {
    @Environment(AppModel.self) private var model
    @Environment(\.dynamicTypeSize) private var typeSize
    @State private var busy = false
    @State private var preview: RecordingPreview?
    let store: SettingsStore

    var body: some View {
        List {
            if let current = store.assistant?.keepDays {
                Section {
                    ForEach(RecordingRetention.choices, id: \.self) { days in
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
                } header: {
                    if !RecordingRetention.choices.contains(current) {
                        Text("当前保留 \(current) 天")
                    }
                } footer: {
                    OfflineEditFooter(text: store.recordingUsage?.label)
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
        .onChange(of: model.isOffline) { if !model.isOffline { preview = nil } }
        .onChange(of: model.callPage) { if model.callPage != nil { preview = nil } }
        .sheet(isPresented: Binding(
            get: { preview != nil }, set: { if !$0 { preview = nil } }
        )) {
            if let plan = preview {
                confirmation(plan)
                    .presentationDetents(typeSize.isAccessibilitySize ? [.large] : [.medium, .large])
                    .presentationDragIndicator(.visible)
            }
        }
        .modifier(PageFeedback())
    }

    private func confirmation(_ plan: RecordingPreview) -> some View {
        VStack(spacing: 16) {
            ScrollView {
                VStack(spacing: 16) {
                    Text("缩短录音保留期限？").font(.title2.bold()).accessibilityAddTraits(.isHeader)
                    Text(verbatim: plan.message).fixedSize(horizontal: false, vertical: true)
                    OfflineEditFooter().foregroundStyle(.secondary)
                }
                .padding(.top, 16)
            }
            .scrollBounceBehavior(.basedOnSize)
            Button(role: .destructive) {
                preview = nil
                select(plan.keepDays, confirming: plan)
            } label: {
                Text("删除并切换").frame(maxWidth: .infinity)
            }
            .buttonStyle(.borderedProminent)
            .tint(.red)
            .disabled(model.isOffline || busy)
            Button("取消", role: .cancel) { preview = nil }
                .frame(minHeight: 44)
        }
        .controlSize(.large)
        .padding(20)
    }

    private func select(_ days: Int, confirming plan: RecordingPreview? = nil) {
        guard !busy, !model.isOffline, let current = store.assistant?.keepDays, current != days else { return }
        busy = true
        Task {
            defer { busy = false }
            if plan == nil && RecordingRetention.shortens(from: current, to: days) {
                do {
                    let result = try await store.recordingPreview(days: days)
                    if !model.isOffline, model.callPage == nil, store.assistant?.keepDays == current { preview = result }
                } catch {
                    if !model.isOffline, let text = operationErrorText(error) {
                        model.showToast(text)
                        if case APIError.rejected = error { await store.load() }
                    }
                }
            } else if !model.isOffline {
                let saved = await store.saveRetention(days, confirming: plan)
                if !saved && !model.isOffline { await store.load() }
            }
        }
    }
}
