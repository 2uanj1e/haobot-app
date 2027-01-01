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

@MainActor @Test(arguments: [("设备未连接，无法发送", "卡没连上，没发出去"),
                             ("SIM 卡未就绪，暂时无法发送短信", "卡还没准备好，没发出去"),
                             ("设备已停用，请先在设备页启用", "这张卡已停用，要在网页的「SIM 卡」里启用"),
                             ("这张卡已停用，请先在“SIM 卡”页启用", "这张卡已停用，要在网页的「SIM 卡」里启用"),
                             ("短信内容太长", "短信内容太长")])
func sendRejectedKeepsText(reason: String, shown: String) async throws {
    try await withComposer { server, composer in
        server.reply(503, #"{"error":"\#(reason)"}"#)
        composer.text = "你好"
        await composer.send(to: "10086", cardID: "first")
        #expect(composer.state == .failed(shown))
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

@Test func categoryFilterUsesLastMessageInEachConversation() throws {
    // 以整段会话的最后一条为准。旧消息命中分类、搜索或未读条件，都不能改变会话分类。
    let older = try message(30, fields: ["sentAt": "2026-12-10T00:00:00Z", "category": "验证码", "body": "登录"])
    let latest = try message(3, fields: ["kind": "mms", "category": "通知提醒", "read": true])
    let secondCard = try message(5, card: "second", fields: ["category": "验证码"])
    let previous = try message(6, peer: "10086", fields: ["category": "验证码"])
    let uncategorized = try message(7, peer: "10086", fields: ["direction": "out"])
    let rows = [latest, older, uncategorized, secondCard, previous]
    var filter = MessageFilter()
    func matches() -> [Conversation] { conversations(rows, filter: filter) }

    filter.category = "验证码"
    #expect(matches().map(\.last.id) == [5])
    #expect(filter.apply(rows) { _ in "" }.map(\.id) == [5])
    filter.cardID = "first"
    filter.unreadOnly = true
    filter.search = "登录"
    #expect(matches().isEmpty)
    filter.category = "通知提醒"
    #expect(matches().map(\.last.id) == [30])
    #expect(matches().first?.category == "通知提醒")
    filter.category = nil
    #expect(matches().first?.category == "通知提醒")
    filter.category = "通知提醒"
    filter.search = ""
    filter.unreadOnly = false
    #expect(matches().map(\.last.id) == [3])
    #expect(matches().first?.unread == 1)
    filter.category = nil
    #expect(matches().map(\.last.id) == [7, 3])
}

@Test func parts() {
    #expect(smsParts("") == 0)
    for (value, count, expected) in [("字", 70, 1), ("字", 71, 2), ("A", 160, 1), ("A", 161, 2),
                                     ("^", 80, 1), ("^", 81, 2), ("🙂", 35, 1), ("🙂", 36, 2),
                                     ("A", 307, 3), ("字", 135, 3), ("\r\n", 80, 1)] {
        #expect(smsParts(String(repeating: value, count: count)) == expected)
    }
}

@MainActor @Test func tooLongToSend() async throws {
    try await withComposer { _, composer in
        composer.text = String(repeating: "字", count: 670)
        #expect(smsParts(composer.text) == maxSMSParts && composer.canSend)
        composer.text += "字"
        #expect(!composer.canSend)
    }
}

@Test func codesGetOld() throws {
    let now = try #require(goTime("2026-12-11T06:50:15Z"))
    func code(_ age: Double, _ code: String? = "2345") throws -> String? {
        var fields: [String: Any] = ["sentAt": now.addingTimeInterval(-age).ISO8601Format()]
        fields["code"] = code
        return try message(1, fields: fields).freshCode(now: now)
    }
    #expect(try code(0) == "2345" && code(86_400) == "2345" && code(-3600) == "2345")
    #expect(try code(86_401) == nil && code(-3601) == nil)
    #expect(try code(0, "") == nil && code(0, nil) == nil)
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

@MainActor @Test func markAllReadOnlyPostsVisibleUnreadThreadsThenSyncsOnce() async throws {
    let server = StubServer()
    let folder = try TestFolder()
    defer { server.close(); folder.remove() }
    let library = Library(api: server.api, folder: folder.url)
    let messages = try [
        message(1, peer: "10086"), message(2, peer: "10086"),
        message(3, card: "second", peer: "10086"),
        message(4, peer: "10087", fields: ["read": true]),
        message(5, peer: "10000")
    ]
    var filter = MessageFilter()
    filter.search = "1008"
    let rows = conversations(messages, filter: filter)
    let skipped = try await library.markAllRead(rows.filter { $0.unread == 0 })
    #expect(skipped == 0)
    #expect(server.requests.isEmpty)

    server.reply()
    server.reply()
    server.reply(200, manifest([]))

    let failures = try await library.markAllRead(rows)
    #expect(failures == 0)
    let requests = server.requests
    #expect(requests.compactMap(\.httpMethod) == ["POST", "POST", "GET"])
    #expect(requests.compactMap { $0.url?.path } == ["/api/conversations/read", "/api/conversations/read", syncPath])
    let bodies = try requests.prefix(2).map(body)
    #expect(bodies.contains(["deviceId": "first", "peer": "10086"]))
    #expect(bodies.contains(["deviceId": "second", "peer": "10086"]))
}

@MainActor @Test func markAllReadCountsFailuresAndSyncsSuccessfulThreads() async throws {
    let server = StubServer()
    let folder = try TestFolder()
    defer { server.close(); folder.remove() }
    let library = Library(api: server.api, folder: folder.url)
    let rows = conversations(try (1...5).map { try message($0, peer: String($0)) })
    let initial = (0..<4).map { _ in server.exchange() }
    server.reply()
    server.reply(200, manifest([(0, 1)]))
    let page = server.exchange()
    let work = Task { try await library.markAllRead(rows) }
    try await waitUntil { server.requests.count >= 4 }
    #expect(server.requests.count == 4)
    initial[0].yield(.failure(.notConnectedToInternet))
    initial[0].finish()
    initial[1].yield(.headers(503))
    initial[1].yield(.end)
    initial[1].finish()
    finishReply(initial[2], "{}")
    finishReply(initial[3], "{}")
    try await waitUntil { server.requests.count >= 7 }
    let requests = server.requests
    #expect(requests.compactMap(\.httpMethod) == Array(repeating: "POST", count: 5) + ["GET", "GET"])
    #expect(requests.suffix(2).compactMap { $0.url?.path } == [syncPath, syncPath + "/0"])
    // The first two requests failed, regardless of the order the tasks started.
    let failedPeers = try Set(requests.prefix(2).compactMap { try body($0)["peer"] })
    let items = (1...5).map { id in
        #"{"id":\#(id),"deviceId":"first","peer":"\#(id)","direction":"in","read":\#(!failedPeers.contains(String(id))),"sentAt":"2026-01-02T00:00:00Z"}"#
    }
    finishReply(page, #"{"items":[\#(items.joined(separator: ","))]}"#)
    let failures = try await work.value
    #expect(failures == 2)
    #expect(failedPeers.count == 2)
    #expect(library.messages.count == 5)
    #expect(Set(library.messages.filter { !$0.read }.map(\.peer)) == failedPeers)
}

@MainActor @Test func markAllReadDistinguishesSyncFailureFromReadFailures() async throws {
    let server = StubServer()
    let folder = try TestFolder()
    defer { server.close(); folder.remove() }
    let library = Library(api: server.api, folder: folder.url)
    let rows = conversations([try message(1)])
    server.reply()
    server.fail(.notConnectedToInternet)
    await #expect(throws: APIError.unreachable) { try await library.markAllRead(rows) }

    server.reply(503)
    server.fail(.notConnectedToInternet)
    let failures = try await library.markAllRead(rows)
    #expect(failures == 1)
    #expect(server.requests.compactMap(\.httpMethod) == ["POST", "GET", "POST", "GET"])
}

@MainActor @Test func certificateStopsSend() async throws {
    try await withComposer { server, composer in
        server.fail(.serverCertificateUntrusted)
        composer.text = "你好"
        await composer.send(to: "10086", cardID: "first")
        #expect(composer.state == .failed("家里的证书过期或不受信任，没发出去"))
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
    let text = "👍看 https://example.com/a 再看 https://example.com/a 和 a@example.com"
    #expect(webLinks(in: text).map { String(text[$0.range]) } == ["https://example.com/a", "https://example.com/a"])
    let plain = try message(1, fields: ["body": "正文"])
    #expect(plain.displayBody == "正文" && plain.hasOwnText)
    let binary = try message(2, fields: ["binary": true])
    #expect(binary.displayBody == "这条内容显示不了" && !binary.hasOwnText)
    let legacy = try message(3, fields: ["kind": "mms"])
    #expect(legacy.mmsState == nil && legacy.mmsParts.isEmpty)
    #expect(legacy.mmsError == nil && legacy.mmsSize == nil && legacy.mmsExpiry == nil && legacy.mmsClass == nil)
    #expect(legacy.displayBody == "彩信" && legacy.canDownloadMMS && !legacy.hasOwnText)
    #expect(try message(4, fields: ["kind": "mms", "mmsState": "downloading"]).displayBody == "彩信")
    #expect(try message(5, fields: ["kind": "mms", "mmsState": "downloaded"]).displayBody == "彩信内容为空")
    let status: Status = try API.decode(Data(#"{"devices":[{"id":"a"},{"id":"b","name":"主号"}]}"#.utf8))
    #expect(status.devices.map(\.smsLabel) == ["SIM 卡", "主号"])
}

@Test func mmsNotification() throws {
    let expiry = try #require(Calendar(identifier: .gregorian).date(from: DateComponents(year: 2026, month: 12, day: 20)))
    let pending = try message(1, fields: [
        "kind": "mms", "mmsState": "pending", "body": "本周优惠", "mmsSize": 35 * 1024,
        "mmsExpiry": expiry.ISO8601Format(), "mmsClass": "advertisement", "category": "营销推广"
    ])
    let now = try #require(goTime("2026-12-12T02:00:00Z"))
    #expect(pending.canDownloadMMS && pending.displayBody == "彩信：本周优惠" && !pending.hasOwnText)
    #expect(pending.category == "营销推广")
    #expect(pending.mmsInfo(now: now) == "35 KB · 12月20日前可下载")
    #expect(pending.mmsExpiry == expiry)
    #expect(pending.mmsInfo(now: expiry).contains("已过期，可能下载不到"))
    let failed = try message(2, fields: ["kind": "mms", "mmsState": "failed", "mmsError": "彩信中心没有响应"])
    #expect(failed.canDownloadMMS && failed.displayBody == "彩信下载失败：彩信中心没有响应")
    #expect(failed.mmsInfo(now: now).isEmpty)
    // The bubble gives the reason then, so the subject goes below it.
    let titled = try message(3, fields: ["kind": "mms", "mmsState": "failed", "body": "本周优惠", "mmsSize": 35 * 1024])
    #expect(titled.displayBody == "彩信下载失败" && titled.mmsInfo(now: now) == "主题：本周优惠 · 35 KB")
}

@MainActor @Test func downloadMMS() async throws {
    let server = StubServer()
    let folder = try TestFolder()
    defer { server.close(); folder.remove() }
    func page(_ state: String) -> String {
        #"""
        {"items":[{"id":1,"deviceId":"first","peer":"13812345678","direction":"in",
        "sentAt":"2026-12-11T06:50:15Z","kind":"mms","mmsState":"\#(state)"}]}
        """#
    }
    try FileManager.default.createDirectory(at: folder.url, withIntermediateDirectories: true)
    try Data(page("failed").utf8).write(to: folder.file("messages-0-0000000000000001.json"))
    let library = Library(api: server.api, folder: folder.url)
    for fields in [[:], ["kind": "mms", "direction": "out"], ["kind": "mms", "mmsState": "downloading"],
                   ["kind": "mms", "mmsState": "downloaded"]] {
        let row = try message(1, fields: fields)
        #expect(!row.canDownloadMMS)
        try await library.downloadMMS(row)
    }
    try await library.downloadMMS(message(1, card: "second", fields: ["kind": "mms"]))
    try await library.downloadMMS(message(2, fields: ["kind": "mms"]))
    #expect(server.requests.isEmpty)

    let failed = try #require(library.messages.first)
    server.reply(503, #"{"error":"正在通话，挂断后再下载彩信"}"#)
    await #expect(throws: APIError.rejected("正在通话，挂断后再下载彩信")) {
        try await library.downloadMMS(failed)
    }
    #expect(library.downloadingMMS.isEmpty)
    let pending = server.exchange()
    server.reply(200, manifest([(0, 2)]))
    server.reply(200, page("downloading"))
    let request = Task { try await library.downloadMMS(failed) }
    try await waitUntil { server.requests.count == 2 }
    #expect(library.downloadingMMS == [1])
    try await library.downloadMMS(failed)
    finishReply(pending, #"{"mmsState":"downloading"}"#)
    try await request.value
    #expect(library.downloadingMMS.isEmpty && library.messages.first?.mmsState == "downloading")
    try await library.downloadMMS(failed) // Stale alert after the status changed.
    let path = "/api/messages/1/mms/download"
    #expect(server.requests.compactMap(\.httpMethod) == ["POST", "POST", "GET", "GET"])
    #expect(server.requests.compactMap { $0.url?.path } == [path, path, syncPath, syncPath + "/0"])
    #expect(server.requests.first?.value(forHTTPHeaderField: "Authorization") == "Bearer " + server.pairing.token)
}

@Test func downloadedMMS() throws {
    func part(_ id: Int, _ type: String, text: String? = nil) -> [String: Any] {
        var row: [String: Any] = ["id": id, "contentType": type, "size": 42, "url": "/api/messages/1/mms/\(id)"]
        row["text"] = text
        return row
    }
    func downloaded(_ parts: [[String: Any]]) throws -> Message {
        try message(1, fields: ["kind": "mms", "binary": true, "mmsState": "downloaded", "mmsParts": parts])
    }
    let smil = part(1, "application/smil", text: "<smil/>")
    var image = part(2, "image/jpeg")
    image["name"] = "photo.jpg"
    let mixed = try downloaded([smil, part(3, "text/plain; charset=utf-8", text: "快递到了"), image,
                                part(4, "text/plain", text: ""), part(5, "text/html", text: "https://example.com/a")])
    #expect(mixed.mmsAttachments.map(\.id) == [2])
    #expect(mixed.displayBody == "快递到了\nhttps://example.com/a")
    #expect(links(in: mixed.displayBody).map(\.absoluteString) == ["https://example.com/a"])
    var filter = MessageFilter()
    filter.search = "快递"
    #expect(filter.apply([mixed], name: { _ in "" }) == [mixed])

    let photo = try downloaded([image])
    let attachment = try #require(photo.mmsParts.first)
    #expect(attachment.id == 2 && attachment.name == "photo.jpg" && attachment.size == 42)
    #expect(attachment.url == "/api/messages/1/mms/2" && attachment.text == nil)
    #expect(photo.displayBody == "[图片]")
    #expect(try downloaded([smil, image, part(3, "audio/amr")]).displayBody == "[图片] [附件]")
    #expect(try downloaded([smil]).displayBody == "彩信内容为空")
}

@MainActor @Test func mmsImageCache() async throws {
    let server = StubServer()
    let folder = try TestFolder()
    defer { server.close(); folder.remove() }
    let library = Library(api: server.api, folder: folder.url)
    let png = try #require(Data(base64Encoded:
        "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNk+A8AAQUBAScY42YAAAAASUVORK5CYII="))
    let path = "/api/messages/1/mms/2"
    let photo = try message(1, fields: ["kind": "mms", "mmsState": "downloaded", "mmsParts": [
        ["id": 2, "contentType": "image/png", "size": png.count, "url": path]
    ]])
    let part = try #require(photo.mmsParts.first)
    server.fail(.notConnectedToInternet)
    #expect(await library.mmsImage(part, in: photo) == nil)
    server.reply(200, "broken image")
    #expect(await library.mmsImage(part, in: photo) == nil)
    #expect(!folder.exists)

    let reply = server.exchange()
    reply.yield(.headers(200))
    reply.yield(.bytes(png))
    reply.yield(.end)
    reply.finish()
    #expect(await library.mmsImage(part, in: photo)?.width == 1)
    let request = try #require(server.requests.last)
    #expect(request.httpMethod == "GET" && request.url?.path == path)
    #expect(request.value(forHTTPHeaderField: "Authorization") == "Bearer " + server.pairing.token)

    #expect(try folder.names() == ["MMS"])
    let reopened = Library(api: server.api, folder: folder.url)
    #expect(await reopened.mmsImage(part, in: photo)?.width == 1)
    #expect(server.requests.count == 3)
    reopened.erase()
    #expect(!folder.exists)
}

@MainActor @Test func mmsFiles() async throws {
    let server = StubServer()
    let folder = try TestFolder()
    defer { server.close(); folder.remove() }
    let library = Library(api: server.api, folder: folder.url)
    let mms = try message(1, fields: ["kind": "mms", "mmsState": "downloaded", "mmsParts": [
        ["id": 2, "contentType": "application/pdf", "size": 12 * 1024, "url": "/api/messages/1/mms/2"],
        ["id": 3, "contentType": "image/png", "name": "../../半价.png", "size": 4096, "url": "/api/messages/1/mms/3"],
        ["id": 4, "contentType": "image/png", "name": " 半价 ", "size": 0, "url": "/api/messages/1/mms/4"],
        ["id": 5, "contentType": "image/png", "size": 4096, "url": "https://example.com/5"]
    ]])
    let parts = mms.mmsParts
    #expect(parts.map(\.label) == ["附件 · 12 KB", "../../半价.png · 4 KB", "半价", "附件 · 4 KB"])
    server.fail(.notConnectedToInternet)
    #expect(await library.mmsFile(parts[0], in: mms) == nil)

    server.reply(200, "文件")
    let first = try #require(await library.mmsFile(parts[0], in: mms))
    #expect(first.lastPathComponent == "附件.pdf")
    #expect(try Data(contentsOf: first) == Data("文件".utf8))
    server.reply(200, "图片")
    let second = try #require(await library.mmsFile(parts[1], in: mms))
    #expect(second.lastPathComponent == "半价.png")
    #expect(second.deletingLastPathComponent() == first.deletingLastPathComponent())
    server.reply(200, "图片")
    #expect(await library.mmsFile(parts[2], in: mms)?.lastPathComponent == "半价.png")
    #expect(await library.mmsFile(parts[3], in: mms) == nil)
    #expect(server.requests.count == 4)

    library.removeMMSFiles()
    #expect(!FileManager.default.fileExists(atPath: first.path))
    // What was downloaded once comes from the cache.
    let again = try #require(await library.mmsFile(parts[0], in: mms))
    #expect(server.requests.count == 4)
    _ = Library(api: server.api, folder: folder.url) // The app ended with the file open.
    #expect(!FileManager.default.fileExists(atPath: again.path))
    #expect(await library.mmsFile(parts[0], in: mms) != nil)
    library.erase()
    #expect(!folder.exists)
    #expect(await library.mmsFile(parts[0], in: mms) == nil)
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
    #expect(feedback == .toast(lost ? "家里没回应，不确定给 客服 的短信有没有发出去" : "给 客服 的短信没发出去"))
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

@MainActor @Test func pickedNameStaysWithItsNumber() throws {
    let server = StubServer()
    let folder = try TestFolder()
    defer { server.close(); folder.remove() }
    let drafts = MessageDrafts(Library(api: server.api, folder: folder.url))
    drafts.pick("138 1234 5678", name: "张师傅")
    #expect(drafts.recipient == "138 1234 5678" && drafts.pickedName == "张师傅")
    drafts.recipient += "9"
    #expect(drafts.pickedName == nil)
    drafts.recipient.removeLast()
    #expect(drafts.pickedName == "张师傅")
    drafts.clearSheet()
    drafts.recipient = "138 1234 5678"
    #expect(drafts.pickedName == nil)
    drafts.pick("10086", name: "")
    #expect(drafts.pickedName == nil)
}
