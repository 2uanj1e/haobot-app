import Foundation
import Observation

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
    public let unread: Int
    public var id: ID { ID(cardID: cardID, peer: peer) }
}

extension Message {
    public var conversationID: Conversation.ID { .init(cardID: deviceId, peer: peer) }

    fileprivate var order: (Date, Int) { (sentAt, id) }
    fileprivate var isUnread: Bool { direction == "in" && !read }
}

public struct MessageFilter: Equatable, Sendable {
    public var search = ""
    public var cardID: String?
    public var unreadOnly = false

    public init() {}

    public func apply(_ messages: [Message], name: (Message) -> String) -> [Message] {
        let query = search.trimmingCharacters(in: .whitespacesAndNewlines)
        let number = phoneKey(query)
        return messages.filter { message in
            guard cardID == nil || cardID == message.deviceId, !unreadOnly || message.isUnread else { return false }
            return query.isEmpty || message.body.localizedCaseInsensitiveContains(query)
                || message.peer.localizedCaseInsensitiveContains(query) || name(message).localizedCaseInsensitiveContains(query)
                || (!number.isEmpty && phoneKey(message.peer).localizedCaseInsensitiveContains(number))
        }.sorted { $0.order > $1.order }
    }
}

public func conversations(_ messages: [Message]) -> [Conversation] {
    Dictionary(grouping: messages, by: \.conversationID).compactMap { id, rows in
        guard let last = rows.max(by: { $0.order < $1.order }) else { return nil }
        return Conversation(cardID: id.cardID, peer: id.peer, last: last, unread: rows.count(where: \.isUnread))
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

    public var canSend: Bool { state != .sending && !text.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty }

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
            state = .failed("家里的证书没通过检查，没发出去")
            shouldSync = false
        } catch APIError.unreachable {
            state = .failed("连不上家里，没发出去")
            shouldSync = false
        } catch APIError.rejected(let reason) {
            state = .failed(reason)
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
        case .unsure: return .toast("网断了，不确定给 \(name) 的短信有没有发出去")
        default: return .none
        }
    }
}

public extension Message {
    var displayBody: String {
        if kind == "mms" { return "彩信要用 SIM 卡流量，这里不下载" }
        if binary { return "这条内容显示不了" }
        return body
    }
}

public func links(in text: String) -> [URL] {
    guard let detector = try? NSDataDetector(types: NSTextCheckingResult.CheckingType.link.rawValue) else { return [] }
    var seen: Set<URL> = []
    return detector.matches(in: text, range: NSRange(text.startIndex..., in: text)).compactMap {
        guard let url = $0.url, let scheme = url.scheme?.lowercased(),
              ["http", "https"].contains(scheme), seen.insert(url).inserted else { return nil }
        return url
    }
}

@MainActor @Observable public final class MessageDrafts {
    private let library: Library
    @ObservationIgnored private var threads: [Conversation.ID: Composer] = [:]
    public private(set) var sheet: Composer
    public var recipient = ""
    public var cardID: String?

    public init(_ library: Library) {
        self.library = library
        sheet = Composer(library)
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
