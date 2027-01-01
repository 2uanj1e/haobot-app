import HandoffKit
import SwiftUI

struct MessagesView: View {
    @Environment(AppModel.self) private var model
    @Environment(\.dynamicTypeSize) private var typeSize
    @State private var deletion: (row: Conversation, upTo: Int)?
    @State private var pendingRead: [Conversation]?
    @State private var markingAllRead = false
    let library: Library

    private var hasFilter: Bool {
        model.messageFilter.unreadOnly || model.messageFilter.cardID != nil || model.messageFilter.category != nil
    }

    var body: some View {
        @Bindable var model = model
        let categories = Set(library.messages.lazy.map(\.category).filter { !$0.isEmpty }).sorted()
        let rows = conversations(library.messages, filter: model.messageFilter) { model.names.name($0.peer, server: $0.name) }
        let unread = rows.filter { $0.unread > 0 }
        messageList(rows)
        .navigationTitle("短信")
        .toolbarTitleDisplayMode(.inlineLarge)
        .searchable(text: $model.messageFilter.search, placement: .navigationBarDrawer(displayMode: .always), prompt: "搜索")
        .toolbar {
            ToolbarItemGroup(placement: .topBarTrailing) {
                if !unread.isEmpty || markingAllRead {
                    Button("全部已读", systemImage: "envelope.open") {
                        if unread.count > 1 {
                            pendingRead = unread
                        } else {
                            markAllRead(unread)
                        }
                    }
                    .disabled(markingAllRead || model.isOffline)
                }
                if hasFilter {
                    filterMenu(categories).buttonStyle(.borderedProminent)
                } else {
                    filterMenu(categories)
                }
                Button("写短信", systemImage: "square.and.pencil") { model.showsComposer = true }
            }
        }
        .sheet(isPresented: $model.showsComposer) {
            if let drafts = model.drafts { NavigationStack { ComposeView(drafts: drafts, library: library) } }
        }
        .alert("把 \(pendingRead?.count ?? 0) 个会话标为已读？", isPresented: Binding(
            get: { pendingRead != nil }, set: { if !$0 { pendingRead = nil } }
        ), presenting: pendingRead) { targets in
            Button("全部已读") { markAllRead(targets) }
            Button("取消", role: .cancel) {}
        }
        .alert("删除和\(deletion.map { name($0.row) } ?? "")的全部短信？", isPresented: Binding(
            get: { deletion != nil }, set: { if !$0 { deletion = nil } }
        ), presenting: deletion) { choice in
            Button("删除", role: .destructive) {
                Task {
                    await model.run {
                        try await library.deleteConversation(cardID: choice.row.cardID, peer: choice.row.peer, upTo: choice.upTo)
                    }
                }
            }
            Button("取消", role: .cancel) {}
        } message: { choice in
            // The same number can have messages on the other card too.
            let card = library.cardTag(for: choice.row.cardID)
            Text(verbatim: (card.map { "只删\($0.label)上的，" } ?? "") + "删除后找不回来")
        }
        .onChange(of: library.cards.map(\.id), initial: true) { _, ids in
            if let id = model.messageFilter.cardID, ids.count < 2 || !ids.contains(id) {
                model.messageFilter.cardID = nil
            }
        }
        .onChange(of: categories, initial: true) { _, choices in
            if let category = model.messageFilter.category, !choices.contains(category) {
                model.messageFilter.category = nil
            }
        }
        .modifier(PageFeedback())
    }

    private func markAllRead(_ targets: [Conversation]) {
        guard !markingAllRead, !model.isOffline else { return }
        markingAllRead = true
        Task {
            defer { markingAllRead = false }
            await model.run {
                let failures = try await library.markAllRead(targets)
                if failures > 0 { model.showToast("有 \(failures) 个会话没标上，稍后再试") }
            }
        }
    }

    private func messageList(_ rows: [Conversation]) -> some View {
        List {
            if hasFilter {
                filterLine
                    .listRowInsets(EdgeInsets(top: 2, leading: 16, bottom: 8, trailing: 16))
                    .listRowSeparator(.hidden)
            }
            let tags = library.cardTags
            if !tags.isEmpty && !rows.isEmpty && model.messageFilter.cardID == nil {
                CardLegend(tags: tags)
                    .listRowInsets(EdgeInsets(top: 2, leading: 16, bottom: 8, trailing: 16))
                    .listRowSeparator(.hidden)
            }
            ForEach(rows) { row in
                TimelineView(.everyMinute) { clock in
                    ConversationRow(row: row, now: max(clock.date, .now), name: name(row),
                                    card: library.cardTag(for: row.cardID),
                                    route: MessageRoute(conversation: row.id, message: model.messageFilter.search.isEmpty ? nil : row.last.id))
                }
                    .listRowInsets(EdgeInsets(top: 10, leading: 9, bottom: 11, trailing: 16))
                    .alignmentGuide(.listRowSeparatorLeading) { _ in 75 }
                    .swipeActions(edge: .trailing, allowsFullSwipe: false) {
                        if !model.isOffline {
                            Button("删除") {
                                let highest = library.messages.lazy.filter { $0.conversationID == row.id }.map(\.id).max()
                                deletion = (row, highest ?? row.last.id)
                            }
                            .tint(.red)
                        }
                    }
                    .swipeActions(edge: .leading) {
                        if !model.isOffline && row.unread > 0 {
                            Button("已读") {
                                Task { await model.run { try await library.markRead(cardID: row.cardID, peer: row.peer) } }
                            }
                            .tint(.accentColor)
                        }
                    }
            }
        }
        .listStyle(.plain)
        .overlay {
            if rows.isEmpty {
                Group {
                    if model.isOffline && library.messages.isEmpty {
                        ContentUnavailableView("连上家里才能看到短信", systemImage: "message")
                    } else if model.waitingForFirstSync && library.messages.isEmpty {
                        ProgressView()
                    } else if !model.messageFilter.search.isEmpty {
                        ContentUnavailableView.search(text: model.messageFilter.search)
                    } else {
                        ContentUnavailableView(emptyTitle, systemImage: "message")
                    }
                }
                .allowsHitTesting(false)
            }
        }
        .refreshable { await model.refresh { try await library.sync(.messages) } }
    }

    private var emptyTitle: String {
        let filter = model.messageFilter
        if filter.cardID != nil || filter.category != nil { return "没有符合筛选的短信" }
        return filter.unreadOnly ? "没有未读短信" : "没有短信"
    }

    /// What is left out, and the way back. A search hides the filter's own button.
    private var filterLine: some View {
        let filter = model.messageFilter
        let card = library.cards.first { $0.id == filter.cardID }?.smsLabel
        let chosen = [filter.unreadOnly ? "未读" : nil, card, filter.category].compactMap { $0 }
        let layout = typeSize.isAccessibilitySize
            ? AnyLayout(VStackLayout(alignment: .leading, spacing: 6))
            : AnyLayout(HStackLayout(alignment: .firstTextBaseline, spacing: 12))
        return layout {
            Text(verbatim: "只看：" + chosen.joined(separator: "、"))
                .foregroundStyle(.secondary)
                .frame(maxWidth: .infinity, alignment: .leading)
                .accessibilityIdentifier("messages.filter")
            Button("取消筛选") {
                model.messageFilter.unreadOnly = false
                model.messageFilter.cardID = nil
                model.messageFilter.category = nil
            }
            .buttonStyle(.borderless)
        }
        .font(.footnote)
    }

    private func name(_ row: Conversation) -> String {
        model.names.name(row.peer, server: row.last.name)
    }

    private func filterMenu(_ categories: [String]) -> some View {
        @Bindable var model = model
        return Menu {
            Picker("筛选", selection: $model.messageFilter.unreadOnly) {
                Text("全部").tag(false)
                Text("未读").tag(true)
            }
            .pickerStyle(.inline)
            if library.cards.count >= 2 {
                Divider()
                Picker("SIM 卡", selection: $model.messageFilter.cardID) {
                    Text("所有的卡").tag(nil as String?)
                    ForEach(library.cards) { card in Text(card.smsLabel).tag(Optional(card.id)) }
                }
                .pickerStyle(.inline)
            }
            if !categories.isEmpty {
                Divider()
                Picker("分类", selection: $model.messageFilter.category) {
                    Text("全部分类").tag(nil as String?)
                    ForEach(categories, id: \.self) { category in
                        Text(verbatim: category).tag(Optional(category))
                    }
                }
                .pickerStyle(.inline)
            }
        } label: {
            Label("筛选", systemImage: "line.3.horizontal.decrease")
        }
    }
}

/// Advertising and spam, the categories to mark. The others say what the
/// message itself says already.
let promotionCategories: Set = ["营销推广", "推销骚扰"]

private struct CategoryBadge: View {
    @Environment(\.dynamicTypeSize) private var typeSize
    let category: String

    var body: some View {
        Text(verbatim: category)
            .font(.caption2.weight(.medium))
            .lineLimit(typeSize.isAccessibilitySize ? nil : 1)
            .layoutPriority(1)
            .padding(.horizontal, 6)
            .padding(.vertical, 2)
            .foregroundStyle(.secondary)
            .background(Color(uiColor: .secondarySystemFill), in: RoundedRectangle(cornerRadius: 4))
    }
}

private struct ConversationRow: View {
    @Environment(AppModel.self) private var model
    @Environment(\.dynamicTypeSize) private var typeSize
    let row: Conversation
    let now: Date
    let name: String
    let card: CardTag?
    let route: MessageRoute

    var body: some View {
        let message = row.last
        let time = timeText(message.sentAt, now: now)
        let code = message.freshCode(now: now)
        let category = row.category.isEmpty ? nil : row.category
        let preview = (message.direction == "out" ? "你：" : "") + message.displayBody
        let failed = message.direction == "out" && message.status == "failed"
        let headerLayout = typeSize.isAccessibilitySize
            ? AnyLayout(VStackLayout(alignment: .leading, spacing: 3))
            : AnyLayout(HStackLayout(alignment: .firstTextBaseline, spacing: 6))
        NavigationLink(value: route) {
            HStack(alignment: typeSize.isAccessibilitySize ? .firstLine : .center, spacing: 12) {
                HStack(spacing: 7) {
                    Circle()
                        .fill(row.unread > 0 ? Color.accentColor : .clear)
                        .frame(width: 10, height: 10)
                    AvatarView(name: name, path: message.avatar)
                        .cardCorner(card)
                }
                VStack(alignment: .leading, spacing: 2) {
                    headerLayout {
                        headerLayout {
                            Text(verbatim: name)
                                .font(.body.weight(.semibold))
                                .lineLimit(typeSize.isAccessibilitySize ? nil : 1)
                                .marksFirstLine()
                        }
                        .frame(maxWidth: .infinity, alignment: .leading)
                        Text(time)
                            .font(.subheadline)
                            .foregroundStyle(.secondary)
                            .fixedSize(horizontal: true, vertical: false)
                    }
                    if let code {
                        CodeRow(code: code) { Task { await model.copy(message) } }
                    }
                    headerLayout {
                        if let category, promotionCategories.contains(category) { CategoryBadge(category: category) }
                        previewText(preview, failed: failed)
                            .font(.subheadline)
                            .foregroundStyle(.secondary)
                            .lineLimit(typeSize.isAccessibilitySize ? nil : (code == nil ? 2 : 1))
                    }
                }
            }
        }
        .navigationLinkIndicatorVisibility(.hidden)
        .accessibilityRepresentation {
            HStack {
                Button { model.messagesPath.append(route) } label: {
                    let spokenCode = code?.filter { !$0.isWhitespace }.map(String.init).joined(separator: " ")
                    Text(verbatim: [name, failed ? "没发出去" : nil, row.unread > 0 ? "未读" : nil, card?.spoken, spokenCode, time, category, preview]
                        .compactMap { $0 }.joined(separator: "，"))
                }
                if code != nil {
                    CopyCodeButton { Task { await model.copy(message) } }
                }
            }
        }
    }

    /// With a mark in front of one that never went out.
    private func previewText(_ preview: String, failed: Bool) -> Text {
        guard failed else { return Text(verbatim: preview) }
        let mark: Text = Text(Image(systemName: "exclamationmark.circle.fill")).foregroundStyle(.red)
        return Text("\(mark) \(Text(verbatim: preview))")
    }
}
