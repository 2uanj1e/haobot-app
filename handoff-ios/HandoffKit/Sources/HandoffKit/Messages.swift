import Foundation
import Observation
import UniformTypeIdentifiers

public struct Conversation: Identifiable, Equatable, Sendable {
    public struct ID: Hashable, Sendable {
        public let cardID: String
        public let peer: String

        public init(cardID: String, peer: String) {
            self.cardID = cardID
            self.peer = peer
        }
    }
    public let cardID: String
    public let peer: String
    public let last: Message
    public let category: String
    public let unread: Int
    public var id: ID { ID(cardID: cardID, peer: peer) }
}

extension Message {
    public var conversationID: Conversation.ID { .init(cardID: deviceId, peer: peer) }

    /// Its code while that may still work. With an older one it is a message like any other.
    public func freshCode(now: Date) -> String? {
        guard let code, !code.isEmpty, aroundNow(now).contains(sentAt) else { return nil }
        return code
    }

    fileprivate var order: (Date, Int) { (sentAt, id) }
    fileprivate var isUnread: Bool { direction == "in" && !read }
}

public struct MessageFilter: Equatable, Sendable {
    public var search = ""
    public var cardID: String?
    public var category: String?
    public var unreadOnly = false

    public init() {}

    public func apply(_ messages: [Message], name: (Message) -> String) -> [Message] {
        matching(messages, name: name).rows.sorted { $0.order > $1.order }
    }

    fileprivate func matching(_ messages: [Message], name: (Message) -> String)
        -> (rows: [Message], latest: [Conversation.ID: Message]) {
        let query = search.trimmingCharacters(in: .whitespacesAndNewlines)
        let number = phoneKey(query)
        // Decide on the whole thread before a search or unread filter can hide its latest message.
        var latest: [Conversation.ID: Message] = [:]
        if category != nil || unreadOnly || !query.isEmpty {
            latest = Dictionary(messages.lazy.map { ($0.conversationID, $0) },
                                uniquingKeysWith: { $0.order > $1.order ? $0 : $1 })
        }
        let rows = messages.filter { message in
            guard cardID == nil || cardID == message.deviceId, !unreadOnly || message.isUnread else { return false }
            if let category, latest[message.conversationID]?.category != category { return false }
            return query.isEmpty || message.body.localizedCaseInsensitiveContains(query)
                || message.mmsText.localizedCaseInsensitiveContains(query)
                || message.peer.localizedCaseInsensitiveContains(query) || name(message).localizedCaseInsensitiveContains(query)
                || (!number.isEmpty && phoneKey(message.peer).localizedCaseInsensitiveContains(number))
        }
        return (rows, latest)
    }
}

public func conversations(_ messages: [Message], filter: MessageFilter = .init(),
                          name: (Message) -> String = { _ in "" }) -> [Conversation] {
    let matches = filter.matching(messages, name: name)
    return Dictionary(grouping: matches.rows, by: \.conversationID).compactMap { id, rows in
        guard let last = rows.max(by: { $0.order < $1.order }) else { return nil }
        return Conversation(cardID: id.cardID, peer: id.peer, last: last,
                            category: (matches.latest[id] ?? last).category, unread: rows.count(where: \.isUnread))
    }.sorted { $0.last.order > $1.last.order }
}

public func thread(_ messages: [Message], cardID: String, peer: String) -> [Message] {
    messages.filter { $0.deviceId == cardID && $0.peer == peer }.sorted { $0.order < $1.order }
}

private let gsmBasic = Set("@£$¥èéùìòÇ\nØø\rÅåΔ_ΦΓΛΩΠΨΣΘΞÆæßÉ !\"#¤%&'()*+,-./0123456789:;<=>?¡ABCDEFGHIJKLMNOPQRSTUVWXYZÄÖÑÜ§¿abcdefghijklmnopqrstuvwxyzäöñüà".unicodeScalars)
private let gsmExtended = Set("^{}\\[~]|€\u{c}".unicodeScalars)

public func smsParts(_ text: String) -> Int {
    var septets = 0
    for scalar in text.unicodeScalars {
        if gsmBasic.contains(scalar) { septets += 1 }
        else if gsmExtended.contains(scalar) { septets += 2 }
        else {
            let units = text.utf16.count
            return units <= 70 ? 1 : (units + 66) / 67
        }
    }
    if septets == 0 { return 0 }
    return septets <= 160 ? 1 : (septets + 152) / 153
}

/// The gateway refuses a longer message.
public let maxSMSParts = 10

extension Card {
    /// Why no SMS can be sent with this card, nil when one can. Names the card if it isn't the only one.
    /// The gateway refuses by the same: texts go the way of the card's calls.
    public func smsIssue(named: Bool) -> String? {
        let why: String
        if !online || !connected || !enabled || modem.sim != "READY" || modem.functionality == 4 || !smsReady {
            let now = state
            why = now.tone == .good ? "没准备好" : now.label
        } else if let voice, voice.state == .switching {
            why = voice.label
        } else if voice?.using == .host, voice?.state == .down || voice?.state == .starting {
            why = modem.registered ? "主机还没登记上" : "无服务"
        } else if voice?.using == .module, voice?.state == .down, modem.registered {
            why = "模组自带的 VoLTE 关着"
        } else {
            return nil
        }
        return (named ? smsLabel : "") + "现在发不了：" + why
    }
}

public func smsRecipient(_ text: String) -> String? {
    let number = String(text.unicodeScalars.filter {
        let category = $0.properties.generalCategory
        return category != .spaceSeparator && category != .dashPunctuation
    })
    let digits = number.dropFirst(number.hasPrefix("+") ? 1 : 0)
    guard !digits.isEmpty, digits.allSatisfy({ $0.isASCII && $0.isNumber }) else { return nil }
    return number
}

@MainActor @Observable public final class Composer {
    public enum State: Equatable, Sendable { case idle, sending, failed(String), unsure }
    private let library: Library

    public private(set) var state: State = .idle
    public private(set) var sentMessage: Message?
    public var text = "" {
        didSet {
            guard text != oldValue else { return }
            switch state {
            case .failed, .unsure: state = .idle
            case .idle, .sending: break
            }
        }
    }

    public init(_ library: Library) { self.library = library }

    public var canSend: Bool {
        state != .sending && !text.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty && smsParts(text) <= maxSMSParts
    }

    public func send(to number: String, cardID: String, finished: () -> Void = {}) async {
        guard canSend else { return }
        var shouldSync = true
        let draft = text
        state = .sending
        sentMessage = nil
        do {
            sentMessage = try await library.sendMessage(to: number, cardID: cardID, text: draft)
            // Appending a combining mark can extend the last character of the submitted text.
            if text.unicodeScalars.starts(with: draft.unicodeScalars) {
                text.unicodeScalars.removeFirst(draft.unicodeScalars.count)
            }
            state = .idle
        } catch APIError.untrusted {
            state = .failed("家里的证书过期或不受信任，没发出去")
            shouldSync = false
        } catch APIError.unreachable {
            state = .failed("连不上家里，没发出去")
            shouldSync = false
        } catch APIError.rejected(let reason) {
            let text = switch reason {
            case "模组未连接": "卡没连上，没发出去"
            case "SIM 卡未就绪，暂时无法发送短信": "卡还没准备好，没发出去"
            default: operationErrorText(APIError.rejected(reason)) ?? reason
            }
            state = .failed(text)
            shouldSync = false
        } catch APIError.unpaired {
            state = .idle
            shouldSync = false
        } catch {
            // Without a readable acknowledgement, the gateway may already have queued the SMS.
            state = .unsure
        }
        finished()
        if shouldSync { try? await library.sync(.messages) }
    }

    public enum Feedback: Equatable, Sendable {
        case none, toast(String), open(Conversation.ID)
    }

    public func feedback(name: String, visible: Bool, newMessage: Bool) -> Feedback {
        if visible {
            if newMessage, let sentMessage { return .open(sentMessage.conversationID) }
            return .none
        }
        switch state {
        case .failed: return .toast("给 \(name) 的短信没发出去")
        case .unsure: return .toast("家里没回应，不确定给 \(name) 的短信有没有发出去")
        default: return .none
        }
    }
}

private extension MMSPart {
    var mediaType: String {
        contentType.prefix { $0 != ";" }.trimmingCharacters(in: .whitespaces).lowercased()
    }
}

private func sizeText(_ bytes: Int) -> String {
    let label = bytes.formatted(.byteCount(style: .binary, allowedUnits: .all).locale(Locale(identifier: "zh_CN")))
    return label.replacingOccurrences(of: "\u{a0}", with: " ").uppercased()
}

extension MMSPart {
    /// How the thread lists it when it is no picture.
    public var label: String {
        let given = (name ?? "").trimmingCharacters(in: .whitespacesAndNewlines)
        return (given.isEmpty ? "附件" : given) + (size > 0 ? " · " + sizeText(size) : "")
    }

    /// For the file a viewer opens, which goes by the extension. The sender chose the name: keep it out of other folders.
    var fileName: String {
        let given = (name ?? "").split { $0 == "/" || $0 == "\\" }.last.map(String.init) ?? ""
        var title = given.components(separatedBy: .controlCharacters).joined()
        var type = (title as NSString).pathExtension
        if !type.isEmpty, UTType(filenameExtension: type)?.isDynamic == false {
            title = (title as NSString).deletingPathExtension
        } else {
            type = UTType(mimeType: mediaType)?.preferredFilenameExtension ?? ""
        }
        title = String(title.trimmingCharacters(in: CharacterSet(charactersIn: ". ")).prefix(60))
        if title.isEmpty { title = isImage ? "图片" : "附件" }
        return type.isEmpty ? title : "\(title).\(type)"
    }
}

public extension Message {
    var isDownloadedMMS: Bool { kind == "mms" && mmsState == "downloaded" }
    var canDownloadMMS: Bool {
        kind == "mms" && direction == "in" && mmsState != "downloaded" && mmsState != "downloading"
    }

    func mmsInfo(now: Date) -> String {
        guard kind == "mms", !isDownloadedMMS else { return "" }
        var info: [String] = []
        // Otherwise the bubble itself says it.
        if mmsState == "failed", !mmsSubject.isEmpty { info.append("主题：\(mmsSubject)") }
        if let size = mmsSize, size > 0 { info.append(sizeText(size)) }
        if let expiry = mmsExpiry {
            let date = Calendar(identifier: .gregorian).dateComponents([.month, .day], from: expiry)
            info.append(expiry <= now ? "已过期，可能下载不到" : "\(date.month!)月\(date.day!)日前可下载")
        }
        return info.joined(separator: " · ")
    }

    /// Of a picture message that is still at the carrier; its body holds nothing else.
    private var mmsSubject: String { body.trimmingCharacters(in: .whitespacesAndNewlines) }

    /// Whether its text is what was sent, and not this app's words about it.
    var hasOwnText: Bool { isDownloadedMMS ? !mmsText.isEmpty : kind != "mms" && !binary && !body.isEmpty }

    var mmsText: String {
        guard isDownloadedMMS else { return "" }
        return mmsParts.filter { $0.mediaType != "application/smil" }
            .compactMap { $0.text?.trimmingCharacters(in: .whitespacesAndNewlines) }
            .filter { !$0.isEmpty }.joined(separator: "\n")
    }

    var mmsAttachments: [MMSPart] {
        guard isDownloadedMMS else { return [] }
        return mmsParts.filter { part in
            let type = part.mediaType
            return part.text == nil && type != "application/smil" && type != "text/plain"
        }
    }

    var displayBody: String {
        if isDownloadedMMS {
            let text = mmsText
            if !text.isEmpty { return text }
            let labels = mmsAttachments.map { $0.isImage ? "[图片]" : "[附件]" }
            return labels.isEmpty ? "彩信内容为空" : labels.joined(separator: " ")
        }
        if kind == "mms" {
            if mmsState == "failed" {
                guard let mmsError, !mmsError.isEmpty else { return "彩信下载失败" }
                return "彩信下载失败：\(mmsError)"
            }
            return mmsSubject.isEmpty ? "彩信" : "彩信：\(mmsSubject)"
        }
        if binary { return "这条内容显示不了" }
        return body
    }
}

/// Every web address in a text, with its place.
public func webLinks(in text: String) -> [(range: Range<String.Index>, url: URL)] {
    guard let detector = try? NSDataDetector(types: NSTextCheckingResult.CheckingType.link.rawValue) else { return [] }
    var found: [(range: Range<String.Index>, url: URL)] = []
    for match in detector.matches(in: text, range: NSRange(text.startIndex..., in: text)) {
        guard let url = match.url, let scheme = url.scheme?.lowercased(), ["http", "https"].contains(scheme),
              let range = Range(match.range, in: text) else { continue }
        found.append((range, url))
    }
    return found
}

public func links(in text: String) -> [URL] {
    var seen: Set<URL> = []
    return webLinks(in: text).map { $0.url }.filter { seen.insert($0).inserted }
}

@MainActor @Observable public final class MessageDrafts {
    private let library: Library
    @ObservationIgnored private var threads: [Conversation.ID: Composer] = [:]
    public private(set) var sheet: Composer
    public var recipient = ""
    public var cardID: String?
    /// The system's contact list gives the name of whoever is picked there, without access to the contacts.
    private var picked: (number: String, name: String)?

    public init(_ library: Library) {
        self.library = library
        sheet = Composer(library)
    }

    public func pick(_ number: String, name: String) {
        recipient = number
        picked = (number, name)
    }

    /// Nil once the number is another one.
    public var pickedName: String? {
        guard let picked, picked.number == recipient, !picked.name.isEmpty else { return nil }
        return picked.name
    }

    public func thread(_ id: Conversation.ID) -> Composer {
        if let composer = threads[id] { return composer }
        let composer = Composer(library)
        threads[id] = composer
        return composer
    }

    public func clearSheet() {
        recipient = ""
        cardID = nil
        picked = nil
        sheet = Composer(library)
    }

    public func send(to id: Conversation.ID, newMessage: Bool, finished: (Composer) -> Void) async {
        let composer = newMessage ? sheet : thread(id)
        await composer.send(to: id.peer, cardID: id.cardID) {
            if newMessage, composer.sentMessage != nil { clearSheet() }
            finished(composer)
        }
    }
}
