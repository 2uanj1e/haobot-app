import Foundation
import HandoffKit
import Testing

@MainActor
struct CardSettingsTests {
    let server = StubServer(loopback: true)
    let switchPath = "/api/devices/sim/assistant"
    let settingsPath = "/api/settings/assistant"
    let forwardPath = "/api/devices/sim/forwarding"
    let settings = #"{"enabled":true,"ringDelaySec":17,"ownerName":"主人"}"#

    private var store: CardStore { CardStore(api: server.api, cardID: "sim") }

    private func load(_ store: CardStore) async {
        for _ in 0..<2 { server.reply(200, settings) }
        await store.load()
    }

    private func finish(_ exchange: AsyncStream<StubServer.Step>.Continuation, _ status: Int, _ body: String) {
        exchange.yield(.headers(status))
        exchange.yield(.bytes(Data(body.utf8)))
        exchange.yield(.end)
        exchange.finish()
    }

    private func body(_ request: URLRequest) throws -> NSDictionary {
        if let data = request.httpBody {
            return try #require(JSONSerialization.jsonObject(with: data) as? NSDictionary)
        }
        let stream = try #require(request.httpBodyStream)
        stream.open()
        defer { stream.close() }
        return try #require(JSONSerialization.jsonObject(with: stream) as? NSDictionary)
    }

    @Test func openingDoesNotAskTheCarrier() async {
        defer { server.close() }
        let store = store
        await load(store)
        let paths = server.requests.compactMap { $0.url?.path }
        #expect(server.requests.compactMap(\.httpMethod) == ["GET", "GET"])
        #expect(paths.count == 2)
        #expect(Set(paths) == [switchPath, settingsPath])
        #expect(!paths.contains { $0.hasSuffix("/forwarding") })
        #expect(store.forward == .notAsked)
        #expect(store.assistantOn == true)
        #expect(store.assistant?.ringDelaySec == 17)
    }

    @Test(arguments: [true, false])
    func oneLoadCanFailIndependently(failSwitch: Bool) async throws {
        defer { server.close() }
        let store = store
        #expect(!store.hasLoaded)
        let replies = [server.exchange(), server.exchange()]
        let task = Task { await store.load() }
        try await waitUntil { server.requests.count == 2 }
        let failedPath = failSwitch ? switchPath : settingsPath
        for (reply, request) in zip(replies, server.requests) {
            if request.url?.path == failedPath {
                finish(reply, 422, #"{"error":"读取失败"}"#)
            } else {
                finish(reply, 200, settings)
            }
        }
        await task.value
        #expect(store.hasLoaded)
        #expect(store.assistantOn == (failSwitch ? nil : true))
        #expect(store.assistant?.ringDelaySec == (failSwitch ? 17 : nil))
        #expect(store.notice == "读取失败")
        store.clearNotice()
        #expect(store.notice == nil)
    }

    @Test func failedReloadKeepsLastValues() async throws {
        defer { server.close() }
        let store = store
        await load(store)
        let previousSettings = try #require(store.assistant)
        #expect(store.assistantOn == true)

        for _ in 0..<2 { server.reply(422, #"{"error":"读取失败"}"#) }
        await store.load()

        #expect(store.assistantOn == true)
        #expect(store.assistant == previousSettings)
        #expect(store.notice == "读取失败")
    }

    @Test func forwardingControlsAreLoopbackOnly() {
        defer { server.close() }
        for host in ["127.0.0.1", "localhost", "127.0.0.1.example.com", "home.example.com"] {
            let pairing = Pairing(server: URL(string: "https://\(host):9191")!, token: "test-only")
            let api = API(pairing, session: server.session, onUnpaired: {})
            let card = CardStore(api: api, cardID: "sim")
            #expect(card.canAskForwarding == (host == "127.0.0.1"))
        }
        #expect(server.requests.isEmpty)
    }

    @Test func untriedCarrierIsNeverContacted() async {
        let remote = StubServer()
        defer { server.close(); remote.close() }
        let card = CardStore(api: remote.api, cardID: "sim")
        remote.reply(200, #"{"items":[]}"#)
        remote.reply()
        remote.reply(200, #"{"items":[]}"#)
        await card.askForwarding()
        await card.setForwarding(2, on: false, number: "")
        #expect(remote.requests.isEmpty)
        #expect(card.forward == .notAsked)
    }

    @Test func forwardingFailure() async {
        defer { server.close() }
        let store = store
        server.reply(422, #"{"error":"运营商没有回应"}"#)
        await store.askForwarding()
        #expect(store.forward == .failed("运营商没有回应"))
        #expect(server.requests.compactMap { $0.url?.path } == [forwardPath])
        #expect(server.requests.first?.timeoutInterval == 125)
    }

    @Test func setForwardingReloads() async throws {
        defer { server.close() }
        let store = store
        let put = server.exchange()
        let task = Task { await store.setForwarding(2, on: true, number: "139 0000-0002") }
        try await waitUntil { server.requests.count == 1 }
        #expect(store.forward == .asking)
        await store.askForwarding()
        await store.setForwarding(2, on: true, number: "10086")
        #expect(server.requests.count == 1)
        let get = server.exchange()
        finish(put, 200, "{}")
        try await waitUntil { server.requests.count == 2 }
        #expect(store.forward == .asking)
        let answer = #"{"items":[{"reason":2,"enabled":true,"number":"10010"}]}"#
        finish(get, 200, answer)
        await task.value
        let requests = server.requests
        #expect(requests.compactMap(\.httpMethod) == ["PUT", "GET"])
        #expect(requests.compactMap { $0.url?.path } == [forwardPath, forwardPath])
        #expect(requests.map(\.timeoutInterval) == [125, 125])
        #expect(try body(#require(requests.first)) == ["reason": 2, "enabled": true, "number": "13900000002"])
        let carrier: Items<Forwarding> = try API.decode(Data(answer.utf8))
        #expect(store.forward == .loaded(carrier.items))
        await load(store)
        #expect(store.forward == .loaded(carrier.items))
        #expect(server.requests.filter { $0.url?.path == forwardPath }.count == 2)
    }

    @Test func forwardingOffAndRejectedWrites() async throws {
        defer { server.close() }
        let store = store
        for (on, number) in [(true, "+86 (139) 0000-0002"), (false, "10010")] {
            server.reply(422, #"{"error":"运营商没有回应"}"#)
            await store.setForwarding(3, on: on, number: number)
            #expect(store.forward == .failed("运营商没有回应"))
            #expect(try body(#require(server.requests.last)) ==
                    ["reason": 3, "enabled": on, "number": on ? "+8613900000002" : ""])
        }
        #expect(server.requests.compactMap(\.httpMethod) == ["PUT", "PUT"])
    }

    @Test func switchesTheLine() async throws {
        defer { server.close() }
        let store = store
        let put = server.exchange()
        let task = Task { await store.setLine(.module) }
        try await waitUntil { server.requests.count == 1 }
        #expect(store.switchingLine)
        #expect(await store.setLine(.host) == false) // one at a time
        finish(put, 200, "{}")
        #expect(await task.value)
        #expect(!store.switchingLine && store.notice == nil)
        let request = try #require(server.requests.first)
        #expect(server.requests.count == 1 && request.httpMethod == "PUT" && request.url?.path == "/api/devices/sim/voice-line")
        #expect(try body(request) == ["line": "module"])

        server.reply(422, #"{"error":"正在通话，挂断后才能切换"}"#)
        #expect(await store.setLine(.host) == false)
        #expect(store.notice == "正在通话，挂断后才能切换" && !store.switchingLine)
    }

    @Test func switchGoesBackOnFailure() async throws {
        defer { server.close() }
        let store = store
        await load(store)
        let put = server.exchange()
        let task = Task { await store.setAssistant(on: false) }
        try await waitUntil { server.requests.count == 3 }
        #expect(store.assistantOn == false)
        await store.setAssistant(on: true)
        #expect(store.assistantOn == false)
        finish(put, 422, #"{"error":"没能保存"}"#)
        await task.value
        #expect(store.assistantOn == true)
        #expect(store.notice == "没能保存")
        #expect(server.requests.count == 3)
        let request = try #require(server.requests.last)
        #expect(request.httpMethod == "PUT")
        #expect(request.url?.path == switchPath)
        #expect(try body(request) == ["enabled": false])
    }

    @Test func ringDelayRollsBack() async throws {
        defer { server.close() }
        let store = store
        await load(store)
        let patch = server.exchange()
        let task = Task { await store.setRingDelay(30) }
        try await waitUntil { server.requests.count == 3 }
        #expect(store.assistant?.ringDelaySec == 30)
        #expect(store.assistant?.ownerName == "主人")
        await store.setRingDelay(5)
        patch.yield(.failure(.timedOut))
        patch.finish()
        await task.value
        #expect(store.assistant?.ringDelaySec == 17)
        #expect(store.notice == "网断了，不知道有没有成功")
        #expect(server.requests.count == 3)
        let request = try #require(server.requests.last)
        #expect(request.httpMethod == "PATCH")
        #expect(request.url?.path == settingsPath)
        #expect(try body(request) == ["ringDelaySec": 30])
    }

    @Test func staleLoadDoesNotUndoAnEdit() async throws {
        defer { server.close() }
        let store = store
        await load(store)
        let reads = [server.exchange(), server.exchange()]
        let reload = Task { await store.load() }
        try await waitUntil { server.requests.count == 4 }
        server.reply()
        await store.setAssistant(on: false)
        server.reply(200, #"{"enabled":true,"ringDelaySec":45}"#)
        await store.setRingDelay(45)
        for read in reads { finish(read, 200, settings) }
        await reload.value
        #expect(store.assistantOn == false)
        #expect(store.assistant?.ringDelaySec == 45)
    }

    @Test func renameTrimsAndRollsBack() async throws {
        defer { server.close() }
        let store = store
        let patch = server.exchange()
        let task = Task { await store.rename(" 主号\n") }
        try await waitUntil { server.requests.count == 1 }
        #expect(store.pendingName == "主号")
        await store.rename("副号")
        finish(patch, 422, #"{"error":"没能保存"}"#)
        await task.value
        #expect(store.pendingName == nil)
        #expect(store.notice == "没能保存")
        let request = try #require(server.requests.first)
        #expect(request.httpMethod == "PATCH")
        #expect(request.url?.path == "/api/devices/sim")
        #expect(try body(request) == ["name": "主号"])
        for invalid in ["   ", String(repeating: "🌦️", count: 13)] { await store.rename(invalid) }
        #expect(server.requests.count == 1)
    }
}
