import HandoffKit
import SwiftUI

struct ThreadView: View {
    @Environment(AppModel.self) private var model
    @Environment(\.dynamicTypeSize) private var typeSize
    let composer: Composer
    @State private var followsNewest = true
    @State private var position = ScrollPosition(idType: Int.self)
    @State private var retry: Message?
    /// The message whose text is being selected, in its bubble.
    @State private var selecting: Int?
    let library: Library
    let route: MessageRoute
    private var id: Conversation.ID { route.conversation }

    init(composer: Composer, library: Library, route: MessageRoute) {
        self.composer = composer
        self.library = library
        self.route = route
        if let message = route.message {
            _position = State(initialValue: ScrollPosition(id: message, anchor: .center))
            _followsNewest = State(initialValue: false)
        }
    }

    var body: some View {
        let messages = thread(library.messages, cardID: id.cardID, peer: id.peer)
        let name = model.names.name(id.peer, server: messages.last?.name)
        let unread = Set(messages.lazy.filter { $0.direction == "in" && !$0.read }.map(\.id))
        let feed = ScrollView {
            LazyVStack(spacing: 8) {
                ForEach(Array(messages.enumerated()), id: \.element.id) { index, message in
                    VStack(spacing: 8) {
                        if index == 0 || message.sentAt.timeIntervalSince(messages[index - 1].sentAt) > 3600 {
                            TimelineView(.everyMinute) { clock in
                                Text(verbatim: threadTimeText(message.sentAt, now: clock.date))
                                    .font(.caption)
                                    .foregroundStyle(.secondary)
                                    .padding(.vertical, 6)
                            }
                        }
                        MessageBubble(message: message, library: library,
                                      resending: library.resending.contains(message.id),
                                      selecting: selection(of: message.id),
                                      askToResend: { retry = message })
                    }
                    // Scrolling to a row lines its leading edge up with the screen's. With the margin
                    // around the stack instead, that moved the whole thread sideways by the margin.
                    .padding(.horizontal)
                    .id(message.id)
                }
            }
            .scrollTargetLayout()
            .padding(.vertical, 8)
        }
        .scrollPosition($position)
        .onChange(of: messages.last?.id) {
            if followsNewest { position.scrollTo(edge: .bottom) }
        }
        .defaultScrollAnchor(route.message == nil ? .bottom : nil, for: .initialOffset)
        .defaultScrollAnchor(.top, for: .alignment)
        .onScrollGeometryChange(for: ThreadViewport.self, of: ThreadViewport.init) { _, viewport in
            // A push, the keyboard, or a growing input can change the insets after first layout.
            guard followsNewest, viewport.availableHeight > 0 else { return }
            position.scrollTo(edge: viewport.contentHeight <= viewport.availableHeight ? .top : .bottom)
        }
        .onScrollPhaseChange { _, phase, context in
            switch phase {
            case .tracking, .interacting, .decelerating:
                followsNewest = false
            case .idle:
                followsNewest = context.geometry.visibleRect.maxY >= context.geometry.contentSize.height - 2
            default: break
            }
        }
        .scrollDismissesKeyboard(.interactively)
        .modifier(PageFeedback())

        VStack(spacing: 0) {
            feed
            inputBar
        }
        .safeAreaInset(edge: .top, spacing: 0) {
            if typeSize.isAccessibilitySize {
                heading(name)
                    .frame(maxWidth: .infinity)
                    .padding(.horizontal)
                    .background(.bar, ignoresSafeAreaEdges: [])
            }
        }
        .navigationTitle(typeSize.isAccessibilitySize ? "" : name)
        .navigationBarTitleDisplayMode(.inline)
        .toolbar {
            if !typeSize.isAccessibilitySize {
                ToolbarItem(placement: .principal) { heading(name) }
            }
        }
        .toolbar(.hidden, for: .tabBar)
        .task(id: model.live?.link) { await markRead() }
        .onChange(of: unread) { previous, current in
            if !current.isSubset(of: previous) { Task { await markRead() } }
        }
        .onChange(of: model.callPage) { selecting = nil }
        .alert("再发一次？", isPresented: Binding(
            get: { retry != nil }, set: { if !$0 { retry = nil } }
        ), presenting: retry) { message in
            Button("重发") {
                Task { await model.run { try await library.resend(message) } }
            }
            Button("取消", role: .cancel) {}
        }
    }

    private func selection(of message: Int) -> Binding<Bool> {
        Binding {
            selecting == message
        } set: { selects in
            if selects { selecting = message } else if selecting == message { selecting = nil }
        }
    }

    private var inputBar: some View {
        ThreadInputBar(composer: composer, focused: { selecting = nil }) {
            followsNewest = true
            position.scrollTo(edge: .bottom)
            Task { await model.send(to: id, newMessage: false, library: library) }
        }
    }

    private func heading(_ name: String) -> some View {
        let number = phoneText(id.peer)
        let card = library.cardTag(for: id.cardID)
        let subtitle = phoneText(name) == number ? nil : number
        return VStack(spacing: 1) {
            Text(verbatim: name).font(.headline)
            if subtitle != nil || card != nil {
                let line = typeSize.isAccessibilitySize
                    ? AnyLayout(VStackLayout(spacing: 3))
                    : AnyLayout(HStackLayout(spacing: 5))
                line {
                    if let subtitle {
                        Text(verbatim: subtitle)
                            .font(.caption)
                            .foregroundStyle(.secondary)
                    }
                    if let card {
                        CardName(tag: card, dotSize: 14)
                            .font(.caption)
                            .foregroundStyle(.secondary)
                            .frame(maxWidth: typeSize.isAccessibilitySize ? nil : 140)
                    }
                }
                // The navigation bar offers too little width, which cut a two-character card name.
                // Take the full width, but keep a very long card name clear of the back button.
                .fixedSize(horizontal: !typeSize.isAccessibilitySize, vertical: false)
            }
        }
        .accessibilityElement(children: .combine)
        .accessibilityAddTraits(.isHeader)
        .contextMenu { Button("拷贝号码") { model.copy(id.peer.filter { !$0.isWhitespace }) } }
    }

    private func markRead() async {
        guard model.live?.link == .online, model.tab == .messages, model.messagesPath.last?.conversation == id else { return }
        try? await library.markRead(cardID: id.cardID, peer: id.peer)
    }
}

private struct ThreadViewport: Equatable {
    let contentHeight: CGFloat
    let availableHeight: CGFloat
    let topInset: CGFloat

    init(_ geometry: ScrollGeometry) {
        contentHeight = geometry.contentSize.height
        topInset = geometry.contentInsets.top
        availableHeight = geometry.containerSize.height - topInset - geometry.contentInsets.bottom
    }
}

private struct ThreadInputBar: View {
    @ScaledMetric(relativeTo: .body) private var cornerRadius = 22.0
    @Bindable var composer: Composer
    @FocusState private var isFocused: Bool
    let focused: () -> Void
    let send: () -> Void

    var body: some View {
        VStack(alignment: .leading, spacing: 4) {
            ComposerFeedback(composer: composer)
            HStack(alignment: .bottom, spacing: 2) {
                TextField("短信", text: $composer.text, axis: .vertical)
                    .textFieldStyle(.plain)
                    .lineLimit(1...6)
                    .accessibilityIdentifier("messageBody")
                    .focused($isFocused)
                    .onChange(of: isFocused) { if isFocused { focused() } }
                    .padding(.leading, 16)
                    .padding(.trailing, composer.text.isEmpty ? 16 : 0)
                    .padding(.vertical, 10)
                    .frame(minHeight: 44)
                if !composer.text.isEmpty || composer.state == .sending {
                    Button(action: send) {
                        Group {
                            if composer.state == .sending {
                                ProgressView()
                            } else {
                                Image(systemName: "arrow.up")
                                    .font(.body.bold())
                                    .foregroundStyle(.white)
                                    .frame(width: 32, height: 32)
                                    .background(Color.accentColor, in: Circle())
                            }
                        }
                        .frame(width: 44, height: 44)
                        .contentShape(Rectangle())
                    }
                    .buttonStyle(.plain)
                    .disabled(!composer.canSend)
                    .accessibilityLabel(composer.state == .sending ? "发送中…" : "发送")
                }
            }
            .modifier(InputSurface(radius: cornerRadius))
        }
        .padding(.horizontal)
        .padding(.vertical, 6)
    }

    private struct InputSurface: ViewModifier {
        let radius: CGFloat

        func body(content: Content) -> some View {
            let shape = RoundedRectangle(cornerRadius: radius, style: .continuous)
            if #available(iOS 26, *) {
                content.glassEffect(.regular, in: shape)
            } else {
                content.background(.regularMaterial, in: shape)
                    .overlay { shape.strokeBorder(.quaternary) }
            }
        }
    }
}

struct ComposerFeedback: View {
    let composer: Composer

    var body: some View {
        let parts = smsParts(composer.text)
        if parts >= 2 {
            Text("要发 \(parts) 条")
                .font(.footnote)
                .foregroundStyle(.secondary)
        }
        switch composer.state {
        case .failed(let reason):
            Text(verbatim: reason)
                .font(.footnote)
                .foregroundStyle(.red)
        case .unsure:
            Text("网断了，不确定有没有发出去。先看看短信里有没有这条，再决定要不要重发。")
                .font(.footnote)
                .foregroundStyle(.secondary)
        case .idle, .sending:
            EmptyView()
        }
    }
}

private struct MessageBubble: View {
    @Environment(AppModel.self) private var model
    @Environment(\.openURL) private var openURL
    @State private var confirmingDownload = false
    let message: Message
    let library: Library
    let resending: Bool
    @Binding var selecting: Bool
    let askToResend: () -> Void

    private var own: Bool { message.direction == "out" }
    private var showsMMSDownload: Bool {
        message.kind == "mms" && message.direction == "in" && !message.isDownloadedMMS
    }

    var body: some View {
        VStack(alignment: own ? .trailing : .leading, spacing: 3) {
            VStack(alignment: .leading, spacing: 4) {
                let attachments = message.mmsAttachments
                let text = message.displayText
                if selecting {
                    SelectableText(text: text, color: UIColor(textColor), tint: own ? .white : nil,
                                   copy: model.copy) { selecting = false }
                        .onDisappear { selecting = false }
                } else if attachments.isEmpty || !text.isEmpty {
                    Text(verbatim: text)
                        .foregroundStyle(textColor)
                }
                if showsMMSDownload {
                    TimelineView(.everyMinute) { clock in
                        let info = message.mmsInfo(now: max(clock.date, .now))
                        if !info.isEmpty {
                            Text(verbatim: info)
                                .font(.footnote)
                                .foregroundStyle(.secondary)
                        }
                    }
                }
                ForEach(attachments) { part in
                    if part.isImage {
                        MMSImage(library: library, message: message, part: part)
                            .foregroundStyle(textColor)
                    } else if text.isEmpty {
                        Text("[附件]").foregroundStyle(textColor)
                    }
                }
                if !message.complete {
                    Text("还有一段没收到")
                        .font(.footnote)
                        .foregroundStyle(own ? Color.white.opacity(0.85) : .secondary)
                }
                if let code = message.code, !code.isEmpty {
                    CopyCodeButton { Task { await model.copy(message) } }
                }
            }
            .padding(.horizontal, 12)
            .padding(.vertical, 8)
            .background(own ? Color.accentColor : Color(uiColor: .secondarySystemBackground),
                        in: RoundedRectangle(cornerRadius: 17, style: .continuous))
            .contextMenu {
                // Without items there is no menu, so a long press selects a word.
                if !selecting {
                    Section(message.sentAt.formatted(date: .abbreviated, time: .standard)) {
                        Button("拷贝") { model.copy(message.displayBody) }
                        if !message.displayText.isEmpty { Button("选择文字") { selecting = true } }
                        ForEach(links(in: message.displayBody), id: \.self) { url in
                            if let host = url.host() {
                                Button("打开 \(host)") { openURL(url) }
                            }
                        }
                    }
                }
            }
            if message.direction == "in", !message.category.isEmpty {
                Text("\(message.sentAt, style: .time) · \(message.category)")
                    .font(.caption)
                    .foregroundStyle(.secondary)
            }
            if showsMMSDownload {
                downloadButton
            } else if own && message.status == "sending" {
                Text("发送中…")
                    .font(.caption)
                    .foregroundStyle(.secondary)
            } else if own && message.status == "failed" {
                Button(action: askToResend) {
                    VStack(alignment: .trailing, spacing: 2) {
                        Text("没发出去，点一下重发")
                        if let reason = message.error, !reason.isEmpty { Text(verbatim: reason) }
                    }
                    .font(.footnote)
                    .foregroundStyle(.red)
                }
                .disabled(resending)
            }
        }
        .containerRelativeFrame(.horizontal, alignment: own ? .trailing : .leading) { width, _ in
            width * 0.75
        }
        .frame(maxWidth: .infinity, alignment: own ? .trailing : .leading)
    }

    private var downloadButton: some View {
        let busy = message.mmsState == "downloading" || library.downloadingMMS.contains(message.id)
        return Button {
            confirmingDownload = true
        } label: {
            HStack(spacing: 6) {
                if busy {
                    ProgressView().controlSize(.small)
                    Text("下载中…")
                } else {
                    Text(message.mmsState == "failed" ? "重新下载" : "下载彩信")
                }
            }
        }
        .buttonStyle(.bordered)
        .disabled(model.isOffline || busy)
        .alert("下载彩信会让卡开一下彩信数据连接（cmwap，几秒钟），确定下载吗？", isPresented: $confirmingDownload) {
            Button("下载") {
                guard !model.isOffline, !busy, message.canDownloadMMS else { return }
                Task { await model.run { try await library.downloadMMS(message) } }
            }
            Button("取消", role: .cancel) {}
        }
        .onChange(of: message.mmsState) { _, state in
            confirmingDownload = false
            if state == "failed" { model.showToast(message.displayBody) }
        }
    }

    private var textColor: Color {
        if !message.isDownloadedMMS && (message.kind == "mms" || message.binary) {
            return own ? .white.opacity(0.85) : .secondary
        }
        return own ? .white : .primary
    }
}

private extension Message {
    /// What the bubble says next to its pictures.
    var displayText: String { mmsAttachments.contains(where: \.isImage) ? mmsText : displayBody }
}

private struct MMSImage: View {
    @Environment(AppModel.self) private var model
    let library: Library
    let message: Message
    let part: MMSPart
    @State private var image: CGImage?

    var body: some View {
        Group {
            if let image {
                Image(image, scale: 1, label: Text("彩信图片"))
                    .resizable()
                    .scaledToFit()
                    .frame(maxHeight: 320)
                    .clipShape(RoundedRectangle(cornerRadius: 8))
            } else {
                Text("[图片]")
            }
        }
        .task(id: model.live?.link == .online) {
            guard image == nil, let loaded = await library.mmsImage(part, in: message), !Task.isCancelled else { return }
            image = loaded
        }
    }
}
