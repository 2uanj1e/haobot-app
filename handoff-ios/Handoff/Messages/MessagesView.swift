import HandoffKit
import SwiftUI

struct MessagesView: View {
    @Environment(AppModel.self) private var model
    @State private var deletion: (row: Conversation, upTo: Int)?
    let library: Library

    var body: some View {
        @Bindable var model = model
        let rows = conversations(model.messageFilter.apply(library.messages) { model.names.name($0.peer, server: $0.name) })
        messageList(rows)
        .navigationTitle("短信")
        .toolbarTitleDisplayMode(.inlineLarge)
        .searchable(text: $model.messageFilter.search, placement: .navigationBarDrawer(displayMode: .always), prompt: "搜索")
        .toolbar {
            ToolbarItemGroup(placement: .topBarTrailing) {
                if model.messageFilter.unreadOnly || model.messageFilter.cardID != nil {
                    filterMenu.buttonStyle(.borderedProminent)
                } else {
                    filterMenu
                }
                Button("写短信", systemImage: "square.and.pencil") { model.showsComposer = true }
            }
        }
        .sheet(isPresented: $model.showsComposer) {
            if let drafts = model.drafts { NavigationStack { ComposeView(drafts: drafts, library: library) } }
        }
        .alert("删除和\(deletion.map { name($0.row) } ?? "")的短信？", isPresented: Binding(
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
        } message: { _ in
            Text("删除后找不回来")
        }
        .onChange(of: library.cards.map(\.id), initial: true) { _, ids in
            if let id = model.messageFilter.cardID, ids.count < 2 || !ids.contains(id) {
                model.messageFilter.cardID = nil
            }
        }
        .modifier(PageFeedback())
    }

    private func messageList(_ rows: [Conversation]) -> some View {
        List {
            ForEach(rows) { row in
                TimelineView(.everyMinute) { clock in
                    ConversationRow(row: row, now: max(clock.date, .now), name: name(row),
                                    card: library.secondaryCardLabel(for: row.cardID),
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
                    if !model.messageFilter.search.isEmpty {
                        ContentUnavailableView.search(text: model.messageFilter.search)
                    } else if model.waitingForFirstSync && !model.messageFilter.unreadOnly && model.messageFilter.cardID == nil {
                        ProgressView()
                    } else {
                        ContentUnavailableView(model.messageFilter.unreadOnly ? "没有未读短信" : "没有短信", systemImage: "message")
                    }
                }
                .allowsHitTesting(false)
            }
        }
        .refreshable { await model.run { try await library.sync(.messages) } }
    }

    private func name(_ row: Conversation) -> String {
        model.names.name(row.peer, server: row.last.name)
    }

    private var filterMenu: some View {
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
        } label: {
            Label("筛选", systemImage: "line.3.horizontal.decrease")
        }
    }
}

private struct ConversationRow: View {
    @Environment(AppModel.self) private var model
    @Environment(\.dynamicTypeSize) private var typeSize
    let row: Conversation
    let now: Date
    let name: String
    let card: String?
    let route: MessageRoute

    var body: some View {
        let message = row.last
        let time = timeText(message.sentAt, now: now)
        let code = message.code.flatMap { $0.isEmpty ? nil : $0 }
        let preview = (message.direction == "out" ? "你：" : "") + message.displayBody
        let headerLayout = typeSize.isAccessibilitySize
            ? AnyLayout(VStackLayout(alignment: .leading, spacing: 3))
            : AnyLayout(HStackLayout(alignment: .firstTextBaseline, spacing: 6))
        NavigationLink(value: route) {
            HStack(alignment: .top, spacing: 12) {
                HStack(spacing: 7) {
                    Circle()
                        .fill(row.unread > 0 ? Color.accentColor : .clear)
                        .frame(width: 10, height: 10)
                    AvatarView(name: name, path: message.avatar)
                }
                .padding(.top, 2)
                VStack(alignment: .leading, spacing: 2) {
                    headerLayout {
                        headerLayout {
                            Text(verbatim: name)
                                .font(.body.weight(.semibold))
                                .lineLimit(typeSize.isAccessibilitySize ? nil : 1)
                            if let card {
                                CardBadge(label: card)
                            }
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
                    Text(verbatim: preview)
                        .font(.subheadline)
                        .foregroundStyle(.secondary)
                        .lineLimit(typeSize.isAccessibilitySize ? nil : (code == nil ? 2 : 1))
                }
            }
        }
        .navigationLinkIndicatorVisibility(.hidden)
        .accessibilityRepresentation {
            HStack {
                Button { model.messagesPath.append(route) } label: {
                    let spokenCode = code?.filter { !$0.isWhitespace }.map(String.init).joined(separator: " ")
                    Text(verbatim: [name, row.unread > 0 ? "未读" : nil, card, spokenCode, time, preview]
                        .compactMap { $0 }.joined(separator: "，"))
                }
                if code != nil {
                    CopyCodeButton { Task { await model.copy(message) } }
                }
            }
        }
    }
}
