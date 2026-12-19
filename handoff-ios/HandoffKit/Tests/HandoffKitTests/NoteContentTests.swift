import CryptoKit
import Foundation
import Testing
import UserNotifications
@testable import HandoffKit

private let key = SymmetricKey(data: Data(repeating: 9, count: 32))

/// What Apple delivers: the fixed text and the sealed note, as the server sends it.
private func delivered(_ json: String, key sealKey: SymmetricKey = key) throws -> UNNotificationContent {
    let content = UNMutableNotificationContent()
    content.title = "号码托管"
    content.body = "有一条新通知"
    let sealed = try #require(AES.GCM.seal(Data(json.utf8), using: sealKey).combined).base64EncodedString()
    content.userInfo = ["aps": ["mutable-content": 1], "h": sealed]
    return content
}

@Test func openedSMSWithCode() throws {
    let json = #"{"v":1,"t":"sms","title":"招商银行 验证码 384921","subtitle":"主号","body":"【招商银行】验证码384921","#
        + #""code":"384921","card":"866000000001001","peer":"95555","#
        + #""open":"phonehandoff://messages?card=866000000001001&peer=95555","thread":"sms:866000000001001:95555"}"#
    let content = openedNote(try delivered(json), key: key)
    #expect(content.title == "招商银行 验证码 384921")
    #expect(content.subtitle == "主号")
    #expect(content.body == "【招商银行】验证码384921")
    #expect(content.threadIdentifier == "sms:866000000001001:95555")
    #expect(content.categoryIdentifier == NoteKey.codeCategory)
    #expect(content.userInfo["h"] == nil)
    #expect(content.userInfo["aps"] != nil)

    let note = NoteInfo(content.userInfo)
    #expect(note.open == URL(string: "phonehandoff://messages?card=866000000001001&peer=95555"))
    #expect(note.code == "384921")
    #expect(note.conversation == Conversation.ID(cardID: "866000000001001", peer: "95555"))
}

@Test func copyButtonTakesTheCode() {
    let note = NoteInfo([NoteKey.code: "384921", NoteKey.card: "866000000001001", NoteKey.peer: "95555"])
    #expect(note.copied(by: NoteKey.copyAction) == "384921")
    #expect(note.copied(by: UNNotificationDefaultActionIdentifier) == nil)
    #expect(note.copied(by: UNNotificationDismissActionIdentifier) == nil)
    #expect(NoteInfo([NoteKey.code: ""]).copied(by: NoteKey.copyAction) == nil)
    #expect(NoteInfo([:]).copied(by: NoteKey.copyAction) == nil)
}

/// The Copy button is pressed in the expanded notification, which copies: a
/// button on a notification wakes the app in the background, where iOS drops
/// what it puts on the clipboard. So the expanded view must be on codes.
@Test func expandedViewIsOnCodes() throws {
    let plist = URL(filePath: #filePath).deletingLastPathComponent()
        .appending(path: "../../../Config/Code-Info.plist").standardized
    let info = try #require(NSDictionary(contentsOf: plist) as? [String: Any])
    let ext = try #require(info["NSExtension"] as? [String: Any])
    #expect(ext["NSExtensionPointIdentifier"] as? String == "com.apple.usernotifications.content-extension")
    let attributes = try #require(ext["NSExtensionAttributes"] as? [String: Any])
    #expect(attributes["UNNotificationExtensionCategory"] as? String == NoteKey.codeCategory)
}

@Test func openedCallNote() throws {
    let json = #"{"v":1,"t":"summary","title":"需要回拨 · 张师傅","body":"明天上午来修热水器","#
        + #""open":"phonehandoff://calls?record=6","thread":"calls"}"#
    let content = openedNote(try delivered(json), key: key)
    #expect(content.title == "需要回拨 · 张师傅")
    #expect(content.subtitle == "")
    #expect(content.threadIdentifier == "calls")
    #expect(content.categoryIdentifier == "")
    let note = NoteInfo(content.userInfo)
    #expect(note.open == URL(string: "phonehandoff://calls?record=6"))
    #expect(note.code == nil)
    #expect(note.conversation == nil)
}

@Test func noteWithoutLinkOpensHome() throws {
    let content = openedNote(try delivered(#"{"v":1,"t":"sms","title":"95555","code":""}"#), key: key)
    #expect(content.title == "95555")
    #expect(content.categoryIdentifier == "")
    #expect(NoteInfo(content.userInfo) == NoteInfo([NoteKey.open: "phonehandoff://home"]))
}

@Test(arguments: ["wrong key", "no key", "no note", "garbled", "version 2"])
func unreadableNote(_ problem: String) throws {
    let json = #"{"v":1,"t":"sms","title":"不该看到","code":"1234","card":"1","peer":"2","open":"phonehandoff://messages"}"#
    var original = try delivered(json)
    var openKey: SymmetricKey? = key
    switch problem {
    case "wrong key": openKey = SymmetricKey(data: Data(repeating: 1, count: 32))
    case "no key": openKey = nil
    case "no note":
        let copy = try #require(original.mutableCopy() as? UNMutableNotificationContent)
        copy.userInfo = ["aps": ["mutable-content": 1]]
        original = copy
    case "garbled":
        let copy = try #require(original.mutableCopy() as? UNMutableNotificationContent)
        copy.userInfo = ["h": "不是密文"]
        original = copy
    default: original = try delivered(json.replacingOccurrences(of: #""v":1"#, with: #""v":2"#))
    }
    let content = openedNote(original, key: openKey)
    #expect(content.title == "号码托管")
    #expect(content.subtitle == "")
    #expect(content.body == "有一条新通知")
    #expect(content.categoryIdentifier == "")
    #expect(content.userInfo["h"] == nil)
    #expect(NoteInfo(content.userInfo) == NoteInfo([NoteKey.open: "phonehandoff://home"]))
}
