import Foundation
import HandoffKit
import Testing

@Test func recentIsOneDay() throws {
    let now = try #require(goTime("2026-04-03T11:00:00Z"))
    func entry<T: Decodable>(_ id: Int, _ age: Int, _ fields: [String: Any]) throws -> T {
        let timestamp = now.addingTimeInterval(-Double(age)).ISO8601Format()
        let row: [String: Any] = ["id": id, "deviceId": "sim", "peer": "10086", "number": "10086",
                                  "direction": "in", "sentAt": timestamp, "startedAt": timestamp]
        return try API.decode(JSONSerialization.data(withJSONObject: row.merging(fields) { _, new in new }))
    }
    let messages: [Message] = try [entry(1, 1, ["code": "1234"]), entry(2, 86_401, ["code": "1234"]),
                                   entry(3, 2, [:]), entry(4, 86_400, ["code": "5678"])]
    let calls: [CallRecord] = try [entry(1, 3, ["handledBy": "assistant"]), entry(2, 4, [:]),
                                   entry(3, 86_401, ["handledBy": "assistant"])]
    func keys(_ items: [RecentItem]) -> [String] {
        items.map {
            switch $0 {
            case .code(let m): "m\(m.id)"
            case .assistant(let c): "c\(c.id)"
            }
        }
    }
    let ahead: [Message] = try [entry(5, -3600, ["code": "1234"]), entry(6, -3601, ["code": "1234"])]
    #expect(keys(recent(ahead, [], now: now)) == ["m5"])
    let withinDay = recent(messages, calls, now: now)
    #expect(keys(withinDay) == ["m1", "c1", "m4"])
    #expect(Set(withinDay.map(\.id)).count == withinDay.count)
    let more: [CallRecord] = try (4...8).map { try entry($0, $0 * 10, ["handledBy": "assistant"]) }
    #expect(keys(recent(messages, calls + more, now: now)) == ["m1", "c1", "c4", "c5", "c6"])
}

@MainActor @Test func markReadThenSync() async throws {
    let folder = try TestFolder()
    let server = StubServer()
    defer { server.close(); folder.remove() }
    let library = Library(api: server.api, folder: folder.url)
    server.reply(200, manifest([(0, 1)]))
    server.reply(200, messagePage([1]))
    try await library.sync(.messages)
    let before = library.messages
    #expect(before.count == 1 && before.first?.read == false)
    server.fail(.notConnectedToInternet)
    await #expect(throws: APIError.unreachable) { try await library.markRead(cardID: "sim", peer: "p") }
    #expect(library.messages == before)
    #expect(server.requests.count == 3)

    server.reply()
    server.reply(200, manifest([(0, 2)]))
    server.reply(200, #"{"items":[{"id":1,"deviceId":"sim","peer":"p","direction":"in","sentAt":"2026-01-02T00:00:00Z","read":true}]}"#)
    try await library.markRead(cardID: "sim", peer: "p")
    let requests = server.requests.dropFirst(3)
    #expect(requests.compactMap { $0.url?.path } == ["/api/conversations/read", "/api/app/messages", "/api/app/messages/0"])
    #expect(requests.compactMap(\.httpMethod) == ["POST", "GET", "GET"])
    let request = try #require(requests.first)
    let body: Any
    if let data = request.httpBody {
        body = try JSONSerialization.jsonObject(with: data)
    } else {
        let stream = try #require(request.httpBodyStream)
        stream.open()
        defer { stream.close() }
        body = try JSONSerialization.jsonObject(with: stream)
    }
    #expect(body as? [String: String] == ["deviceId": "sim", "peer": "p"])
    #expect(library.messages.map(\.read) == [true])
}

@MainActor @Test func callbackDoneThenSync() async throws {
    let folder = try TestFolder()
    let server = StubServer()
    defer { server.close(); folder.remove() }
    let library = Library(api: server.api, folder: folder.url)
    server.reply()
    // Either GET can arrive first.
    for _ in 0..<2 { server.reply(200, #"{"blocks":[],"items":[]}"#) }
    try await library.callbackDone(17)
    #expect(server.requests.first?.url?.path == "/api/calls/17/callback-done")
    #expect(server.requests.first?.httpMethod == "POST")
    #expect(Set(server.requests.dropFirst().compactMap { $0.url?.path }) == ["/api/app/calls", "/api/calls/callbacks"])
}

@MainActor @Test func expiredPairingResponse() async throws {
    struct EmptyStore: PairingStore {
        func load() -> Pairing? { nil }
        func save(_ p: Pairing) throws { Issue.record("Unexpected pairing") }
        func clear() {}
    }
    let server = StubServer()
    let folder = try TestFolder()
    defer { server.close(); folder.remove() }
    let session = Session(store: EmptyStore(), urlSession: server.session, folder: folder.url)
    let url = pairingURL(server.url.absoluteString)
    let link = try PairingLink(url, allowLocalHTTP: false)
    for body in ["", #"{"error":"拒绝配对"}"#] {
        server.reply(403, body)
        await #expect(throws: ExpiredPairingCode.self) { try await session.pair(link, name: "Phone") }
    }
    server.reply(503, #"{"error":"服务暂时不可用"}"#)
    await #expect(throws: APIError.rejected("服务暂时不可用")) { try await session.pair(link, name: "Phone") }
    server.reply(403, #"{"error":"拒绝配对"}"#)
    await #expect(throws: APIError.rejected("拒绝配对")) { try await session.pair(url, name: "Phone", allowLocalHTTP: false) }
    #expect(session.api == nil)
}
