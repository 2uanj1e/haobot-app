import Foundation
import Synchronization
import Testing
@testable import HandoffKit

@MainActor
struct AppSettingsTests {
    private let server = StubServer()
    private let assistantPath = "/api/settings/assistant"
    private let notifyPath = "/api/settings/notify"
    private let eventsPath = "/api/events?limit=50"
    private let original = #"{"greeting":"原来的话","ownerName":"张先生","discloseAI":false}"#
    private let notification = #"""
        {
          "bark": {"hasKey":true,"enabled":true,"server":"https://example.com",
                   "callSound":"alarm","smsSound":"bell","sounds":["alarm","bell","chime"]},
          "rules": {
            "sms": true, "skipCategories": ["广告"], "zero": 0, "maskCodes": true,
            "future": {"n": 9007199254740993, "values": [null, false, "007", 1e250]},
            "extra\u004bey": "comma, brace}, colon: and escaped quote \""
          }
        }
        """#
    private let eventList = #"[{"id":7,"at":"2026-12-11T12:00:00Z","level":"warn","text":"记录"}]"#

    @Test func tellsWhetherSMSGetAKind() async {
        let store = SettingsStore(api: server.api)
        server.reply(403, #"{"error":"手机 App 不能做这个操作"}"#)
        await store.loadClassifier()
        #expect(store.classifiesSMS == nil && store.notice == nil)
        server.reply(200, #"{"devices":[],"classifier":{"enabled":false,"ready":false,"lastError":""}}"#)
        await store.loadClassifier()
        #expect(store.classifiesSMS == false)
        #expect(server.requests.allSatisfy { $0.url?.path == "/api/status" })
    }

    private func load(_ store: SettingsStore, failures: [String: String] = [:],
                      whilePending: () async throws -> Void = {}) async throws {
        let start = server.requests.count
        let replies = (0..<3).map { _ in server.exchange() }
        let load = Task { await store.load() }
        defer { for reply in replies { reply.finish() } }
        try await waitUntil { server.requests.count == start + 3 }
        let requests = server.requests.dropFirst(start)
        let paths = requests.compactMap { $0.url?.absoluteString.dropFirst(server.url.absoluteString.count) }.map(String.init)
        #expect(Set(paths) == [assistantPath, notifyPath, eventsPath])
        #expect(requests.allSatisfy { $0.httpMethod == "GET" })
        try await whilePending()
        for (path, reply) in zip(paths, replies) {
            if let reason = failures[path] {
                reply.yield(.headers(422))
                reply.yield(.bytes(Data(#"{"error":"\#(reason)"}"#.utf8)))
                reply.yield(.end)
                reply.finish()
            } else {
                finishReply(reply, [assistantPath: original, notifyPath: notification, eventsPath: eventList][path] ?? "{}")
            }
        }
        await load.value
    }

    private func body(of request: URLRequest) throws -> NSDictionary {
        if let data = request.httpBody {
            return try #require(JSONSerialization.jsonObject(with: data) as? NSDictionary)
        }
        let stream = try #require(request.httpBodyStream)
        stream.open()
        defer { stream.close() }
        return try #require(JSONSerialization.jsonObject(with: stream) as? NSDictionary)
    }

    @Test func onlyWhatChanged() async throws {
        defer { server.close() }
        let store = SettingsStore(api: server.api)
        try await load(store)
        let patch = server.exchange()
        let save = Task { await store.save(["greeting": "你好"]) }
        try await waitUntil { server.requests.count == 4 }
        #expect(store.assistant?.greeting == "你好")
        #expect(store.assistant?.ownerName == "张先生")
        let request = try #require(server.requests.last)
        #expect(request.httpMethod == "PATCH")
        #expect(request.value(forHTTPHeaderField: "Content-Type") == "application/json")
        #expect(request.url?.path == assistantPath)
        #expect(try body(of: request) == ["greeting": "你好"])
        finishReply(patch, #"{"greeting":"你好","ownerName":"新的称呼"}"#)
        #expect(await save.value)
        #expect(store.assistant?.ownerName == "新的称呼")
        server.reply(200, #"{"greeting":"默认开场白"}"#)
        #expect(await store.save(["greeting": ""]))
        #expect(store.assistant?.greeting == "默认开场白")
    }

    @Test func rulesKeepTheRest() async throws {
        defer { server.close() }
        let store = SettingsStore(api: server.api)
        try await load(store)
        #expect(store.rules == ["sms": true, "maskCodes": true])
        #expect(store.skippedCategories == ["广告"] && store.skippedCallCategories.isEmpty)
        let put = server.exchange()
        let first = Task { await store.setRule("sms", false) }
        try await waitUntil { server.requests.count == 4 }
        #expect(store.rules?["sms"] == false)
        let request = try #require(server.requests.last)
        #expect(request.httpMethod == "PUT")
        #expect(request.url?.path == notifyPath + "/rules")
        let original = try #require(JSONSerialization.jsonObject(with: Data(notification.utf8)) as? NSDictionary)
        let expected = try #require((original["rules"] as? NSDictionary)?.mutableCopy() as? NSMutableDictionary)
        expected["sms"] = false
        #expect(try body(of: request) == expected)

        var secondStarted = false
        let second = Task {
            secondStarted = true
            await store.setRule("ringing", true)
        }
        try await waitUntil { secondStarted }
        #expect(server.requests.count == 4)
        #expect(store.rules?["ringing"] == nil)
        let reply = #"{"rules":{"sms":false,"addedByServer":"保留","ringing":false}}"#
        server.reply(200, #"{"rules":{"sms":false,"addedByServer":"保留","ringing":true}}"#)
        finishReply(put, reply)
        await first.value
        await second.value
        let last = try #require(server.requests.last)
        #expect(try body(of: last) == ["sms": false, "addedByServer": "保留", "ringing": true])
        #expect(store.rules == ["sms": false, "ringing": true])
        server.reply(422, #"{"error":"保存失败"}"#)
        await store.setRule("sms", true)
        #expect(store.rules == ["sms": false, "ringing": true])
        #expect(store.notice == "保存失败")
    }

    @Test func barkWritesOnlySoundsAndKeepsTheOtherSelection() async throws {
        defer { server.close() }
        let store = SettingsStore(api: server.api)
        try await load(store)
        #expect(store.bark?.sounds == ["alarm", "bell", "chime"])
        #expect(store.bark?.hasKey == true)
        #expect(store.bark?.stillPushes == true)

        server.reply(200, #"{"ok":true}"#)
        await store.setBarkSound("chime", call: true)
        let request = try #require(server.requests.last)
        #expect(request.httpMethod == "PUT")
        #expect(request.url?.path == notifyPath + "/bark")
        #expect(try body(of: request) == ["callSound": "chime", "smsSound": "bell"])
        #expect(store.bark?.callSound == "chime")

        server.reply(200, #"{"ok":true}"#)
        await store.setBarkSound("", call: false)
        let reset = try #require(server.requests.last)
        #expect(try body(of: reset) == ["callSound": "chime", "smsSound": ""])
        #expect(store.bark?.smsSound == "")

        server.reply(400, #"{"error":"保存失败"}"#)
        await store.setBarkSound("alarm", call: true)
        #expect(store.notice == "保存失败")
        #expect(store.bark?.callSound == "chime")
        #expect(store.rules?["sms"] == true)
    }

    @Test func rejectedSaveGoesBack() async throws {
        defer { server.close() }
        let store = SettingsStore(api: server.api)
        try await load(store)
        let first = server.exchange()
        let change = Task { await store.save(["greeting": "新开场白"]) }
        try await waitUntil { server.requests.count == 4 }
        #expect(store.assistant?.greeting == "新开场白")
        let second = server.exchange()
        var secondStarted = false
        let next = Task {
            secondStarted = true
            return await store.save(["ownerName": "李先生"])
        }
        try await waitUntil { secondStarted }
        #expect(server.requests.count == 4)
        #expect(store.assistant?.ownerName == "张先生")
        first.yield(.headers(422))
        first.yield(.bytes(Data(#"{"error":"开场白不能超过 200 字"}"#.utf8)))
        first.yield(.end)
        first.finish()
        #expect(await !change.value)
        try await waitUntil { server.requests.count == 5 }
        #expect(store.assistant?.greeting == "原来的话")
        #expect(store.assistant?.ownerName == "李先生")
        #expect(store.notice == "开场白不能超过 200 字")
        finishReply(second, #"{"greeting":"原来的话","ownerName":"李先生"}"#)
        #expect(await next.value)
    }

    @Test func partialLoadsKeepLastValues() async throws {
        defer { server.close() }
        let store = SettingsStore(api: server.api)
        #expect(!store.hasLoadedEvents)
        try await load(store, failures: [eventsPath: "记录没读到"])
        #expect(store.notice == "记录没读到")
        #expect(!store.hasLoadedEvents)
        #expect(store.rules?["sms"] == true)
        #expect(store.assistant?.greeting == "原来的话")
        try await load(store, failures: [assistantPath: "代接没读到", notifyPath: "通知没读到"])
        #expect(store.notice == "代接没读到")
        #expect(store.rules?["sms"] == true)
        #expect(store.assistant?.greeting == "原来的话")
        #expect(store.hasLoadedEvents)
        #expect(store.events.map(\.id) == [7])
        try await load(store, failures: [eventsPath: "记录没读到"])
        #expect(store.events.map(\.id) == [7])

        try await load(store) {
            server.reply(200, #"{"greeting":"保存后的话"}"#)
            #expect(await store.save(["greeting": "保存后的话"]))
            server.reply(200, #"{"rules":{"sms":false}}"#)
            await store.setRule("sms", false)
        }
        #expect(store.assistant?.greeting == "保存后的话")
        #expect(store.rules?["sms"] == false)
    }

    @Test func eventsAloneLeaveAFullLoadRunning() async throws {
        defer { server.close() }
        let store = SettingsStore(api: server.api)
        try await load(store) {
            server.reply(200, #"[{"id":8,"at":"2026-12-11T12:01:00Z","level":"","text":"新的"}]"#)
            await store.loadEvents()
            #expect(store.events.map(\.id) == [8])
        }
        #expect(store.hasLoaded)
        #expect(store.assistant?.greeting == "原来的话")
        #expect(store.events.map(\.id) == [7])
        server.fail(.cannotConnectToHost)
        await store.loadEvents()
        #expect(store.events.map(\.id) == [7])
        #expect(store.notice == "连不上家里")
    }
}
