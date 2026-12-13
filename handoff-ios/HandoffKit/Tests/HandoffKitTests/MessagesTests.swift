import Foundation
import HandoffKit
import Testing

private let sendPath = "/api/messages/send"
private let syncPath = "/api/app/messages"
private let queued = #"{"id":41,"deviceId":"second","peer":"13812345678","direction":"out","sentAt":"2026-12-11T06:50:15Z","status":"sending"}"#

private func message(_ id: Int, card: String = "first", peer: String = "13812345678",
                     fields: [String: Any] = [:]) throws -> Message {
    let row: [String: Any] = ["id": id, "deviceId": card, "peer": peer, "sender": "other",
                              "direction": "in", "sentAt": "2026-12-11T06:50:15Z"]
    return try API.decode(JSONSerialization.data(withJSONObject: row.merging(fields) { _, new in new }))
}

private func body(_ request: URLRequest) throws -> [String: String] {
    if let data = request.httpBody {
        return try #require(JSONSerialization.jsonObject(with: data) as? [String: String])
    }
    let stream = try #require(request.httpBodyStream)
    stream.open()
    defer { stream.close() }
    return try #require(JSONSerialization.jsonObject(with: stream) as? [String: String])
}

@MainActor private func withComposer(_ test: (StubServer, Composer) async throws -> Void) async throws {
    let server = StubServer()
    let folder = try TestFolder()
    defer { server.close(); folder.remove() }
    try await test(server, Composer(Library(api: server.api, folder: folder.url)))
}

@MainActor @Test func sendTimeoutIsNotRetried() async throws {
    try await withComposer { server, composer in
        server.fail(.timedOut)
        server.fail(.networkConnectionLost)
        composer.text = "还有吗？"
        await composer.send(to: "10086", cardID: "second")
        #expect(server.requests.compactMap(\.httpMethod) == ["POST", "GET"])
        #expect(server.requests.compactMap { $0.url?.path } == [sendPath, syncPath])
        #expect(composer.state == .unsure)
        #expect(composer.text == "还有吗？")
        composer.text += "！"
        #expect(composer.state == .idle)
    }
}

@MainActor @Test func sendOffline() async throws {
    try await withComposer { server, composer in
        server.fail(.notConnectedToInternet)
        composer.text = "你好"
        await composer.send(to: "10086", cardID: "first")
        #expect(composer.state == .failed("连不上家里，没发出去"))
        #expect(composer.text == "你好")
        #expect(server.requests.compactMap { $0.url?.path } == [sendPath])
        composer.text = "再问一下"
        #expect(composer.state == .idle)
    }
}

@MainActor @Test func sendRejectedKeepsText() async throws {
    try await withComposer { server, composer in
        server.reply(503, #"{"error":"设备未连接，无法发送"}"#)
        composer.text = "你好"
        await composer.send(to: "10086", cardID: "first")
        #expect(composer.state == .failed("设备未连接，无法发送"))
        #expect(composer.text == "你好")
        #expect(server.requests.compactMap { $0.url?.path } == [sendPath])
    }
}

@MainActor @Test func sendOK() async throws {
    try await withComposer { server, composer in
        let pending = server.exchange()
        server.reply(200, manifest([]))
        let draft = "  正文\n"
        composer.text = draft
        let sending = Task { await composer.send(to: "+8613812345678", cardID: "second") }
        try await waitUntil { !server.requests.isEmpty }
        #expect(composer.state == .sending)
        await composer.send(to: "+8613812345678", cardID: "second")
        #expect(server.requests.count == 1)
        finishReply(pending, queued)
        await sending.value
        let request = try #require(server.requests.first)
        #expect(try body(request) == ["deviceId": "second", "to": "+8613812345678", "text": draft])
        #expect(request.timeoutInterval == 15)
        #expect(server.requests.compactMap(\.httpMethod) == ["POST", "GET"])
        #expect(server.requests.compactMap { $0.url?.path } == [sendPath, syncPath])
        #expect(composer.text.isEmpty)
        #expect(composer.state == .idle)
        #expect(composer.sentMessage?.peer == "13812345678")
    }
}

@MainActor @Test(arguments: [("收到👍", "\n下一条", "\n下一条"), ("收到👍", "🏽", "🏽"),
                             ("改过的草稿", "！", "改过的草稿！")])
func sendKeepsPendingEdits(prefix: String, addition: String, expected: String) async throws {
    try await withComposer { server, composer in
        let pending = server.exchange()
        server.reply(200, manifest([]))
        let draft = "收到👍"
        composer.text = draft
        let sending = Task { await composer.send(to: "13812345678", cardID: "second") }
        try await waitUntil { !server.requests.isEmpty }
        composer.text = prefix
        composer.text += addition
        #expect(!composer.canSend)
        finishReply(pending, queued)
        await sending.value

        let request = try #require(server.requests.first)
        #expect(try body(request)["text"] == draft)
        #expect(server.requests.compactMap(\.httpMethod) == ["POST", "GET"])
        #expect(composer.state == .idle)
        #expect(composer.text == expected)
    }
}

@MainActor @Test func sendOutcomeAndSyncAreIndependent() async throws {
    try await withComposer { server, composer in
        for blank in ["", " \n\t"] {
            composer.text = blank
            await composer.send(to: "10086", cardID: "second")
            #expect(composer.text == blank)
        }
        #expect(server.requests.isEmpty)

        composer.text = "你好"
        server.reply(401, removedPhoneBody)
        await composer.send(to: "10086", cardID: "second")
        #expect(composer.state == .idle)
        #expect(composer.text == "你好")
        #expect(composer.sentMessage == nil)

        server.reply(200, "{}")
        server.reply(200, manifest([]))
        await composer.send(to: "10086", cardID: "second")
        #expect(composer.state == .unsure)
        #expect(composer.text == "你好")

        server.reply(200, queued)
        server.fail(.networkConnectionLost)
        await composer.send(to: "10086", cardID: "second")
        #expect(composer.state == .idle)
        #expect(composer.text.isEmpty)
        #expect(server.requests.compactMap { $0.url?.path } == [sendPath, sendPath, syncPath, sendPath, syncPath])
    }
}

@Test func grouping() throws {
    let older = try message(30, fields: ["sentAt": "2026-12-10T00:00:00Z", "code": "2345"])
    let sent = try message(6, fields: ["direction": "out", "sender": "not the peer"])
    let read = try message(5, fields: ["read": true])
    let second = try message(7, card: "second")
    let rows = [older, second, read, sent]
    let grouped = conversations(rows)
    #expect(grouped.map(\.cardID) == ["second", "first"])
    #expect(grouped.map(\.peer) == ["13812345678", "13812345678"])
    #expect(Set(grouped.map(\.id)).count == 2)
    #expect(grouped.map(\.last.id) == [7, 6])
    #expect(grouped.map(\.unread) == [1, 1])
    #expect(grouped.allSatisfy { $0.last.code == nil })
    #expect(thread(rows, cardID: "first", peer: "13812345678").map(\.id) == [30, 5, 6])
}

@MainActor @Test func searching() throws {
    let peer = "+86 138 1234 5678"
    let older = try message(2, peer: peer, fields: ["body": "快递 Box"])
    let newer = try message(6, peer: peer, fields: ["body": "到货", "read": true])
    let other = try message(4, card: "second", peer: "10086", fields: ["body": "快递到了"])
    let outgoing = try message(5, peer: peer, fields: ["body": "快递签收", "direction": "out"])
    let rows = [older, newer, other, outgoing]
    let book = NameBook()
    book.set([(name: "张师傅 Alex", numbers: ["13812345678"])])
    var filter = MessageFilter()
    func matches() -> [Message] { filter.apply(rows) { book.name($0.peer, server: $0.name) } }
    for query in ["138 1234", "+86138 1234", "张师傅", "alex"] {
        filter.search = query
        #expect(matches().map(\.id) == [6, 5, 2])
    }
    filter.search = "box"
    #expect(conversations(matches()).map(\.last.id) == [2])
    filter.search = "快递"
    #expect(matches().map(\.id) == [5, 4, 2])
    filter.unreadOnly = true
    #expect(matches().map(\.id) == [4, 2])
    filter.cardID = "first"
    #expect(matches().map(\.id) == [2])
}

@Test func parts() {
    #expect(smsParts("") == 0)
    for (value, count, expected) in [("字", 70, 1), ("字", 71, 2), ("A", 160, 1), ("A", 161, 2),
                                     ("^", 80, 1), ("^", 81, 2), ("🙂", 35, 1), ("🙂", 36, 2),
                                     ("A", 307, 3), ("字", 135, 3), ("\r\n", 80, 1)] {
        #expect(smsParts(String(repeating: value, count: count)) == expected)
    }
}

@Test func messageContentFlags() throws {
    let legacy = try message(1)
    #expect(legacy.complete)
    #expect(!legacy.binary)
    let partial = try message(2, fields: ["complete": false, "binary": true])
    #expect(!partial.complete)
    #expect(partial.binary)
}

@MainActor @Test func resendAndDeleteThenSync() async throws {
    let server = StubServer()
    let folder = try TestFolder()
    defer { server.close(); folder.remove() }
    let library = Library(api: server.api, folder: folder.url)
    let failed = try message(41, card: "second", fields: ["direction": "out", "status": "failed"])
    server.reply(200, queued)
    server.reply(200, manifest([(0, 1)]))
    server.reply(200, #"{"items":[\#(queued)]}"#)
    try await library.resend(failed)
    #expect(library.messages.map(\.id) == [failed.id])
    server.reply(200, manifest([(0, 1)]))
    server.reply(200, #"{"affected":1}"#)
    server.reply(200, manifest([]))
    try await library.deleteConversation(cardID: failed.deviceId, peer: failed.peer, upTo: failed.id)
    #expect(library.messages.isEmpty)
    let requests = server.requests
    #expect(requests.compactMap { $0.url?.path } == [
        "/api/messages/41/resend", syncPath, syncPath + "/0", syncPath, "/api/conversations/delete", syncPath
    ])
    #expect(requests.compactMap(\.httpMethod) == ["POST", "GET", "GET", "GET", "POST", "GET"])
    let retry = try #require(requests.first)
    #expect(retry.httpBody == nil && retry.httpBodyStream == nil)
    let deletion = try #require(requests.first { $0.url?.path == "/api/conversations/delete" })
    #expect(try body(deletion) == ["deviceId": "second", "peer": "13812345678"])
}

@MainActor @Test(arguments: [true, false]) func resendSyncsAfterTimeout(syncSucceeds: Bool) async throws {
    let server = StubServer()
    let folder = try TestFolder()
    defer { server.close(); folder.remove() }
    let library = Library(api: server.api, folder: folder.url)
    let failed = try message(41, card: "second", fields: ["direction": "out", "status": "failed"])
    server.fail(.timedOut)
    if syncSucceeds {
        server.reply(200, manifest([(0, 1)]))
        server.reply(200, #"{"items":[\#(queued)]}"#)
    } else {
        server.fail(.notConnectedToInternet)
    }

    await #expect(throws: APIError.lost) { try await library.resend(failed) }
    let paths = ["/api/messages/41/resend", syncPath] + (syncSucceeds ? [syncPath + "/0"] : [])
    #expect(server.requests.compactMap { $0.url?.path } == paths)
    #expect(server.requests.compactMap(\.httpMethod) == (syncSucceeds ? ["POST", "GET", "GET"] : ["POST", "GET"]))
    if syncSucceeds {
        #expect(library.messages.first?.id == failed.id)
        #expect(library.messages.first?.status == "sending")
    }
}

@Test func recipientNumbers() {
    #expect(smsRecipient(" +86 138-1234-5678 ") == "+8613812345678")
    #expect(smsRecipient("10086") == "10086")
    #expect(smsRecipient("+1\u{a0}555\u{202f}0123") == "+15550123")
    #expect(smsRecipient("555\u{2011}0123") == "5550123")
    for invalid in ["", " - ", "+", "12+3", "++123", "12a3", "1.2", "123\n456", "12\t3"] {
        #expect(smsRecipient(invalid) == nil)
    }
}

@MainActor @Test func markReadSkipsThreadsWithoutUnreadIncoming() async throws {
    let server = StubServer()
    let folder = try TestFolder()
    defer { server.close(); folder.remove() }
    let library = Library(api: server.api, folder: folder.url)
    server.reply(200, manifest([(0, 1)]))
    server.reply(200, #"""
        {"items":[
          {"id":1,"deviceId":"first","peer":"10086","direction":"in","read":true,"sentAt":"2026-01-02T00:00:00Z"},
          {"id":2,"deviceId":"first","peer":"10086","direction":"out","read":false,"sentAt":"2026-01-02T00:00:00Z"},
          {"id":3,"deviceId":"second","peer":"10086","direction":"in","read":false,"sentAt":"2026-01-02T00:00:00Z"},
          {"id":4,"deviceId":"first","peer":"10010","direction":"in","read":false,"sentAt":"2026-01-02T00:00:00Z"}
        ]}
        """#)
    try await library.sync(.messages)
    #expect(library.messages.count == 4)
    try await library.markRead(cardID: "first", peer: "10086")
    #expect(server.requests.compactMap(\.httpMethod) == ["GET", "GET"])
}

@MainActor @Test func certificateStopsSend() async throws {
    try await withComposer { server, composer in
        server.fail(.serverCertificateUntrusted)
        composer.text = "你好"
        await composer.send(to: "10086", cardID: "first")
        #expect(composer.state == .failed("家里的证书没通过检查，没发出去"))
        #expect(composer.text == "你好")
    }
}

@MainActor @Test(arguments: [true, false]) func guardedDeletion(newIncoming: Bool) async throws {
    let server = StubServer()
    let folder = try TestFolder()
    defer { server.close(); folder.remove() }
    let library = Library(api: server.api, folder: folder.url)
    if newIncoming {
        server.reply(200, manifest([(0, 1)]))
        server.reply(200, messagePage([1, 2]))
    } else { server.fail(.cannotConnectToHost) }
    await #expect(throws: newIncoming ? APIError.rejected("刚来了新短信，没有删") : .unreachable) {
        try await library.deleteConversation(cardID: "sim", peer: "p", upTo: 1)
    }
    #expect(server.requests.compactMap(\.httpMethod) == (newIncoming ? ["GET", "GET"] : ["GET"]))
}

@MainActor @Test func resendOnlyOnceWhilePending() async throws {
    let server = StubServer()
    let folder = try TestFolder()
    defer { server.close(); folder.remove() }
    let library = Library(api: server.api, folder: folder.url)
    let failed = try message(41)
    let pending = server.exchange()
    defer { pending.finish() }
    server.reply(200, manifest([]))
    let first = Task { try await library.resend(failed) }
    try await waitUntil { server.requests.count == 1 }
    #expect(library.resending == [41])
    try await library.resend(failed)
    #expect(server.requests.count == 1)
    finishReply(pending, queued)
    try await first.value
    #expect(library.resending.isEmpty)
}

@Test func messageLinksAndLabels() throws {
    let urls = links(in: "https://example.com/a mailto:a@example.com http://example.org/b https://example.com/a")
    #expect(urls.map(\.absoluteString) == ["https://example.com/a", "http://example.org/b"])
    #expect(try message(1, fields: ["body": "正文"]).displayBody == "正文")
    #expect(try message(2, fields: ["binary": true]).displayBody == "这条内容显示不了")
    #expect(try message(3, fields: ["kind": "mms"]).displayBody == "彩信要用 SIM 卡流量，这里不下载")
    let status: Status = try API.decode(Data(#"{"devices":[{"id":"a"},{"id":"b","name":"主号"}]}"#.utf8))
    #expect(status.devices.map(\.smsLabel) == ["SIM 卡", "主号"])
}

@MainActor @Test(arguments: [true, false], [true, false]) func draftSurvivesSend(sheet: Bool, lost: Bool) async throws {
    let server = StubServer()
    let folder = try TestFolder()
    defer { server.close(); folder.remove() }
    let library = Library(api: server.api, folder: folder.url)
    let drafts = MessageDrafts(library)
    let id = Conversation.ID(cardID: "second", peer: "10086")
    func reopen() -> Composer { sheet ? drafts.sheet : drafts.thread(id) }
    drafts.recipient = id.peer
    drafts.cardID = id.cardID
    reopen().text = "正文"
    let exchange = server.exchange()
    defer { exchange.finish() }
    if lost { server.reply(200, manifest([])) }
    var feedback: Composer.Feedback?
    var visible = true
    let sending = Task {
        await drafts.send(to: id, newMessage: sheet) { composer in
            #expect(composer.feedback(name: "客服", visible: true, newMessage: sheet) == .none)
            feedback = composer.feedback(name: "客服", visible: visible, newMessage: sheet)
        }
    }
    try await waitUntil { server.requests.count == 1 }
    #expect(reopen().state == .sending)
    visible = false
    exchange.yield(.failure(lost ? .timedOut : .cannotConnectToHost))
    await sending.value
    #expect(reopen().state == (lost ? .unsure : .failed("连不上家里，没发出去")))
    #expect(feedback == .toast(lost ? "网断了，不确定给 客服 的短信有没有发出去" : "给 客服 的短信没发出去"))
    #expect(reopen().text == "正文")
    #expect(drafts.recipient == "10086" && drafts.cardID == "second")
    #expect(drafts.thread(.init(cardID: "other", peer: id.peer)).text.isEmpty)
    let replacement = MessageDrafts(library)
    #expect(replacement.sheet.text.isEmpty && replacement.thread(id).text.isEmpty)
}

@MainActor @Test func newMessageStartsEmptyAfterSendOrDiscard() async throws {
    let server = StubServer()
    let folder = try TestFolder()
    defer { server.close(); folder.remove() }
    let drafts = MessageDrafts(Library(api: server.api, folder: folder.url))
    let id = Conversation.ID(cardID: "second", peer: "13812345678")
    for discard in [true, false] {
        drafts.recipient = id.peer
        drafts.cardID = id.cardID
        drafts.sheet.text = "正文"
        if discard {
            drafts.clearSheet()
        } else {
            server.reply(200, queued)
            server.reply(200, manifest([]))
            var sent: Conversation.ID?
            await drafts.send(to: id, newMessage: true) { composer in
                sent = composer.sentMessage?.conversationID
                #expect(composer.feedback(name: "客服", visible: true, newMessage: true) == .open(id))
                #expect(composer.feedback(name: "客服", visible: false, newMessage: true) == .none)
                #expect(composer.feedback(name: "客服", visible: true, newMessage: false) == .none)
            }
            #expect(sent == id)
        }
        #expect(drafts.sheet.text.isEmpty && drafts.sheet.state == .idle)
        #expect(drafts.recipient.isEmpty && drafts.cardID == nil)
    }
}
