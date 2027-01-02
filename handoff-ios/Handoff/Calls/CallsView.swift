import HandoffKit
import SwiftUI

struct CallsView: View {
    @Environment(AppModel.self) private var model
    @Environment(\.scenePhase) private var scenePhase
    @Environment(\.dynamicTypeSize) private var typeSize
    /// As high as the search field of iOS 26 and later, which stands in this place on the page of messages.
    @ScaledMetric(relativeTo: .body) private var filterHeight: CGFloat = 44
    @State private var kind: CallKind = .all
    @State private var deletion: CallRecord?
    let library: Library

    var body: some View {
        let rows = filtered(library.calls, kind)
        TimelineView(.everyMinute) { clock in
            callList(rows, now: max(clock.date, .now))
        }
        .navigationTitle("通话")
        .toolbarTitleDisplayMode(.inlineLarge)
        .toolbar {
            ToolbarItem(placement: .topBarTrailing) {
                Button("拨号键盘", systemImage: "circle.grid.3x3.fill") { model.callPage = .dial() }
                    .disabled(!model.canDial)
                    .accessibilityIdentifier("calls.dial")
            }
        }
        .task(id: isVisible && model.live?.link == .online ? library.calls : nil) {
            guard isVisible, model.live?.link == .online, !Task.isCancelled else { return }
            try? await library.callsSeen()
        }
        .alert("删除这条通话记录？", isPresented: Binding(
            get: { deletion != nil }, set: { if !$0 { deletion = nil } }
        ), presenting: deletion) { call in
            Button("删除", role: .destructive) {
                Task { await model.run { try await library.deleteCall(call.id) } }
            }
            Button("取消", role: .cancel) {}
        } message: { call in
            Text(call.hasRecording ? "录音也会删掉，删除后找不回来" : "删除后找不回来")
        }
        .modifier(PageFeedback())
        .modifier(FilterBar {
            if !typeSize.isAccessibilitySize {
                filterPicker.pickerStyle(.segmented)
                    .frame(height: filterHeight)
                    .padding(EdgeInsets(top: 0, leading: 16, bottom: 10, trailing: 16))
            }
        })
    }

    private var filterPicker: some View {
        Picker("筛选", selection: $kind) {
            Text("全部").tag(CallKind.all)
            Text("未接").tag(CallKind.missed)
            Text("AI 代接").tag(CallKind.assistant)
        }
    }

    private func callList(_ rows: [CallRecord], now: Date) -> some View {
        List {
            if typeSize.isAccessibilitySize {
                filterPicker.pickerStyle(.inline).labelsHidden().listRowSeparator(.hidden)
            }
            let tags = library.cardTags
            if !tags.isEmpty && !rows.isEmpty {
                CardLegend(tags: tags)
            }
            if rows.isEmpty && typeSize.isAccessibilitySize {
                nothing.listRowSeparator(.hidden)
            }
            ForEach(rows) { call in
                CallHistoryRow(call: call, now: now, name: model.names.name(call.number, server: call.name),
                               card: library.cardTag(for: call.deviceId))
                    .recordRowInsets(first: call.id == rows.first?.id)
                    .contextMenu {
                        if let number = dialNumber(from: call.number) {
                            Button("回拨") { model.dial(number, cardID: call.deviceId) }
                                .disabled(!model.canDial || library.callIssue(cardID: call.deviceId) != nil)
                            if !call.peer.isEmpty {
                                Button("发短信") {
                                    model.openMessages(Conversation.ID(cardID: call.deviceId, peer: call.peer))
                                }
                            }
                            Button("拷贝号码") { model.copy(call.number.filter { !$0.isWhitespace }) }
                        }
                    }
                    .swipeActions(edge: .trailing, allowsFullSwipe: false) {
                        if !model.isOffline {
                            Button("删除") { deletion = call }.tint(.red)
                        }
                    }
            }
        }
        .listStyle(.plain)
        // Another choice starts at its newest call. In the largest text the choice is itself a row, which keeps its place.
        .id(typeSize.isAccessibilitySize ? .all : kind)
        .overlay { if rows.isEmpty && !typeSize.isAccessibilitySize { nothing } }
        .refreshable { await model.refresh { try await library.sync(.calls) } }
    }

    private var nothing: some View {
        Group {
            if model.waitingForFirstSync && library.calls.isEmpty {
                ProgressView().frame(maxWidth: .infinity)
            } else if model.isOffline && library.calls.isEmpty {
                ContentUnavailableView("连上家里才能看到通话记录", systemImage: "phone")
            } else {
                ContentUnavailableView(emptyTitle, systemImage: "phone")
            }
        }
        .allowsHitTesting(false)
    }

    private var isVisible: Bool {
        model.tab == .calls && model.callsPath.isEmpty && scenePhase == .active
    }

    private var emptyTitle: String {
        switch kind {
        case .all: "没有通话记录"
        case .missed: "没有未接来电"
        case .assistant: "AI 还没接过电话"
        }
    }
}

/// Keeps the filter where the system puts a page's search field: under the title and above the offline banner.
private struct FilterBar<Filter: View>: ViewModifier {
    @ViewBuilder let filter: Filter

    func body(content: Content) -> some View {
        if #available(iOS 26, *) {
            // A bar of its own gets a hard line under it; a search field does not.
            content.scrollEdgeEffectStyle(.soft, for: .top).safeAreaBar(edge: .top, spacing: 0) { filter }
        } else {
            content.safeAreaInset(edge: .top, spacing: 0) { filter.background(Color(uiColor: .systemBackground)) }
        }
    }
}

private struct CallHistoryRow: View {
    @Environment(\.dynamicTypeSize) private var typeSize
    @AppStorage(CallSound.preference) private var showsSound = false
    let call: CallRecord
    let now: Date
    let name: String
    let card: CardTag?

    var body: some View {
        let time = timeText(call.startedAt, now: now)
        let line = call.line
        let sound = showsSound ? call.sound : nil
        NavigationLink(value: call.id) {
            RecordRow(name: name, avatar: call.avatar, card: card, time: time,
                      nameColor: call.status == "missed" ? .red : .primary) {
                if !line.isEmpty {
                    HStack(alignment: .firstTextBaseline, spacing: 4) {
                        if call.direction == "out" { Image(systemName: "phone.arrow.up.right") }
                        Text(verbatim: line)
                            .lineLimit(typeSize.isAccessibilitySize ? nil : (sound == nil ? 2 : 1))
                    }
                    .font(.subheadline)
                    .foregroundStyle(.secondary)
                }
                if let sound { CallSound(text: sound) }
            }
        }
        .navigationLinkIndicatorVisibility(.hidden)
        .accessibilityElement(children: .combine)
        .accessibilityLabel(Text(verbatim: [name, line, sound, time, card?.spoken].compactMap { $0 }.filter { !$0.isEmpty }.joined(separator: "，")))
    }
}
