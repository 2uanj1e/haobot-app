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
    private nonisolated struct OpenedFile: Identifiable { let id: URL }
    @State private var opened: OpenedFile?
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
                                      askToResend: { retry = message },
                                      open: { await open($0, of: message) })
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
                    .background(.bar, ignoresSafeAreaEdges: .top)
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
        .onChange(of: model.tab) { opened = nil }
        .onChange(of: model.callPage) {
            selecting = nil
            opened = nil
        }
        .sheet(item: shownFile, onDismiss: { library.removeMMSFiles() }) { file in
            AttachmentPreview(file: file.id) { opened = nil }.ignoresSafeArea()
        }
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

    /// The call's page can only come up once this is gone, so both change in the same step.
    private var shownFile: Binding<OpenedFile?> {
        Binding { model.callPage == nil ? opened : nil } set: { opened = $0 }
    }

    private func open(_ part: MMSPart, of message: Message) async {
        let file = await library.mmsFile(part, in: message)
        guard opened == nil else { return }
        guard model.callPage == nil, model.openConversation == id else { return library.removeMMSFiles() }
        if let file { opened = OpenedFile(id: file) }
        else { model.showToast(part.isImage ? "图片没打开，稍后再试" : "附件没打开，稍后再试") }
    }

    @ViewBuilder private var inputBar: some View {
        if smsRecipient(id.peer) == nil {
            Text("这个号码不能回复")
                .font(.footnote)
                .foregroundStyle(.secondary)
                .frame(maxWidth: .infinity)
                .padding(.horizontal)
                .padding(.vertical, 12)
        } else {
            ThreadInputBar(composer: composer, notice: cardIssue, focused: { selecting = nil }, send: {
                followsNewest = true
                position.scrollTo(edge: .bottom)
                Task { await model.send(to: id, newMessage: false, library: library) }
            })
        }
    }

    /// Only a word of warning: the status may be a few seconds old.
    private var cardIssue: String? {
        guard !model.isOffline else { return nil }
        return library.cards.first { $0.id == id.cardID }?.smsIssue(named: library.cards.count >= 2)
    }

    private func heading(_ name: String) -> some View {
        let number = phoneText(id.peer)
        let card = library.cardTag(for: id.cardID)
        let subtitle = phoneText(name) == number ? nil : number
        return Menu {
            if let destination = dialNumber(from: id.peer) {
                Button("打电话") { model.callPage = .dial(number: destination, cardID: id.cardID) }
                    .disabled(!model.canDial)
            }
            if !id.peer.isEmpty {
                Button("拷贝号码") { model.copy(id.peer.filter { !$0.isWhitespace }) }
            }
        } label: {
            // Colours of their own, or a menu would show its tint.
            VStack(spacing: 1) {
                Text(verbatim: name).font(.headline).foregroundStyle(Color.primary)
                if subtitle != nil || card != nil {
                    let line = typeSize.isAccessibilitySize
                        ? AnyLayout(VStackLayout(spacing: 3))
                        : AnyLayout(HStackLayout(spacing: 5))
                    line {
                        if let subtitle {
                            Text(verbatim: subtitle)
                                .font(.caption)
                                .foregroundStyle(Color.secondary)
                        }
                        if let card {
                            CardName(tag: card, dotSize: 14)
                                .font(.caption)
                                .foregroundStyle(Color.secondary)
                                .frame(maxWidth: typeSize.isAccessibilitySize ? nil : 140)
                        }
                    }
                    // The navigation bar offers too little width, which cut a two-character card name.
                    // Take the full width, but keep a very long card name clear of the back button.
                    .fixedSize(horizontal: !typeSize.isAccessibilitySize, vertical: false)
                }
            }
            .contentShape(Rectangle())
        }
        .menuStyle(.button)
        .buttonStyle(.plain)
        .accessibilityAddTraits(.isHeader)
    }

    private func markRead() async {
        guard model.live?.link == .online, model.openConversation == id else { return }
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

/// Where a message is written, in a thread and in a new one.
struct ThreadInputBar: View {
    @Environment(\.dynamicTypeSize) private var typeSize
    @ScaledMetric(relativeTo: .body) private var cornerRadius = 22.0
    @ScaledMetric(relativeTo: .body) private var lineHeight = 22.0
    @Bindable var composer: Composer
    @FocusState private var isFocused: Bool
    /// Why sending will most likely fail, for the reader to know before writing.
    var notice: String? = nil
    /// Whether it is settled who gets the message, and from which card.
    var ready = true
    var focused: () -> Void = {}
    let send: () -> Void

    var body: some View {
        let canSend = composer.canSend && ready
        VStack(alignment: .leading, spacing: 4) {
            if let notice {
                Text(verbatim: notice)
                    .font(.footnote)
                    .foregroundStyle(.secondary)
            }
            ComposerFeedback(composer: composer)
            HStack(alignment: .bottom, spacing: 2) {
                TextField("短信", text: $composer.text, axis: .vertical)
                    .textFieldStyle(.plain)
                    .lineLimit(typeSize.isAccessibilitySize ? 1...3 : 1...6)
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
                                    .dynamicTypeSize(...DynamicTypeSize.xxxLarge) // the circle does not grow
                                    .foregroundStyle(.white)
                                    .frame(width: 32, height: 32)
                                    .background(canSend ? Color.accentColor : Color(uiColor: .systemGray3), in: Circle())
                            }
                        }
                        .frame(width: 44, height: max(44, lineHeight + 20)) // as high as the last line, to stand in its middle
                        .contentShape(Rectangle())
                    }
                    .buttonStyle(.plain)
                    .disabled(!canSend)
                    .accessibilityLabel(composer.state == .sending ? "发送中…" : "发送")
                }
            }
            .modifier(InputSurface(radius: min(cornerRadius, 32))) // a rounder corner would cut into the button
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

private struct ComposerFeedback: View {
    let composer: Composer

    var body: some View {
        let parts = smsParts(composer.text)
        if parts > maxSMSParts {
            Text("太长了，最多分 \(maxSMSParts) 条，现在是 \(parts) 条")
                .font(.footnote)
                .foregroundStyle(.red)
        } else if parts >= 2 {
            Text("会分成 \(parts) 条发，按 \(parts) 条计费")
                .font(.footnote)
                .foregroundStyle(.secondary)
        }
        switch composer.state {
        case .failed(let reason):
            Text(verbatim: reason)
                .font(.footnote)
                .foregroundStyle(.red)
        case .unsure:
            Text("家里没回应，可能已经发出去了。短信里找不到这条，再重发")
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
    let open: @MainActor (MMSPart) async -> Void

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
                    Text(withLinks(text))
                        .foregroundStyle(textColor)
                        .tint(textColor)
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
                        MMSImage(library: library, message: message, part: part) { await open(part) }
                    } else {
                        MMSAttachment(part: part) { await open(part) }
                    }
                }
                if !message.complete {
                    Text("还有一段没收到")
                        .font(.footnote)
                        .foregroundStyle(own ? Color.white.opacity(0.85) : .secondary)
                }
                if message.freshCode(now: .now) != nil {
                    CopyCodeButton(title: "拷贝验证码") { Task { await model.copy(message) } }
                }
            }
            .padding(.horizontal, 12)
            .padding(.vertical, 8)
            .background(own ? Color.accentColor : Color(uiColor: .secondarySystemBackground),
                        in: RoundedRectangle(cornerRadius: 17, style: .continuous))
            .contextMenu {
                // Without items there is no menu, so a long press selects a word.
                let urls = links(in: message.displayBody).filter { $0.host() != nil }
                if !selecting && (message.hasOwnText || !urls.isEmpty) {
                    Section(threadTimeText(message.sentAt, now: .now)) {
                        if message.hasOwnText {
                            Button("拷贝") { model.copy(message.displayBody) }
                            Button("选择文字") { selecting = true }
                        }
                        ForEach(urls, id: \.self) { url in
                            Button("打开 \(url.host() ?? "")") { openURL(url) }
                        }
                    }
                }
            }
            if message.direction == "in", promotionCategories.contains(message.category) {
                Text(verbatim: message.category)
                    .font(.caption)
                    .foregroundStyle(.secondary)
            }
            if showsMMSDownload {
                downloadButton
            } else if own && (message.status == "sending" || resending) {
                Text("发送中…")
                    .font(.caption)
                    .foregroundStyle(.secondary)
            } else if own && message.status == "failed" {
                Button(action: askToResend) {
                    VStack(alignment: .trailing, spacing: 2) {
                        let reason = message.error ?? ""
                        Text(verbatim: reason.isEmpty ? "没发出去" : "没发出去：\(reason)")
                            .foregroundStyle(.red)
                            .multilineTextAlignment(.trailing)
                        Text("重发").foregroundStyle(Color.accentColor)
                    }
                    .font(.footnote)
                }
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
        .alert("下载这条彩信？", isPresented: $confirmingDownload) {
            Button("下载") {
                guard !model.isOffline, !busy, message.canDownloadMMS else { return }
                Task { await model.run { try await library.downloadMMS(message) } }
            }
            Button("取消", role: .cancel) {}
        } message: {
            Text("会用一点这张卡的流量")
        }
        .onChange(of: message.mmsState) { confirmingDownload = false }
    }

    /// The addresses open with a tap, and look like the rest but for the line under them.
    private func withLinks(_ text: String) -> AttributedString {
        var linked = AttributedString(text)
        for link in webLinks(in: text) {
            guard let range = Range(link.range, in: linked) else { continue }
            linked[range].link = link.url
            linked[range].swiftUI.underlineStyle = .single
        }
        return linked
    }

    private var textColor: Color {
        if !message.isDownloadedMMS && (message.kind == "mms" || message.binary) {
            return own ? .white.opacity(0.85) : .secondary
        }
        return own ? .white : .primary
    }
}

private extension Message {
    /// What the bubble says next to its pictures and files.
    var displayText: String { mmsAttachments.isEmpty ? displayBody : mmsText }
}

private struct MMSImage: View {
    @Environment(AppModel.self) private var model
    let library: Library
    let message: Message
    let part: MMSPart
    let open: @MainActor () async -> Void
    @State private var image: CGImage?
    @State private var failed = false
    @State private var attempt = 0

    var body: some View {
        // Not a Group: each of its branches would start the task again.
        ZStack {
            if let image {
                Button { Task { await open() } } label: {
                    Image(image, scale: 1, label: Text("彩信图片"))
                        .resizable()
                        .scaledToFit()
                        .frame(maxHeight: 320)
                        .clipShape(RoundedRectangle(cornerRadius: 8))
                }
                .buttonStyle(.plain)
            } else if failed {
                Button("图片没加载出来，点一下重试") { attempt += 1 }
                    .buttonStyle(.borderless)
                    .multilineTextAlignment(.leading)
            } else {
                ProgressView()
            }
        }
        .task(id: attempt) {
            guard image == nil else { return }
            failed = false
            let loaded = await library.mmsImage(part, in: message)
            guard !Task.isCancelled else { return }
            image = loaded
            failed = loaded == nil
        }
        .onChange(of: model.live?.link == .online) { _, online in
            if online && image == nil { attempt += 1 }
        }
    }
}

/// Any part of an MMS that is no picture.
private struct MMSAttachment: View {
    let part: MMSPart
    let open: @MainActor () async -> Void
    @State private var opening = false

    var body: some View {
        Button {
            opening = true
            Task {
                await open()
                opening = false
            }
        } label: {
            HStack(spacing: 6) {
                if opening {
                    ProgressView().controlSize(.small)
                } else {
                    Image(systemName: "paperclip").accessibilityHidden(true)
                }
                Text(verbatim: part.label).multilineTextAlignment(.leading)
            }
            .frame(minHeight: 44)
        }
        .buttonStyle(.borderless)
        .disabled(opening)
    }
}
