import CryptoKit
import Foundation
import UserNotifications

/// What the notification extension leaves in a notification for the app.
public enum NoteKey {
    public static let open = "open", code = "code", card = "card", peer = "peer"
    /// Notifications that carry a code get the Copy button, and the expanded
    /// view (HandoffCode) where it is pressed.
    public static let codeCategory = "code", copyAction = "copy"
    static let home = "phonehandoff://home"
}

/// Opens a sealed notification into what the phone shows. A key that can't
/// be read yet (before the first unlock) or doesn't match leaves the fixed
/// text, and a tap opens the home page.
public func openedNote(_ original: UNNotificationContent, key: SymmetricKey?) -> UNNotificationContent {
    let content = (original.mutableCopy() as? UNMutableNotificationContent) ?? UNMutableNotificationContent()
    var info = original.userInfo
    defer { content.userInfo = info }
    // The sealed text is no use once opened, and none if it can't be.
    info["h"] = nil
    guard let note = try? notePush(from: original.userInfo, key: key) else {
        content.title = "号码托管"
        content.subtitle = ""
        content.body = "有一条新通知"
        info[NoteKey.open] = NoteKey.home
        return content
    }
    content.title = note.title
    content.subtitle = note.subtitle
    content.body = note.body
    if let thread = note.thread { content.threadIdentifier = thread }
    info[NoteKey.open] = note.open?.absoluteString ?? NoteKey.home
    if let code = note.code, !code.isEmpty {
        content.categoryIdentifier = NoteKey.codeCategory
        info[NoteKey.code] = code
    }
    info[NoteKey.card] = note.cardID
    info[NoteKey.peer] = note.peer
    return content
}

/// Read back by the app when a notification is shown, tapped or copied.
public struct NoteInfo: Equatable, Sendable {
    public let open: URL?
    public let code: String?
    public let conversation: Conversation.ID?

    public init(_ info: [AnyHashable: Any]) {
        open = (info[NoteKey.open] as? String).flatMap(URL.init(string:))
        code = (info[NoteKey.code] as? String).flatMap { $0.isEmpty ? nil : $0 }
        if let card = info[NoteKey.card] as? String, let peer = info[NoteKey.peer] as? String {
            conversation = Conversation.ID(cardID: card, peer: peer)
        } else {
            conversation = nil
        }
    }

    /// What the button puts on the clipboard: the code for Copy, else nothing.
    public func copied(by action: String) -> String? {
        action == NoteKey.copyAction ? code : nil
    }
}
