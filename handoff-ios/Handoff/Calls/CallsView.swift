import HandoffKit
import SwiftUI

struct CallsView: View {
    @Environment(AppModel.self) private var model
    @Environment(\.scenePhase) private var scenePhase
    @Environment(\.dynamicTypeSize) private var typeSize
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
            Group {
                if typeSize.isAccessibilitySize {
                    filterPicker.pickerStyle(.inline).labelsHidden()
                } else {
                    filterPicker.pickerStyle(.segmented)
                }
            }
            .listRowSeparator(.hidden)
            let tags = library.cardTags
            if !tags.isEmpty && !rows.isEmpty {
                CardLegend(tags: tags)
                    .listRowInsets(EdgeInsets(top: 0, leading: 16, bottom: 8, trailing: 16))
                    .listRowSeparator(.hidden)
            }
            if rows.isEmpty {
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
                .listRowSeparator(.hidden)
            }
            ForEach(rows) { call in
                CallHistoryRow(call: call, now: now, name: model.names.name(call.number, server: call.name),
                               card: library.cardTag(for: call.deviceId))
                    .listRowInsets(EdgeInsets(top: 10, leading: 16, bottom: 11, trailing: 16))
                    .alignmentGuide(.listRowSeparatorLeading) { _ in 58 }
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
        .refreshable { await model.refresh { try await library.sync(.calls) } }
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
        let header = typeSize.isAccessibilitySize
            ? AnyLayout(VStackLayout(alignment: .leading, spacing: 3))
            : AnyLayout(HStackLayout(alignment: .firstTextBaseline, spacing: 6))
        NavigationLink(value: call.id) {
            HStack(alignment: typeSize.isAccessibilitySize ? .firstLine : .center, spacing: 12) {
                AvatarView(name: name, path: call.avatar)
                    .cardCorner(card)
                VStack(alignment: .leading, spacing: 2) {
                    header {
                        header {
                            HStack(alignment: .firstTextBaseline, spacing: 4) {
                                if call.direction == "out" {
                                    Image(systemName: "phone.arrow.up.right")
                                        .font(.subheadline)
                                        .foregroundStyle(.secondary)
                                }
                                Text(verbatim: name)
                                    .font(.body.weight(.semibold))
                                    .foregroundStyle(call.status == "missed" ? Color.red : .primary)
                                    .lineLimit(typeSize.isAccessibilitySize ? nil : 1)
                                    .marksFirstLine()
                            }
                        }
                        .frame(maxWidth: .infinity, alignment: .leading)
                        Text(time)
                            .font(.subheadline)
                            .foregroundStyle(.secondary)
                            .fixedSize(horizontal: !typeSize.isAccessibilitySize, vertical: true)
                    }
                    if !line.isEmpty {
                        Text(verbatim: line)
                            .font(.subheadline)
                            .foregroundStyle(.secondary)
                            .lineLimit(typeSize.isAccessibilitySize ? nil : 1)
                    }
                    if let sound { CallSound(text: sound) }
                }
            }
        }
        .navigationLinkIndicatorVisibility(.hidden)
        .accessibilityElement(children: .combine)
        .accessibilityLabel(Text(verbatim: [name, line, sound, time, card?.spoken].compactMap { $0 }.filter { !$0.isEmpty }.joined(separator: "，")))
    }
}
