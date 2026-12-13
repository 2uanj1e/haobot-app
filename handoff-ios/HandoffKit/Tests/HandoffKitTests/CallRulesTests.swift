import Foundation
import HandoffKit
import Testing

@Test func ruleLine() throws {
    let json = #"{"id":1,"deviceId":"sim","number":"","direction":"in","startedAt":"2026-12-13T00:00:00Z","status":"rejected","handledBy":"rule"}"#
    let record: CallRecord = try API.decode(Data(json.utf8))
    #expect(record.line == "按你的规则挂断了")
}

let overnightRules = CallRules(rules: [], quiet: .init(enabled: true, from: "23:00", to: "07:00"), decline: "assistant")

@Test func quietHours() throws {
    // Same instants as TestQuietHours in rules_test.go. 19:00 UTC is 03:00 in Beijing.
    for (time, expected) in [("2026-12-13T22:59:00+08:00", false), ("2026-12-13T23:00:00+08:00", true),
                             ("2026-12-13T19:00:00Z", true), ("2026-12-14T06:59:00+08:00", true),
                             ("2026-12-14T07:00:00+08:00", false), ("2026-12-14T12:00:00+08:00", false)] {
        let date = try #require(goTime(time))
        #expect(overnightRules.isQuiet(date) == expected)
    }
}

func callRequestBody(_ request: URLRequest) throws -> NSDictionary {
    if let data = request.httpBody { return try #require(JSONSerialization.jsonObject(with: data) as? NSDictionary) }
    let stream = try #require(request.httpBodyStream)
    stream.open()
    defer { stream.close() }
    return try #require(JSONSerialization.jsonObject(with: stream) as? NSDictionary)
}

@MainActor @Test func rulesStore() async throws {
    let server = StubServer()
    defer { server.close() }
    let store = CallRulesStore(api: server.api)
    let original = #"{"rules":[],"quiet":{"enabled":true,"from":"23:00","to":"07:00"},"decline":"assistant"}"#
    let replacement = #"{"rules":[{"number":"","action":"hangup","note":"隐藏号码"}],"quiet":{"enabled":false,"from":"12:00","to":"13:30"},"decline":"hangup"}"#
    server.reply(200, original)
    await store.load()
    #expect(store.rules == overnightRules)
    let new: CallRules = try API.decode(Data(replacement.utf8))
    server.reply(200, replacement)
    await store.save(new)
    #expect(store.rules == new)
    server.reply(422, #"{"error":"免打扰的开始和结束不能一样"}"#)
    var invalid = new
    invalid.quiet.to = invalid.quiet.from
    await store.save(invalid)
    #expect(store.rules == new)
    #expect(store.notice == "免打扰的开始和结束不能一样")
    #expect(server.requests.compactMap(\.httpMethod) == ["GET", "PUT", "PUT"])
    #expect(server.requests.allSatisfy { $0.url?.path == "/api/settings/calls" })
    #expect(try callRequestBody(server.requests[1]) == JSONSerialization.jsonObject(with: Data(replacement.utf8)) as? NSDictionary)
}

@MainActor @Test func rulesStoreOrdersConcurrentSaves() async throws {
    let server = StubServer()
    defer { server.close() }
    let store = CallRulesStore(api: server.api)
    let firstReply = server.exchange()
    server.reply(422, #"{"error":"免打扰的开始和结束不能一样"}"#)
    let first = Task { await store.save(overnightRules) }
    try await waitUntil { server.requests.count == 1 }
    var invalid = overnightRules
    invalid.quiet.to = invalid.quiet.from
    var secondStarted = false
    let second = Task {
        secondStarted = true
        await store.save(invalid)
    }
    try await waitUntil { secondStarted }
    finishReply(firstReply, String(decoding: try JSONEncoder().encode(overnightRules), as: UTF8.self))
    await first.value
    await second.value
    #expect(server.requests.compactMap(\.httpMethod) == ["PUT", "PUT"])
    #expect(store.rules == overnightRules)
    #expect(store.notice == "免打扰的开始和结束不能一样")
}
