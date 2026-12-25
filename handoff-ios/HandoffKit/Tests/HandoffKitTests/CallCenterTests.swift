import Foundation
@testable import HandoffKit
import Testing

@MainActor private final class RecordingAudio: CallAudio {
    enum Event: Equatable { case start(String, mic: Bool), mic(Bool), stop }
    var events: [Event] = []
    var appSessions = 0
    var refuseAppAudio = false
    func prepareAppCall() throws {
        if refuseAppAudio { throw APIError.rejected("声音没能打开") }
        appSessions += 1
    }
    var beforeStart: (@MainActor () async -> Void)?
    func start(cardID: String, mic: Bool) async throws {
        await beforeStart?()
        events.append(.start(cardID, mic: mic))
    }
    func setMic(_ on: Bool) { events.append(.mic(on)) }
    func stop() { events.append(.stop) }
}

private func card(_ state: String, id: String = "sim", record: Int = 31, incoming: Bool = true,
                  ai: Bool = false, delay: Int? = nil, operation: String? = nil, silent: Bool? = nil,
                  attempt: Int? = nil, retrying: Bool = false, queue: String? = nil, features: Bool = false) throws -> Card {
    let start = "2026-12-13T12:00:00Z"
    var call: [String: Any] = ["id": 1, "state": state, "recordId": record, "startedAt": start,
                               "incoming": incoming, "name": "张师傅", "number": "13900000002"]
    call["generation"] = "call-\(record)"
    if let attempt {
        call["generation"] = "redial"
        var progress: [String: Any] = ["attempt": attempt]
        if retrying { progress["nextAt"] = "2026-12-13T12:00:05.500Z" }
        call["redial"] = progress
    }
    if let queue { call["queue"] = ["state": queue, "presses": 2, "lastKey": "#"] }
    if features {
        call["queueFeatures"] = true
        call["queueRevision"] = 4
        if let queue { call["queue"] = ["state": queue, "presses": 1, "lastKey": "7", "canReplay":true, "greeting":"playing"] }
    }
    call["operation"] = operation
    call["silent"] = silent
    if state == "active" { call["answeredAt"] = "2026-12-13T12:00:05Z" }
    var assistant: [String: Any] = ["active": ai, "recordId": ai ? record : 0,
                                    "phase": ai ? "talking" : "", "error": "", "lines": []]
    if ai { assistant["lines"] = [["role": "caller", "text": "你好", "at": start, "final": false]] }
    if let delay { assistant["answerAt"] = String(format: "2026-12-13T12:00:%02dZ", delay) }
    return try API.decode(JSONSerialization.data(withJSONObject: ["id": id, "calls": [call], "assistant": assistant]))
}

@MainActor struct CallCenterTests {
    private let audio = RecordingAudio()
    private let server = StubServer()
    private var center: CallCenter {
        CallCenter(api: server.api, audio: audio, rules: {
            CallRules(rules: [], quiet: .init(enabled: false, from: "23:00", to: "07:00"), decline: "assistant")
        })
    }

    private func expectPosts(_ actions: [String]) {
        #expect(server.requests.compactMap(\.httpMethod) == actions.map { _ in "POST" })
        #expect(server.requests.compactMap { $0.url?.path } == actions.map { "/api/devices/sim/call/" + $0 })
    }

    private func reject(_ reply: AsyncStream<StubServer.Step>.Continuation, _ message: String) {
        reply.yield(.headers(422))
        reply.yield(.bytes(Data(#"{"error":"\#(message)"}"#.utf8)))
        reply.yield(.end)
        reply.finish()
    }

    @Test(arguments: [true, false]) func ringingAndAnswer(success: Bool) async throws {
        defer { server.close() }
        let center = center
        let ringing = try card("incoming"), active = try card("active")
        center.update([ringing])
        #expect(center.phase == .ringing(cardID: "sim", call: ringing.calls[0], aiAt: nil, silent: false))
        let reply = server.exchange()
        let answer = try #require(center.beginAnswer())
        #expect(center.phase == .connecting(cardID: "sim", number: "13900000002"))
        #expect(server.requests.isEmpty)
        try await waitUntil { server.requests.count == 1 }
        center.update([ringing])
        #expect(center.phase == .connecting(cardID: "sim", number: "13900000002"))
        #expect(audio.events.isEmpty)
        if success { finishReply(reply, "{}") } else { reject(reply, "接听失败，请重试") }
        await answer.value
        expectPosts(["answer"])
        #expect(server.requests.first?.timeoutInterval == 30)
        if !success {
            #expect(center.phase == .ringing(cardID: "sim", call: ringing.calls[0], aiAt: nil, silent: false))
            #expect(center.notice == "接听失败，请重试")
            #expect(audio.events.isEmpty)
            return
        }
        #expect(audio.events == [.start("sim", mic: true)])
        center.update([active])
        #expect(center.phase == .active(cardID: "sim", call: active.calls[0]))
        center.update([])
        #expect(center.phase == .ended("通话结束"))
        #expect(audio.events == [.start("sim", mic: true), .stop])
        center.update([])
        #expect(center.phase == .ended("通话结束"))
        try await waitUntil { center.phase == .idle }
    }

    @Test func answerLosesToAI() async throws {
        defer { server.close() }
        let center = center
        center.update([try card("incoming")])
        server.reply(422, #"{"error":"没有正在响铃的来电"}"#)
        await center.answer()
        #expect(center.phase == .connecting(cardID: "sim", number: "13900000002"))
        let ai = try card("active", ai: true)
        center.update([ai])
        #expect(center.phase == .assistant(cardID: "sim", call: ai.calls[0], ai: ai.assistant))
        #expect(ai.assistant.lines.first?.text == "你好")
        #expect(ai.assistant.lines.first?.final == false)
        #expect(center.notice == nil)
        #expect(audio.events.isEmpty)
        expectPosts(["answer"])
    }

    @Test func notOursDoesNotAttach() throws {
        defer { server.close() }
        let center = center, web = try card("active")
        let cached: Card = try API.decode(Data(#"{"id":"sim"}"#.utf8))
        #expect(cached.calls.isEmpty)
        #expect(!cached.assistant.active)
        #expect(cached.assistant.answerAt == nil)
        #expect(cached.assistant.lines.isEmpty)
        center.update([cached])
        #expect(center.phase == .idle)
        center.update([web])
        #expect(center.phase == .elsewhere(cardID: "sim", call: web.calls[0]))
        #expect(audio.events.isEmpty)
        expectPosts([])
    }

    @Test func silentRinging() throws {
        defer { server.close() }
        let now = try #require(goTime("2026-12-13T19:00:00Z"))
        for (rules, delay, silent) in [(Optional(overnightRules), 20, true), (nil, 1, true), (nil, 20, false)] {
            let center = CallCenter(api: server.api, audio: audio, rules: { rules }, now: { now })
            let ring = try card("incoming", delay: delay, silent: rules == nil ? false : nil)
            center.update([ring])
            #expect(center.phase == .ringing(cardID: "sim", call: ring.calls[0], aiAt: ring.assistant.answerAt, silent: silent))
        }
    }

    @Test func silenceOnlyThisRinger() throws {
        defer { server.close() }
        let center = center
        let first = try card("incoming", delay: 20)
        center.update([first])
        center.toggleRinger()
        let refreshed = try card("incoming", delay: 15)
        center.update([refreshed])
        #expect(center.isRinging("sim", first.calls[0]))
        #expect(center.ringerSilenced)
        #expect(center.phase == .ringing(cardID: "sim", call: refreshed.calls[0],
                                         aiAt: refreshed.assistant.answerAt, silent: false))
        center.toggleRinger()
        #expect(!center.ringerSilenced)
        center.toggleRinger()
        let next = try card("incoming", record: 32)
        center.update([next])
        #expect(!center.ringerSilenced)
        #expect(!center.isRinging("sim", first.calls[0]))
        #expect(!center.isRinging("other", next.calls[0]))
        #expect(center.isRinging("sim", next.calls[0]))
        center.toggleRinger()
        let ai = try card("active", record: 32, ai: true)
        center.update([ai])
        #expect(!center.isRinging("sim", next.calls[0]))
        #expect(center.phase == .assistant(cardID: "sim", call: ai.calls[0], ai: ai.assistant))
        #expect(!center.muted)
        expectPosts([])
    }

    @Test func declineSendsDecline() async throws {
        defer { server.close() }
        let center = center
        center.update([try card("incoming")])
        server.reply(200, #"{"handledBy":"assistant"}"#)
        await center.decline()
        expectPosts(["decline"])
        center.update([])
        #expect(center.phase == .ended("对方挂断了"))
    }

    @Test(arguments: [true, false]) func listenThenTakeOver(success: Bool) async throws {
        defer { server.close() }
        let center = center
        center.update([try card("active", ai: true)])
        await center.listen(true)
        #expect(center.listening)
        #expect(audio.events == [.start("sim", mic: false)])
        if success { server.reply() } else { server.reply(422, #"{"error":"AI 助手没有在通话中"}"#) }
        await center.takeOver()
        expectPosts(["takeover"])
        if success {
            let active = try card("active")
            center.update([active])
            #expect(!center.listening)
            #expect(audio.events == [.start("sim", mic: false), .mic(true)])
            #expect(center.phase == .active(cardID: "sim", call: active.calls[0]))
        } else {
            #expect(center.notice == "AI 助手没有在通话中")
            #expect(center.listening)
            #expect(audio.events == [.start("sim", mic: false)])
        }
    }

    @Test(arguments: [true, false]) func systemMuteDuringListeningTakeover(muted: Bool) async throws {
        defer { server.close() }
        let center = center
        center.update([try card("active", ai: true)])
        await center.listen(true)
        let reply = server.exchange()
        let takeover = Task { await center.takeOver() }
        defer { takeover.cancel(); reply.finish() }
        try await waitUntil { server.requests.count == 1 }
        center.confirmSystemMute(true, external: true)
        if !muted { center.confirmSystemMute(false, external: true) }
        #expect(center.muted == muted)
        #expect(audio.events == [.start("sim", mic: false)])
        finishReply(reply, "{}")
        await takeover.value
        #expect(audio.events == [.start("sim", mic: false), .mic(!muted)])
    }

    @Test func secondCardRings() async throws {
        defer { server.close() }
        let center = center, active = try card("active")
        center.update([try card("incoming")])
        server.reply()
        await center.answer()
        center.update([active])
        let second = try card("incoming", id: "secondary", record: 32)
        center.update([second, active])
        #expect(center.phase == .active(cardID: "sim", call: active.calls[0]))
        #expect(center.otherRinging == second.calls[0])
        center.update([second])
        #expect(center.phase == .ringing(cardID: "secondary", call: second.calls[0], aiAt: nil, silent: false))
        #expect(audio.events.last == .stop)
    }

    @Test(arguments: [true, false]) func dialFlow(success: Bool) async throws {
        defer { server.close() }
        let center = center
        var confirmed: [String] = []
        center.onDialConfirmed = { confirmed.append($0) }
        let reply = server.exchange()
        let dial = try #require(center.beginDial("13900000002", cardID: "sim"))
        #expect(center.phase == .connecting(cardID: "sim", number: "13900000002"))
        #expect(server.requests.isEmpty)
        try await waitUntil { server.requests.count == 1 }
        center.update([])
        #expect(center.phase == .connecting(cardID: "sim", number: "13900000002"))
        #expect(audio.events.isEmpty)
        #expect(confirmed.isEmpty)
        if success { finishReply(reply, "{}") } else { reject(reply, "已经有一通电话在进行中") }
        await dial.value
        #expect(confirmed == (success ? ["13900000002"] : []))
        expectPosts(["dial"])
        #expect(server.requests.first?.timeoutInterval == 30)
        #expect(try callRequestBody(#require(server.requests.first)) == ["to": "13900000002"])
        if success {
            #expect(center.phase == .connecting(cardID: "sim", number: "13900000002"))
            #expect(audio.events == [.start("sim", mic: true)])
            let operation = try #require(server.requests.first?.value(forHTTPHeaderField: "X-Call-Operation"))
            let active = try card("active", incoming: false, operation: operation)
            center.update([try card("alerting", incoming: false, operation: operation)])
            center.update([active])
            #expect(center.phase == .active(cardID: "sim", call: active.calls[0]))
            let web = try card("active", record: 50, incoming: false)
            center.update([web])
            #expect(center.phase == .elsewhere(cardID: "sim", call: web.calls[0]))
            #expect(audio.events.last == .stop)
        } else {
            #expect(center.phase == .idle)
            #expect(center.notice == "已经有一通电话在进行中")
            #expect(audio.events.isEmpty)
        }
    }

    @Test func repeatedDialKeepsOneSystemCallAndAudio() async throws {
        defer { server.close() }
        let center = center, system = center.systemCalls
        server.reply()
        let dial = try #require(center.beginDial("13900000002", cardID: "sim", redial: true))
        #expect(center.redialing)
        _ = system.update(center.phase)
        let id = try #require(system.currentID)
        await dial.value
        let request = try #require(server.requests.first)
        #expect(try callRequestBody(request) == ["to": "13900000002"])
        #expect(request.value(forHTTPHeaderField: "X-Call-State") == "dial")
        let operation = try #require(request.value(forHTTPHeaderField: "X-Call-Operation"))
        for attempt in 1...8 {
            for retrying in [false, true] {
                center.update([try card(retrying ? "dialing" : "alerting", record: retrying ? 0 : attempt,
                                        incoming: false, operation: operation, attempt: attempt, retrying: retrying)])
                #expect(center.redialing)
                #expect(center.connectingRedial?.attempt == attempt)
                #expect((center.connectingRedial?.nextAt != nil) == retrying)
                #expect(system.update(center.phase).isEmpty)
                #expect(system.currentID == id)
            }
        }
        let active = try card("active", record: 9, incoming: false, operation: operation, attempt: 9)
        center.update([active])
        #expect(!center.redialing)
        #expect(center.connectingRedial == nil)
        #expect(system.update(center.phase) == [.connected(id)])
        #expect(system.systemID(cardID: "sim", recordID: 9) == id)
        #expect(audio.events == [.start("sim", mic: true)])
        center.update([])
        #expect(center.phase == .ended("通话结束"))
        expectPosts(["redial"])
    }

    @Test(arguments: [true, false]) func relaunchCanOnlyEndConfirmedOutgoing(redial: Bool) async throws {
        defer { server.close() }
        let folder = FileManager.default.temporaryDirectory.appendingPathComponent(UUID().uuidString)
        defer { try? Library.removeFolder(folder) }
        let saved = Library(api: server.api, folder: folder)
        let first = CallCenter(api: server.api, audio: audio, recoveryLibrary: saved, rules: { nil })
        server.reply()
        await first.beginDial("13900000002", cardID: "sim", redial: redial)?.value
        let dial = try #require(server.requests.first)
        let operation = try #require(dial.value(forHTTPHeaderField: "X-Call-Operation"))
        let initial = try card("alerting", incoming: false, operation: operation, attempt: redial ? 1 : nil)
        first.update([initial])
        #expect(!first.canEndPrevious(cardID: "sim", call: initial.calls[0]))
        let savedStream = try #require(dial.value(forHTTPHeaderField: "X-Call-Stream"))
        #expect(saved.lastOutgoing?.stream == savedStream)
        let restored = Library(api: server.api, folder: folder)
        let freshAudio = RecordingAudio()
        let reopened = CallCenter(api: server.api, audio: freshAudio, recoveryLibrary: restored, rules: { nil })
        let latest = try card(redial ? "dialing" : "active", record: redial ? 42 : 31, incoming: false,
                              operation: operation, attempt: redial ? 3 : nil, retrying: redial)
        let live = latest.calls[0]
        #expect(!reopened.canEndPrevious(cardID: "sim", call: live))
        reopened.update([latest])
        #expect(reopened.canEndPrevious(cardID: "sim", call: live))
        #expect(!reopened.canEndPrevious(cardID: "other", call: live))
        #expect(freshAudio.events.isEmpty)
        let stale = try card("alerting", record: 32, incoming: false, operation: operation).calls[0]
        #expect(!(await reopened.endPrevious(cardID: "sim", call: stale)))
        let foreign = try card("alerting", incoming: false, operation: UUID().uuidString, attempt: redial ? 1 : nil)
        #expect(!(await reopened.endPrevious(cardID: "sim", call: foreign.calls[0])))
        #expect(server.requests.count == 1)
        server.fail(.networkConnectionLost)
        #expect(!(await reopened.endPrevious(cardID: "sim", call: live)))
        #expect(reopened.canEndPrevious(cardID: "sim", call: live))
        server.reply()
        #expect(await reopened.endPrevious(cardID: "sim", call: live))
        #expect(!(await reopened.endPrevious(cardID: "sim", call: live)))
        expectPosts([redial ? "redial" : "dial", "hangup", "hangup"])
        let req = try #require(server.requests.last)
        #expect(req.value(forHTTPHeaderField: "X-Call-Stream") == savedStream)
        #expect(req.value(forHTTPHeaderField: "X-Call-Generation") == live.generation)
        #expect(req.value(forHTTPHeaderField: "X-Call-Operation") == operation)
        #expect(req.value(forHTTPHeaderField: "X-Call-State") == "owned")
        #expect(freshAudio.events.isEmpty)
        #expect(Library(api: server.api, folder: folder).lastOutgoing == nil)
        first.update([])
    }

    @Test func endedOrReplacedOutgoingCannotBeRecovered() async throws {
        defer { server.close() }
        let folder = FileManager.default.temporaryDirectory.appendingPathComponent(UUID().uuidString)
        defer { try? Library.removeFolder(folder) }
        let library = Library(api: server.api, folder: folder)
        let handle = OutgoingHandle(cardID: "sim", operation: "old", generation: "call-31", stream: "old-stream")
        let old = try card("alerting", incoming: false, operation: "old")
        let previous = old.calls[0]
        let new = try card("alerting", incoming: false, operation: "new")
        let incoming = try card("active", incoming: true, operation: "old")
        let other = try card("active", id: "other", incoming: false, operation: "old")
        for snapshot in [[], [new], [incoming], [other]] {
            library.rememberOutgoing(handle)
            let center = CallCenter(api: server.api, audio: audio, recoveryLibrary: library, rules: { nil })
            center.update([old])
            #expect(center.canEndPrevious(cardID: "sim", call: previous))
            center.update(snapshot)
            #expect(!(await center.endPrevious(cardID: "sim", call: previous)))
            #expect(library.lastOutgoing == nil)
        }
        library.rememberOutgoing(handle)
        library.erase()
        #expect(Library(api: server.api, folder: folder).lastOutgoing == nil)
        #expect(server.requests.isEmpty)
        #expect(audio.events.isEmpty)
    }

    @Test(arguments: [true, false]) func stopRedialBetweenAttempts(acknowledged: Bool) async throws {
        defer { server.close() }
        let center = center
        server.reply()
        await center.beginDial("13900000002", cardID: "sim", redial: true)?.value
        let operation = try #require(server.requests.first?.value(forHTTPHeaderField: "X-Call-Operation"))
        center.update([try card("dialing", incoming: false, operation: operation, attempt: 6, retrying: true)])
        if acknowledged { server.reply() } else { server.fail(.networkConnectionLost) }
        let ended = await center.hangup()
        #expect(ended == acknowledged)
        #expect(audio.events.last == .stop)
        expectPosts(["redial", "hangup"])
        #expect(server.requests.last?.value(forHTTPHeaderField: "X-Call-Generation") == "redial")
        #expect(server.requests.last?.value(forHTTPHeaderField: "X-Call-Operation") == operation)
        center.update([])
        #expect(!center.redialing)
    }

    @Test func answerOtherCardCancelsRedialFirst() async throws {
        defer { server.close() }
        let center = center
        server.reply()
        await center.beginDial("13900000002", cardID: "sim", redial: true)?.value
        let operation = try #require(server.requests.first?.value(forHTTPHeaderField: "X-Call-Operation"))
        center.update([try card("alerting", incoming: false, operation: operation, attempt: 2),
                       try card("incoming", id: "other")])
        #expect(center.beginAnswerWaiting(holdCurrent: true) == nil)
        server.reply()
        server.reply()
        let task = try #require(center.beginAnswerWaiting(holdCurrent: false))
        await task.value
        #expect(server.requests.compactMap { $0.url?.path } == ["/api/devices/sim/call/redial",
                "/api/devices/sim/call/hangup", "/api/devices/other/call/answer"])
        #expect(server.requests[1].value(forHTTPHeaderField: "X-Call-Generation") == "redial")
    }

    @Test func redialCannotFallBackToOrdinaryDial() async throws {
        defer { server.close() }
        let center = center
        #expect(center.beginDial("1234", cardID: "sim", redial: true) == nil)
        server.reply(404)
        await center.beginDial("12368", cardID: "sim", redial: true)?.value
        expectPosts(["redial"])
        #expect(center.phase == .idle)
        #expect(center.notice?.contains("更新服务端") == true)
    }

    @Test(arguments: [true, false]) func queueWaitsForExplicitTakeover(muted: Bool) async throws {
        defer { server.close() }
        let center = center
        server.reply()
        await center.dial("13900000002", cardID: "sim")
        let operation = try #require(server.requests.first?.value(forHTTPHeaderField: "X-Call-Operation"))
        let active = try card("active", incoming: false, operation: operation)
        center.update([active])
        if muted { center.setMuted(true) }
        #expect(await !center.setQueue(true, cardID: "sim", generation: "other"))
        server.reply()
        #expect(await center.setQueue(true, cardID: "sim", generation: "call-31"))
        let post = try #require(server.requests.last)
        #expect(try callRequestBody(post) == ["enabled": true])
        #expect(post.value(forHTTPHeaderField: "X-Call-Generation") == "call-31")
        #expect(post.value(forHTTPHeaderField: "X-Call-State") == "owned")
        #expect(post.value(forHTTPHeaderField: "X-Call-Stream") == server.requests.first?.value(forHTTPHeaderField: "X-Call-Stream"))
        for state in ["starting", "waiting", "human", "attention", "error", "unknown"] {
            let snapshot = try card("active", incoming: false, operation: operation, queue: state)
            center.update([snapshot])
            let queue = try #require(snapshot.calls.first?.queue)
            #expect(queue.needsOwner == !["starting", "waiting"].contains(state))
            #expect(queue.presses == 2)
            #expect(queue.lastKey == "#")
            #expect(audio.events.last == .mic(false))
            #expect(await !center.dtmf("3"))
            center.confirmSystemMute(false, external: true)
            #expect(center.muted == muted)
        }
        server.reply()
        #expect(await center.setQueue(false, cardID: "sim", generation: "call-31"))
        #expect(try callRequestBody(#require(server.requests.last)) == ["enabled": false])
        #expect(!audio.events.contains(.mic(true)))
        center.update([active])
        #expect(audio.events.last == .mic(!muted))
        server.reply()
        #expect(await center.dtmf("3"))
        expectPosts(["dial", "queue", "queue", "dtmf"])
    }

    @Test func queueDoesNotControlAnIncomingCall() async throws {
        defer { server.close() }
        let center = center
        center.update([try card("incoming")])
        server.reply()
        await center.answer()
        center.update([try card("active")])
        #expect(await !center.setQueue(true, cardID: "sim", generation: "call-31"))
        expectPosts(["answer"])
    }

    @Test func queueRemembersMuteAcrossHoldAndFailedTakeover() async throws {
        defer { server.close() }
        let center = center
        server.reply()
        await center.dial("13900000002", cardID: "sim")
        let operation = try #require(server.requests.first?.value(forHTTPHeaderField: "X-Call-Operation"))
        let active = try card("active", incoming: false, operation: operation)
        center.update([active])
        center.setMuted(true)
        center.update([try card("active", incoming: false, operation: operation, queue: "waiting")])
        center.update([try card("held", incoming: false, operation: operation, queue: "attention")])
        #expect(audio.events.last == .stop)
        center.update([try card("active", incoming: false, operation: operation, queue: "attention")])
        try await waitUntil { audio.events.last == .mic(false) }
        #expect(center.muted)
        server.fail(.networkConnectionLost)
        #expect(await !center.setQueue(false, cardID: "sim", generation: "call-31"))
        #expect(center.muted)
        #expect(await !center.dtmf("1"))
        server.reply()
        #expect(await center.setQueue(false, cardID: "sim", generation: "call-31"))
        center.update([active])
        #expect(center.muted)
        #expect(audio.events.last == .mic(false))
        expectPosts(["dial", "queue", "queue"])
    }

    @Test func permissionBeforePost() async throws {
        defer { server.close() }
        let center = center
        let dial = try #require(center.beginDial("13900000002", cardID: "sim") {
            throw APIError.rejected("没有麦克风权限，请在设置里打开")
        })
        #expect(center.phase == .connecting(cardID: "sim", number: "13900000002"))
        await dial.value
        #expect(center.phase == .idle)
        #expect(center.notice == "没有麦克风权限，请在设置里打开")

        center.update([try card("incoming")])
        let ai = try card("active", ai: true)
        let answer = try #require(center.beginAnswer { center.update([ai]) })
        #expect(center.phase == .connecting(cardID: "sim", number: "13900000002"))
        await answer.value
        #expect(center.phase == .assistant(cardID: "sim", call: ai.calls[0], ai: ai.assistant))
        #expect(center.notice == nil)
        #expect(audio.events.isEmpty)
        expectPosts([])
    }

    @Test func callErrorsUseCardWording() async {
        defer { server.close() }
        let center = center
        for (problem, expected) in [("设备已停用，请先在设备页启用", "这张卡已停用，请先启用"),
                                    ("模组忙，请稍后重试", "卡正忙，请稍后重试"),
                                    ("SIM 卡未就绪，暂时无法发送短信", "卡还没准备好，暂时无法通话")] {
            server.reply(422, #"{"error":"\#(problem)"}"#)
            await center.dial("13900000002", cardID: "sim")
            #expect(center.notice == expected)
            #expect(center.phase == .idle)
        }
        #expect(audio.events.isEmpty)
    }

    @Test func inCallControls() async throws {
        defer { server.close() }
        let center = center
        center.update([try card("incoming")])
        for _ in 0..<5 { server.reply() }
        await center.skipAssistant()
        await center.assistantNow()
        center.update([try card("active", ai: true)])
        await center.takeOver()
        #expect(audio.events == [.start("sim", mic: true)])
        center.update([try card("active")])
        center.setMuted(true)
        #expect(center.muted)
        #expect(audio.events.last == .mic(false))
        await center.dtmf("1")
        await center.hangup()
        expectPosts(["assistant/skip", "assistant", "takeover", "dtmf", "hangup"])
        #expect(try callRequestBody(server.requests[3]) == ["key": "1"])
        center.update([])
        #expect(!center.muted)
    }

    @Test func lateAnswerCannotAttachToReplacement() async throws {
        defer { server.close() }
        let center = center
        center.update([try card("incoming")])
        let reply = server.exchange()
        let task = Task { await center.answer() }
        try await waitUntil { server.requests.count == 1 }
        let replacement = try card("active", record: 32)
        center.update([replacement])
        finishReply(reply, "{}")
        await task.value
        #expect(center.phase == .elsewhere(cardID: "sim", call: replacement.calls[0]))
        #expect(!audio.events.contains(.start("sim", mic: true)))
    }
    @Test func dialBeforeFirstSnapshot() async throws {
        defer { server.close() }
        let center = center
        let reply = server.exchange()
        let dial = Task { await center.dial("13900000002", cardID: "sim") }
        try await waitUntil { server.requests.count == 1 }
        let other = try card("incoming", id: "secondary", record: 32)
        center.update([other])
        #expect(center.phase == .connecting(cardID: "sim", number: "13900000002"))
        #expect(center.otherRinging == other.calls[0])
        finishReply(reply, "{}")
        await dial.value
        #expect(audio.events == [.start("sim", mic: true)])
        // The first snapshot for our card already shows a different incoming call.
        let web = try card("active", record: 35)
        center.update([web])
        #expect(center.phase == .elsewhere(cardID: "sim", call: web.calls[0]))
        #expect(audio.events.last == .stop)
    }

    @Test func callEndsDuringAudioStartup() async throws {
        defer { server.close() }
        let center = center
        center.update([try card("incoming")])
        var resume: CheckedContinuation<Void, Never>?
        audio.beforeStart = { await withCheckedContinuation { resume = $0 } }
        server.reply()
        let answer = Task { await center.answer() }
        try await waitUntil { resume != nil }
        center.update([])
        resume?.resume()
        await answer.value
        #expect(center.phase == .ended("通话结束"))
        #expect(audio.events.last == .stop)
    }
}

@MainActor extension CallCenterTests {
    @Test(arguments: [true, false]) func submittedDialEnd(fallback: Bool) async throws {
        defer { server.close() }
        let center = center
        let held = server.exchange()
        let task = try #require(center.beginDial("13900000002", cardID: "sim") {
            if fallback {
                let start = SystemCallStart()
                start.refuse()
                try await center.prepareAudio(using: start)
            }
        })
        try await waitUntil { server.requests.count == 1 }
        let operation = server.requests[0].value(forHTTPHeaderField: "X-Call-Operation")
        #expect(operation?.isEmpty == false)
        server.reply()
        await center.hangup()
        finishReply(held, "{}")
        await task.value
        expectPosts(["dial", "hangup"])
        #expect(server.requests.last?.value(forHTTPHeaderField: "X-Call-Operation") == operation)
        #expect(center.phase == .ended("通话结束"))
        #expect(!audio.events.contains(.start("sim", mic: true)))
        if fallback { #expect(audio.events == [.stop]) }
    }

    @Test(arguments: [true, false], [true, false]) func dialAcknowledgement(lost: Bool, fallback: Bool) async throws {
        defer { server.close() }
        let center = center
        var confirmed: [String] = []
        center.onDialConfirmed = { confirmed.append($0) }
        if lost { server.fail(.networkConnectionLost) } else { server.reply() }
        let dial = try #require(center.beginDial("13900000002", cardID: "sim") {
            if fallback {
                let start = SystemCallStart()
                start.refuse()
                try await center.prepareAudio(using: start)
            }
        })
        await dial.value
        center.update([])
        #expect(center.phase == .connecting(cardID: "sim", number: "13900000002"))
        if let duplicate = center.beginDial("10086", cardID: "sim") {
            duplicate.cancel()
            await duplicate.value
            Issue.record("redial enabled before reconciliation")
        }
        let operation = try #require(server.requests.first?.value(forHTTPHeaderField: "X-Call-Operation"))
        let active = try ownedOutgoing(operation)
        #expect(confirmed == (lost ? [] : ["13900000002"]))
        center.update([active])
        try await waitUntil { center.phase == .active(cardID: "sim", call: active.calls[0]) }
        #expect(confirmed == ["13900000002"])
        #expect(server.requests.count { $0.url?.lastPathComponent == "dial" } == 1)
        center.update([])
    }

    private func ownedOutgoing(_ id: String) throws -> Card {
        try API.decode(
            Data(
                """
                {"id":"sim","calls":[{"id":3,"recordId":60,"state":"active","incoming":false,"number":"13900000002","generation":"leg","operation":"\(id)"}]}
                """.utf8))
    }

    @Test func sameNumberDoesNotClaimWebLeg() async throws {
        defer { server.close() }
        let center = center
        server.reply()
        await center.dial("13900000002", cardID: "sim")
        let web = try ownedOutgoing("unrelated")
        center.update([web])
        #expect(center.phase == .elsewhere(cardID: "sim", call: web.calls[0]))
    }

    @Test func takeoverKeepsConnectingUntilStatus() async throws {
        defer { server.close() }
        let center = center
        let ai = try card("active", ai: true)
        center.update([ai])
        let held = server.exchange()
        let task = Task { await center.takeOver() }
        try await waitUntil { server.requests.count == 1 }
        center.update([ai])
        #expect(center.phase == .connecting(cardID: "sim", number: "13900000002"))
        finishReply(held, "{}")
        await task.value
        #expect(center.phase == .connecting(cardID: "sim", number: "13900000002"))
        let active = try card("active")
        center.update([active])
        #expect(center.phase == .active(cardID: "sim", call: active.calls[0]))
    }

    @Test func failSilentWithoutRules() async throws {
        defer { server.close() }
        let rules = CallRulesStore(api: server.api)
        server.fail(.networkConnectionLost)
        await rules.load()
        #expect(rules.notice != nil)
        let center = CallCenter(
            api: server.api, audio: audio, rules: { rules.rules }, now: { goTime("2026-12-13T19:00:00Z")! })
        let ring = try card("incoming")
        center.update([ring])
        #expect(center.phase == .ringing(cardID: "sim", call: ring.calls[0], aiAt: nil, silent: true))
    }

    @Test(arguments: [
        ("+1 (212) 555-0100", "+12125550100"),
        ("+86 138-0000-1001", "+8613800001001"),
        ("+86 20 1234 5678", "+862012345678")
    ])
    func internationalDial(input: String, expected: String) async throws {
        defer { server.close() }
        let center = center
        #expect(dialNumber(from: input) == expected)
        server.reply()
        await center.dial(input, cardID: "sim")
        #expect(center.phase == .connecting(cardID: "sim", number: expected))
        expectPosts(["dial"])
        #expect(try callRequestBody(#require(server.requests.first)) == ["to": expected])
    }

    @Test(arguments: ["+", "+86", "++123", "1+23", "+123456789012345678901"])
    func invalidInternationalDial(input: String) {
        defer { server.close() }
        let center = center
        #expect(center.beginDial(input, cardID: "sim") == nil)
        #expect(center.phase == .idle)
        expectPosts([])
    }

    @Test func homeFiltersBlockedHistory() throws {
        defer { server.close() }
        let folder = try TestFolder()
        defer { folder.remove() }
        try FileManager.default.createDirectory(at: folder.url, withIntermediateDirectories: true)
        let json =
            #"{"items":[{"id":1,"number":"10010","deviceId":"sim","direction":"in","startedAt":"2026-12-13T00:00:00Z","handledBy":"rule","status":"rejected"},{"id":2,"number":"10086","deviceId":"sim","direction":"in","startedAt":"2026-12-13T00:00:00Z","status":"rejected"}]}"#
        try Data(json.utf8).write(to: folder.file("callbacks.json"))
        let library = Library(api: server.api, folder: folder.url)
        #expect(library.callbacks.map(\.id) == [2])
    }
}

@MainActor extension CallCenterTests {
    @Test func resetAndEndSubmittedDial() async throws {
        defer { server.close() }
        let center = center
        let held = server.exchange()
        let task = try #require(center.beginDial("10086", cardID: "sim"))
        let commands = center.systemCalls.update(center.phase)
        guard case .start(let id, _, _, _) = commands.first else {
            Issue.record("missing system start")
            return
        }
        try await waitUntil { server.requests.count == 1 }
        server.reply()
        #expect(await center.providerReset(id))
        finishReply(held, "{}")
        await task.value
        #expect(center.systemCalls.currentID == nil)
        #expect(center.phase == .ended("通话结束"))
        expectPosts(["dial", "hangup"])
        #expect(!audio.events.contains(.start("sim", mic: true)))
    }

    @Test func orderedDigitsAndCoalescedEnd() async throws {
        defer { server.close() }
        let center = center
        center.update([try card("incoming")])
        server.reply()
        await center.answer()
        center.update([try card("active")])
        let held = server.exchange()
        let one = center.sendDigits("1")
        try await waitUntil { server.requests.count == 2 }
        let two = center.sendDigits("2")
        let endReply = server.exchange()
        let end = center.endCall()
        let otherEnd = center.endCall()
        try await waitUntil { server.requests.count == 3 }
        reject(held, "按键失败")
        finishReply(endReply, "{}")
        #expect(await !one.value)
        #expect(await !two.value)
        #expect(await end.value)
        #expect(await otherEnd.value)
        expectPosts(["answer", "dtmf", "hangup"])
    }

    @Test func rejectUnmuteAndRapidToggle() async throws {
        defer { server.close() }
        let center = center
        center.systemMuteEnabled = true
        center.update([try card("incoming")])
        server.reply()
        await center.answer()
        center.update([try card("active")])
        center.setMuted(true)
        center.confirmSystemMute(true)
        center.setMuted(false)
        #expect(center.muted)
        center.rejectSystemMute()
        #expect(center.muted && center.requestedMute)
        #expect(center.notice != nil)
        center.setMuted(false)
        center.setMuted(true)
        center.confirmSystemMute(false)
        #expect(center.muted && center.requestedMute)
        #expect(!audio.events.contains(.mic(true)))
    }

    @Test func externalAudioRouteWins() {
        var route = SpeakerRoute()
        route.observe(.speaker)
        #expect(route.speaker)
        route.observe(.accessory)
        #expect(!route.speaker)
        route.observe(.accessory)
        #expect(!route.speaker)
    }

    @Test func speakerSurvivesOneLocalRebuild() {
        let now = ContinuousClock.now
        var route = SpeakerRoute()
        route.observe(.receiver)
        let enable = route.beginToggle(at: now)
        #expect(enable)
        #expect(!route.speaker && route.monitorProximity)
        route.observe(.speaker, change: .override(previous: .receiver))
        route.graphStopped()
        #expect(!route.speaker && !route.monitorProximity)
        route.observe(.speaker, change: .configuration)
        let early = route.takeSpeakerRetry(at: now + .milliseconds(150))
        #expect(!early)
        // The new graph initially reported speaker, then settled on receiver.
        route.observe(.receiver)
        #expect(!route.speaker && route.monitorProximity)
        let retry = route.takeSpeakerRetry(at: now + .milliseconds(600))
        #expect(retry)
        route.observe(.receiver, change: .configuration)
        let repeated = route.takeSpeakerRetry(at: now + .milliseconds(800))
        #expect(!repeated)
        route.observe(.speaker)
        #expect(route.speaker && !route.monitorProximity)
    }

    @Test func speakerRequiresRecentToggleAndConfiguration() {
        let now = ContinuousClock.now
        var route = SpeakerRoute()
        route.observe(.receiver, change: .configuration)
        let unrequested = route.takeSpeakerRetry(at: now)
        #expect(!unrequested)
        _ = route.beginToggle(at: now)
        route.observe(.receiver)
        let unconfirmed = route.takeSpeakerRetry(at: now + .milliseconds(150))
        #expect(!unconfirmed)
        route.observe(.receiver, change: .configuration)
        let expired = route.takeSpeakerRetry(at: now + .seconds(2))
        #expect(!expired)
    }

    @Test func speakerYieldsToSystemAndDeviceChanges() {
        let now = ContinuousClock.now
        let changes: [(SpeakerRoute.Output, SpeakerRoute.Change)] = [
            (.receiver, .override(previous: .speaker)),
            (.speaker, .override(previous: .speaker)), // Still seeing stale output.
            (.speaker, .override(previous: nil)),
            (.speaker, .external), (.receiver, .external),
            (.accessory, .configuration), (.interrupted, .snapshot)
        ]
        for (output, change) in changes {
            var route = SpeakerRoute()
            route.observe(.receiver)
            _ = route.beginToggle(at: now)
            route.observe(.speaker, change: .configuration)
            route.graphStopped()
            route.observe(output, change: change)
            route.observe(.receiver, change: .configuration)
            let retry = route.takeSpeakerRetry(at: now + .milliseconds(200))
            #expect(!retry)
        }
    }

    @Test func speakerAcknowledgementDuringRebuild() {
        let now = ContinuousClock.now
        var route = SpeakerRoute()
        route.observe(.receiver)
        _ = route.beginToggle(at: now)
        route.graphStopped()
        route.observe(.speaker, change: .override(previous: .receiver))
        route.graphStopped()
        route.observe(.receiver, change: .configuration)
        let retry = route.takeSpeakerRetry(at: now + .milliseconds(350))
        #expect(retry)
    }

    @Test func failedOverrideCannotRetryAfterRebuild() {
        let now = ContinuousClock.now
        var route = SpeakerRoute()
        route.observe(.receiver)
        _ = route.beginToggle(at: now)
        route.cancelRequest()
        route.observe(.receiver, change: .configuration)
        let retry = route.takeSpeakerRetry(at: now + .milliseconds(150))
        #expect(!retry && route.monitorProximity)
    }

    @Test func turningSpeakerOffCancelsRebuildRetry() {
        let now = ContinuousClock.now
        var route = SpeakerRoute()
        route.observe(.receiver)
        _ = route.beginToggle(at: now)
        route.observe(.speaker, change: .override(previous: .receiver))
        let enable = route.beginToggle(at: now)
        #expect(!enable)
        route.observe(.receiver, change: .configuration)
        let retry = route.takeSpeakerRetry(at: now + .milliseconds(150))
        #expect(!retry)
    }

    @Test func failedAppAudioLeavesAssistant() async throws {
        defer { server.close() }
        let center = center
        let ai = try card("active", ai: true)
        center.update([ai])
        await center.listen(true)
        audio.refuseAppAudio = true
        let start = SystemCallStart()
        start.refuse()
        await center.takeOver { try await center.prepareAudio(using: start) }
        #expect(center.notice == "声音没能打开")
        #expect(center.phase == .assistant(cardID: "sim", call: ai.calls[0], ai: ai.assistant))
        #expect(center.listening)
        #expect(server.requests.isEmpty)
        #expect(!audio.events.contains(.mic(true)))
    }
}

@MainActor extension CallCenterTests {
    @Test func activeResetRejectsStaleUUID() async throws {
        defer { server.close() }
        let center = center
        center.update([try card("incoming")])
        server.reply()
        await center.answer()
        let active = try card("active")
        center.update([active])
        let system = center.systemCalls
        _ = system.update(center.phase)
        let id = try #require(system.currentID)
        #expect(await !center.providerReset(UUID()))
        server.reply(422, #"{"error":"未确认"}"#)
        #expect(await !center.providerReset(id))
        #expect(center.notice == "系统通话已重置，没能确认挂断，请重试")
        #expect(system.update(center.phase).isEmpty)
        expectPosts(["answer", "hangup"])
    }

    @Test func headsetAndInterruption() {
        var route = SpeakerRoute()
        route.observe(.speaker)
        #expect(route.speaker && !route.monitorProximity)
        route.observe(.accessory)
        #expect(!route.speaker && !route.monitorProximity)
        route.observe(.interrupted)
        route.observe(.accessory)
        #expect(!route.speaker && !route.monitorProximity)
        route.observe(.receiver)
        #expect(!route.speaker && route.monitorProximity)
    }

    @Test func lostDialStatusBarrier() async throws {
        defer { server.close() }
        let center = center
        server.fail(.networkConnectionLost)
        server.reply(200, #"{"state":"ended"}"#)
        await center.dial("13900000002", cardID: "sim")
        try await waitUntil { center.phase == .ended("通话结束") }
        expectPosts(["dial", "dial-status"])
        let operation = try #require(server.requests.first?.value(forHTTPHeaderField: "X-Call-Operation"))
        #expect(server.requests.last?.value(forHTTPHeaderField: "X-Call-Operation") == operation)
    }
}

@MainActor extension CallCenterTests {
    @Test func digitsWaitForPreviousReply() async throws {
        defer { server.close() }
        let center = center
        center.update([try card("incoming")])
        server.reply()
        await center.answer()
        center.update([try card("active")])
        let held = server.exchange()
        server.reply()
        server.reply()
        let first = center.sendDigits("12")
        let second = center.sendDigits("3")
        try await waitUntil { server.requests.count == 2 }
        #expect(try callRequestBody(server.requests[1]) == ["key": "1"])
        finishReply(held, "{}")
        #expect(await first.value)
        #expect(await second.value)
        expectPosts(["answer", "dtmf", "dtmf", "dtmf"])
        #expect(try callRequestBody(server.requests[2]) == ["key": "2"])
        #expect(try callRequestBody(server.requests[3]) == ["key": "3"])
        #expect(server.requests.allSatisfy { $0.value(forHTTPHeaderField: "X-Call-Generation") == "call-31" })
    }

    @Test func dialStatusBeforeLostResponse() async throws {
        defer { server.close() }
        let center = center
        let held = server.exchange()
        let task = try #require(center.beginDial("13900000002", cardID: "sim"))
        try await waitUntil { server.requests.count == 1 }
        let operation = try #require(server.requests.first?.value(forHTTPHeaderField: "X-Call-Operation"))
        let leg = try ownedOutgoing(operation)
        center.update([leg])
        held.yield(.failure(.networkConnectionLost))
        held.finish()
        await task.value
        #expect(center.phase == .active(cardID: "sim", call: leg.calls[0]))
        try await waitUntil { audio.events == [.start("sim", mic: true)] }
        expectPosts(["dial"])
    }

    @Test func gatewayOverridesStaleQuietSchedule() throws {
        defer { server.close() }
        let center = center
        for silent in [true, false] {
            let ring = try card("incoming", silent: silent)
            center.update([ring])
            #expect(center.phase == .ringing(cardID: "sim", call: ring.calls[0], aiAt: nil, silent: silent))
        }
    }
}

@MainActor extension CallCenterTests {
    enum Entry: CaseIterable, Sendable { case answer, dial, takeover, listeningTakeover }
    enum StartFailure: CaseIterable, Sendable {
        case unavailable, refused, unanswered, noActivation, reset, resetBeforeActivation
    }

    @Test(arguments: Entry.allCases, StartFailure.allCases)
    func appAudioFallback(entry: Entry, failure: StartFailure) async throws {
        defer { server.close() }
        let center = center
        center.systemMuteEnabled = true
        let start = SystemCallStart(timeout: .milliseconds(30))
        let prepare: @MainActor () async throws -> Void = {
            #expect(center.phase == .connecting(cardID: "sim", number: "13900000002"))
            #expect(self.server.requests.isEmpty)
            switch failure {
            case .unavailable: break
            case .refused: start.refuse()
            case .unanswered: break
            case .noActivation: start.accept()
            case .reset: #expect(!start.providerReset())
            case .resetBeforeActivation:
                start.accept()
                #expect(!start.providerReset())
            }
            var retired = false
            try await center.prepareAudio(using: failure == .unavailable ? nil : start) {
                #expect(self.audio.appSessions == 0)
                retired = true
                start.cancel()
            }
            #expect(retired)
            #expect(self.audio.appSessions == 1)
            #expect(self.server.requests.isEmpty)
        }

        let reply = server.exchange()
        let task: Task<Void, Never>
        let action: String
        switch entry {
        case .answer:
            action = "answer"
            center.update([try card("incoming")])
            task = try #require(center.beginAnswer(prepare: prepare))
            #expect(center.phase == .connecting(cardID: "sim", number: "13900000002"))
        case .dial:
            action = "dial"
            task = try #require(center.beginDial("13900000002", cardID: "sim", prepare: prepare))
            #expect(center.phase == .connecting(cardID: "sim", number: "13900000002"))
        case .takeover, .listeningTakeover:
            action = "takeover"
            center.update([try card("active", ai: true)])
            if entry == .listeningTakeover { await center.listen(true) }
            task = Task { await center.takeOver(prepare: prepare) }
        }
        defer { task.cancel(); reply.finish() }
        try await waitUntil { server.requests.count == 1 }
        if failure != .unavailable { #expect(start.route == .app) }
        #expect(!center.systemMuteEnabled)
        #expect(!audio.events.contains(.mic(true)))
        #expect(!audio.events.contains(.start("sim", mic: true)))
        // A tardy fulfillment, activation or reset cannot steal local audio or submit another operation.
        if failure != .unavailable {
            start.accept()
            start.activate()
            #expect(!start.providerReset())
            #expect(start.route == .app)
        }
        finishReply(reply, "{}")
        await task.value
        let operation = server.requests[0].value(forHTTPHeaderField: "X-Call-Operation")
        if entry == .dial { #expect(operation != nil) }
        let active = try card("active", incoming: entry != .dial, operation: operation)
        center.update([active])
        #expect(center.phase == .active(cardID: "sim", call: active.calls[0]))
        #expect(center.notice == nil)
        #expect(audio.events == (entry == .listeningTakeover ? [.start("sim", mic: false), .mic(true)] : [.start("sim", mic: true)]))
        center.setMuted(true)
        center.setMuted(false)
        #expect(!center.muted)
        expectPosts([action])
        center.update([])
        #expect(audio.events.last == .stop)
    }

    @Test func endWhileStartPendingNeverFallsBack() async throws {
        defer { server.close() }
        let center = center
        let start = SystemCallStart(timeout: .seconds(60))
        let dial = try #require(center.beginDial("10086", cardID: "sim") {
            try await center.prepareAudio(using: start)
        })
        try await waitUntil { start.isWaiting }
        #expect(await center.hangup())
        try await waitUntil { !start.isWaiting }
        await dial.value
        start.refuse()
        #expect(audio.appSessions == 0)
        #expect(server.requests.isEmpty)
        #expect(center.phase == .ended("通话结束"))
    }

    @Test func rejectedFallbackReleasesAudio() async throws {
        defer { server.close() }
        let center = center
        let start = SystemCallStart(timeout: .seconds(60))
        center.update([try card("incoming")])
        let ringing = center.phase
        server.reply(422, #"{"error":"通话失败"}"#)
        let answer = try #require(center.beginAnswer { try await center.prepareAudio(using: start) })
        try await waitUntil { start.isWaiting }
        start.refuse()
        await answer.value
        #expect(center.phase == ringing)
        #expect(center.notice == "通话失败")
        #expect(audio.appSessions == 1)
        #expect(audio.events == [.stop])
        expectPosts(["answer"])
    }

    @Test func systemAudioWaitsForActivation() async throws {
        defer { server.close() }
        let center = center
        let start = SystemCallStart(timeout: .seconds(5))
        center.update([try card("incoming")])
        server.reply()
        let answer = try #require(center.beginAnswer { try await center.prepareAudio(using: start) })
        try await waitUntil { start.isWaiting }
        start.accept()
        #expect(start.route == nil)
        #expect(server.requests.isEmpty)
        start.activate()
        await answer.value
        #expect(start.route == .system)
        #expect(start.providerReset())
        #expect(center.systemMuteEnabled)
        #expect(audio.appSessions == 0)
        expectPosts(["answer"])
    }
}

@MainActor extension CallCenterTests {
    private func cardWithCalls(_ calls: [[String: Any]], id: String = "sim", ai: Bool = false, aiRecord: Int = 0) throws -> Card {
        let assistant: [String: Any] = ["active": ai, "recordId": aiRecord, "phase": ai ? "talking" : "", "error": "", "lines": []]
        return try API.decode(JSONSerialization.data(withJSONObject: ["id": id, "calls": calls, "assistant": assistant]))
    }

    private func leg(_ state: String, record: Int, name: String = "张师傅", number: String = "13900000002") -> [String: Any] {
        var c: [String: Any] = [
            "id": record,
            "state": state,
            "recordId": record,
            "startedAt": "2026-12-13T12:00:00Z",
            "incoming": true,
            "name": name,
            "number": number,
            "generation": "call-\(record)",
        ]
        if state == "active" || state == "held" {
            c["answeredAt"] = "2026-12-13T12:00:05Z"
        }
        return c
    }

    @Test func sameCardWaitingHoldAndAcceptSwapAndAutoResume() async throws {
        defer { server.close() }
        let center = center
        center.update([try cardWithCalls([leg("incoming", record: 1)])])
        server.reply()
        await center.answer()
        let active1 = try cardWithCalls([leg("active", record: 1)])
        center.update([active1])
        #expect(center.phase == .active(cardID: "sim", call: active1.calls[0]))

        // Second incoming call arrives as waiting on the same card
        let withWaiting = try cardWithCalls([leg("active", record: 1), leg("waiting", record: 2, name: "李四")])
        center.update([withWaiting])
        #expect(center.phase == .active(cardID: "sim", call: withWaiting.calls[0]))
        #expect(center.waitingCall?.call.recordId == 2)
        #expect(center.waitingCall?.aiAt == nil)

        // Hold & Accept
        server.reply()
        let task = try #require(center.beginAnswerWaiting(holdCurrent: true))
        await task.value
        #expect(try callRequestBody(#require(server.requests.last)) == ["hold": true])
        #expect(server.requests.last?.value(forHTTPHeaderField: "X-Call-Generation") == "call-2")

        let swappedIn = try cardWithCalls([leg("held", record: 1), leg("active", record: 2, name: "李四")])
        center.update([swappedIn])
        #expect(center.phase == .active(cardID: "sim", call: swappedIn.calls[1]))
        #expect(center.heldCall?.call.recordId == 1)

        // Swap back to call 1
        server.reply()
        #expect(await center.swapCalls().value)
        #expect(server.requests.last?.url?.path == "/api/devices/sim/call/hold")
        #expect(server.requests.last?.value(forHTTPHeaderField: "X-Call-Generation") == "call-1")
        let backTo1 = try cardWithCalls([leg("active", record: 1), leg("held", record: 2, name: "李四")])
        center.update([backTo1])
        #expect(center.phase == .active(cardID: "sim", call: backTo1.calls[0]))
        #expect(center.heldCall?.call.recordId == 2)

        // Remote hangup of call 1 leaves call 2 owned and active
        let only2 = try cardWithCalls([leg("active", record: 2, name: "李四")])
        center.update([only2])
        #expect(center.phase == .active(cardID: "sim", call: only2.calls[0]))
        #expect(center.heldCall == nil)
    }

    @Test func sameCardWaitingDeclineAndEndAndAccept() async throws {
        defer { server.close() }
        let center = center
        center.update([try cardWithCalls([leg("incoming", record: 1)])])
        server.reply()
        await center.answer()
        let active1 = try cardWithCalls([leg("active", record: 1)])
        center.update([active1])

        // Decline waiting
        center.update([try cardWithCalls([leg("active", record: 1), leg("waiting", record: 2, name: "李四")])])
        server.reply()
        await center.declineWaiting()
        #expect(server.requests.last?.url?.path == "/api/devices/sim/call/decline")
        #expect(server.requests.last?.value(forHTTPHeaderField: "X-Call-Generation") == "call-2")

        // End & Accept
        center.update([try cardWithCalls([leg("active", record: 1), leg("waiting", record: 3, name: "王五")])])
        server.reply()
        let task = try #require(center.beginAnswerWaiting(holdCurrent: false))
        await task.value
        #expect(try callRequestBody(#require(server.requests.last)) == ["hold": false])
        #expect(server.requests.last?.value(forHTTPHeaderField: "X-Call-Generation") == "call-3")
    }

    @Test func crossCardHoldAndAcceptSwapAndAutoResume() async throws {
        defer { server.close() }
        let center = center
        center.update([try cardWithCalls([leg("incoming", record: 1)], id: "sim1")])
        server.reply()
        await center.answer()
        center.update([try cardWithCalls([leg("active", record: 1)], id: "sim1")])

        // Second call arrives on sim2
        let sim1Active = try cardWithCalls([leg("active", record: 1)], id: "sim1")
        let sim2Ring = try cardWithCalls([leg("incoming", record: 2, name: "李四")], id: "sim2")
        center.update([sim1Active, sim2Ring])
        #expect(center.waitingCall?.cardID == "sim2")
        #expect(center.waitingCall?.call.recordId == 2)

        // Hold & Accept across cards: holds sim1 first, then answers sim2
        server.reply() // hold sim1
        server.reply() // answer sim2
        let task = try #require(center.beginAnswerWaiting(holdCurrent: true))
        await task.value
        let paths = server.requests.suffix(2).compactMap { $0.url?.path }
        #expect(paths == ["/api/devices/sim1/call/hold", "/api/devices/sim2/call/answer"])

        let sim1Held = try cardWithCalls([leg("held", record: 1)], id: "sim1")
        let sim2Active = try cardWithCalls([leg("active", record: 2, name: "李四")], id: "sim2")
        center.update([sim1Held, sim2Active])
        #expect(center.phase == .active(cardID: "sim2", call: sim2Active.calls[0]))
        #expect(center.heldCall?.cardID == "sim1")

        // Cross-card swap: holds sim2, resumes sim1
        server.reply() // hold sim2
        server.reply() // unhold sim1
        #expect(await center.swapCalls().value)
        let swapPaths = server.requests.suffix(2).compactMap { $0.url?.path }
        #expect(swapPaths == ["/api/devices/sim2/call/hold", "/api/devices/sim1/call/hold"])

        // When sim2 ends while sim1 is held, auto-resume triggers unhold on sim1
        server.reply() // auto-resume unhold sim1
        center.update([sim1Held])
        try await waitUntil { server.requests.last?.url?.path == "/api/devices/sim1/call/hold" }
        #expect(try callRequestBody(#require(server.requests.last)) == ["held": false])
    }

    @Test func loneHoldAndResumePreservesOwnership() async throws {
        defer { server.close() }
        let center = center
        center.update([try cardWithCalls([leg("incoming", record: 1)])])
        server.reply()
        await center.answer()
        let active = try cardWithCalls([leg("active", record: 1)])
        center.update([active])

        server.reply()
        #expect(await center.setHeld(true).value)
        let held = try cardWithCalls([leg("held", record: 1)])
        center.update([held])
        #expect(center.phase == .active(cardID: "sim", call: held.calls[0]))
        #expect(audio.events.last == .stop)

        server.reply()
        #expect(await center.setHeld(false).value)
        center.update([active])
        #expect(center.phase == .active(cardID: "sim", call: active.calls[0]))
    }

    @Test func switchingFlagDuringSwap() async throws {
        defer { server.close() }
        let center = center
        center.update([try cardWithCalls([leg("incoming", record: 1)])])
        server.reply()
        await center.answer()
        let active1 = try cardWithCalls([leg("active", record: 1)])
        center.update([active1])

        let withHeld = try cardWithCalls([leg("held", record: 1), leg("active", record: 2, name: "李四")])
        center.update([withHeld])
        #expect(!center.switching)

        let swapExchange = server.exchange()
        let swapTask = center.swapCalls()
        #expect(center.switching)
        try await waitUntil { server.requests.last?.url?.path == "/api/devices/sim/call/hold" }
        #expect(center.switching)
        finishReply(swapExchange, "{}")
        #expect(await swapTask.value)
        #expect(!center.switching)
    }

    @Test func crossCardAnswerWaitingKeepsAssistantRunning() async throws {
        defer { server.close() }
        let center = center
        let sim1AI = try cardWithCalls([leg("active", record: 1)], id: "sim1", ai: true, aiRecord: 1)
        let sim2Ring = try cardWithCalls([leg("incoming", record: 2, name: "李四")], id: "sim2")
        center.update([sim1AI, sim2Ring])
        #expect(center.phase == .assistant(cardID: "sim1", call: sim1AI.calls[0], ai: sim1AI.assistant))
        #expect(center.waitingCall?.cardID == "sim2")
        #expect(center.waitingCall?.call.recordId == 2)

        // Cross-card answer during AI must NOT hold or hang up sim1.
        server.reply() // answer sim2 only
        let task = try #require(center.beginAnswerWaiting(holdCurrent: true))
        await task.value
        let paths = server.requests.compactMap { $0.url?.path }
        #expect(paths == ["/api/devices/sim2/call/answer"])

        let sim2Active = try cardWithCalls([leg("active", record: 2, name: "李四")], id: "sim2")
        center.update([sim1AI, sim2Active])
        #expect(center.phase == .active(cardID: "sim2", call: sim2Active.calls[0]))
        #expect(center.heldCall == nil)

        // When sim2 ends, focus returns cleanly to sim1's ongoing AI call.
        center.update([sim1AI])
        #expect(center.phase == .assistant(cardID: "sim1", call: sim1AI.calls[0], ai: sim1AI.assistant))
    }

    @Test func crossCardEndAndAnswerWaitingHangsUpAssistant() async throws {
        defer { server.close() }
        let center = center
        let sim1AI = try cardWithCalls([leg("active", record: 1)], id: "sim1", ai: true, aiRecord: 1)
        let sim2Ring = try cardWithCalls([leg("incoming", record: 2, name: "李四")], id: "sim2")
        center.update([sim1AI, sim2Ring])

        server.reply() // hangup sim1 assistant
        server.reply() // answer sim2
        let task = try #require(center.beginAnswerWaiting(holdCurrent: false))
        await task.value
        let paths = server.requests.compactMap { $0.url?.path }
        #expect(paths == ["/api/devices/sim1/call/hangup", "/api/devices/sim2/call/answer"])
        #expect(server.requests[0].value(forHTTPHeaderField: "X-Call-State") == "assistant")
    }

    @Test func answerWaitingWhileListeningToAssistantSwitchesAudioToWaitingCard() async throws {
        defer { server.close() }
        let center = center
        let sim1AI = try cardWithCalls([leg("active", record: 1)], id: "sim1", ai: true, aiRecord: 1)
        let sim2Ring = try cardWithCalls([leg("incoming", record: 2, name: "李四")], id: "sim2")
        center.update([sim1AI, sim2Ring])
        await center.listen(true)
        #expect(center.listening)
        #expect(audio.events == [.start("sim1", mic: false)])

        server.reply() // answer sim2
        let task = try #require(center.beginAnswerWaiting(holdCurrent: true))
        await task.value
        #expect(!center.listening)
        #expect(audio.events == [.start("sim1", mic: false), .stop, .start("sim2", mic: true)])
    }

    @Test func holdingOwnedCallWhileOtherCardHasAssistantKeepsOwnedFocus() async throws {
        defer { server.close() }
        let center = center
        let sim1AI = try cardWithCalls([leg("active", record: 1)], id: "sim1", ai: true, aiRecord: 1)
        let sim2Ring = try cardWithCalls([leg("incoming", record: 2, name: "李四")], id: "sim2")
        center.update([sim1AI, sim2Ring])

        server.reply()
        let task = try #require(center.beginAnswerWaiting(holdCurrent: true))
        await task.value
        let sim2Active = try cardWithCalls([leg("active", record: 2, name: "李四")], id: "sim2")
        center.update([sim1AI, sim2Active])
        #expect(center.phase == .active(cardID: "sim2", call: sim2Active.calls[0]))

        // Hold sim2 while sim1 is still running AI: focus must stay on owned sim2 so user can unhold.
        let sim2Held = try cardWithCalls([leg("held", record: 2, name: "李四")], id: "sim2")
        center.update([sim1AI, sim2Held])
        #expect(center.phase == .active(cardID: "sim2", call: sim2Held.calls[0]))
        #expect(center.heldCall == nil)
    }

    @Test func holdAndAcceptConnectingPreservesHeldCallAndSystemCalls() async throws {
        defer { server.close() }
        let center = center
        let system = center.systemCalls

        // Call 1 rings and is answered in-app (free-account model starts CallKit on active/connecting).
        let call1Ringing = try cardWithCalls([leg("incoming", record: 1)])
        center.update([call1Ringing])
        #expect(system.sync(phase: center.phase, held: center.heldCall, waiting: center.waitingCall).isEmpty)
        server.reply()
        await center.answer()
        let call1Active = try cardWithCalls([leg("active", record: 1)])
        center.update([call1Active])
        let started1 = system.sync(phase: center.phase, held: center.heldCall, waiting: center.waitingCall)
        let id1 = try #require(system.systemID(cardID: "sim", recordID: 1))
        #expect(started1 == [.start(id1, number: "13900000002", name: "张师傅", outgoing: false), .connected(id1)])

        // Call 2 arrives as waiting (shown in-app; CallKit stays with Call 1).
        let withWaiting = try cardWithCalls([leg("active", record: 1), leg("waiting", record: 2, name: "李四")])
        center.update([withWaiting])
        #expect(system.sync(phase: center.phase, held: center.heldCall, waiting: center.waitingCall).isEmpty)

        // Answer Call 2 with holdCurrent=true while POST /answer is still in flight.
        let answerExchange = server.exchange()
        let answerTask = try #require(center.beginAnswerWaiting(holdCurrent: true))

        // Immediately (before HTTP response): Call 1 stays in heldCall, waitingCall is cleared,
        // and SystemCalls.sync holds Call 1 before starting Call 2 (NO .end).
        #expect(center.phase == .connecting(cardID: "sim", number: "13900000002"))
        #expect(center.heldCall?.call.recordId == 1)
        #expect(center.waitingCall == nil)
        let duringConnecting = system.sync(phase: center.phase, held: center.heldCall, waiting: center.waitingCall, switching: center.switching)
        var startedID2: UUID?
        if duringConnecting.count == 2,
           case .setHeld(id1, true) = duringConnecting[0],
           case let .start(id2, "13900000002", "李四", false) = duringConnecting[1] {
            startedID2 = id2
        } else {
            Issue.record("expected hold then start, got \(duringConnecting)")
        }
        #expect(system.systemID(cardID: "sim", recordID: 1) == id1)

        // Server answers and sends snapshot with Call 1 held, Call 2 active.
        try await waitUntil { server.requests.last?.url?.path == "/api/devices/sim/call/answer" }
        finishReply(answerExchange, "{}")
        await answerTask.value
        let settledSnapshot = try cardWithCalls([leg("held", record: 1), leg("active", record: 2, name: "李四")])
        center.update([settledSnapshot])
        let settled = system.sync(phase: center.phase, held: center.heldCall, waiting: center.waitingCall, switching: center.switching)
        if let startedID2 {
            #expect(settled == [.connected(startedID2)])
            #expect(system.systemID(cardID: "sim", recordID: 2) == startedID2)
        }
        #expect(system.systemID(cardID: "sim", recordID: 1) == id1)
    }

    @Test func crossCardConnectingHangupTargetsWaitingCard() async throws {
        defer { server.close() }
        let center = center
        center.update([try cardWithCalls([leg("incoming", record: 1)], id: "sim1")])
        server.reply()
        await center.answer()
        let sim1Active = try cardWithCalls([leg("active", record: 1)], id: "sim1")
        let sim2Ring = try cardWithCalls([leg("incoming", record: 2, name: "李四")], id: "sim2")
        center.update([sim1Active, sim2Ring])

        server.reply() // hold sim1
        let answerExchange = server.exchange() // answer sim2 in flight
        let answerTask = try #require(center.beginAnswerWaiting(holdCurrent: true))
        try await waitUntil { server.requests.last?.url?.path == "/api/devices/sim2/call/answer" }

        server.reply() // hangup sim2
        let hangupOK = await center.endCall().value
        #expect(hangupOK)
        answerExchange.finish()
        await answerTask.value
        #expect(server.requests.last?.url?.path == "/api/devices/sim2/call/hangup")
    }
}

extension CallCenterTests {
    @Test func queueStartClosesCaptureImmediatelyAndRejectsLateAction() async throws {
        defer { server.close() }
        let center = center
        server.reply()
        await center.dial("13900000002", cardID: "sim")
        let op = try #require(server.requests[0].value(forHTTPHeaderField: "X-Call-Operation"))
        let active = try card("active", incoming:false, operation:op, features:true)
        center.update([active])
        let stale = QueueKeyOffer(generation:"call-31", key:"5", deadline:.now - .seconds(1))
        #expect(center.beginQueue(true, cardID:"sim", generation:"call-31", initialKey:stale) == nil)
        let pending = server.exchange()
        let first = QueueKeyOffer(generation:"call-31", key:"7", deadline:.now + .seconds(4))
        let task = try #require(center.beginQueue(true, cardID:"sim", generation:"call-31", speakOnHuman:true, initialKey:first))
        #expect(audio.events.last == .mic(false))
        #expect(center.queuePending)
        center.confirmSystemMute(false, external:true)
        #expect(!audio.events.contains(.mic(true)))
        try await waitUntil { server.requests.count == 2 }
        let body = try callRequestBody(server.requests[1])
        #expect(body["enabled"] as? Bool == true)
        #expect(body["speakOnHuman"] as? Bool == true)
        #expect(body["initialKey"] as? String == "7")
        #expect(body["queueRevision"] as? Int == 4)
        let expires = try #require(body["initialKeyExpiresAt"] as? Int64)
        let remaining = expires - Int64(Date.now.timeIntervalSince1970 * 1000)
        #expect(remaining > 0 && remaining <= 4000)
        pending.yield(.failure(.networkConnectionLost)); pending.finish()
        #expect(await !task.value)
        #expect(center.queuePending)
        #expect(await !center.dtmf("2"))
        server.reply()
        #expect(await center.setQueue(false, cardID:"sim", generation:"call-31"))
        #expect(!center.queuePending)
        #expect(audio.events.last == .mic(true))
        expectPosts(["dial","queue","queue"])
    }

    @Test func queueReplayIsOwnerScopedAndTakeoverStopsNewRequests() async throws {
        defer { server.close() }
        let center = center
        server.reply()
        await center.dial("13900000002", cardID:"sim")
        let op = try #require(server.requests[0].value(forHTTPHeaderField: "X-Call-Operation"))
        let active = try card("active", incoming:false, operation:op, features:true)
        center.update([active])
        server.reply()
        #expect(await center.setQueue(true, cardID:"sim", generation:"call-31"))
        let start = try callRequestBody(server.requests[1])
        #expect(start["speakOnHuman"] as? Bool == false)
        #expect(start["queueRevision"] as? Int == 4)
        #expect(start["initialKeyExpiresAt"] == nil)
        #expect(start["initialKey"] == nil)
        center.update([try card("active", incoming:false, operation:op, queue:"human", features:true)])
        server.reply(200,#"{"text":"您好","audio":""}"#)
        let reply = try await center.queueReplay(cardID:"sim",generation:"call-31")
        #expect(reply.text == "您好")
        #expect(server.requests.last?.url?.path.hasSuffix("queue/replay") == true)
        #expect(server.requests.last?.value(forHTTPHeaderField:"X-Call-Generation") == "call-31")
        #expect(server.requests.last?.value(forHTTPHeaderField:"X-Call-State") == "owned")
        #expect(server.requests.last?.value(forHTTPHeaderField:"X-Call-Stream") == server.requests.first?.value(forHTTPHeaderField:"X-Call-Stream"))
        server.reply()
        #expect(await center.setQueue(false, cardID:"sim", generation:"call-31"))
        center.update([active])
        let stop = try callRequestBody(server.requests[3])
        #expect(stop["queueRevision"] as? Int == 4)
        #expect(stop["initialKeyExpiresAt"] == nil)
        let attempt = try? await center.queueReplay(cardID:"sim", generation:"call-31")
        #expect(attempt == nil)
        expectPosts(["dial","queue","queue/replay","queue"])
    }

    @Test func queueFailureRestoresOnlyAnOriginallyOpenMic() async throws {
        defer { server.close() }
        let center = center
        server.reply()
        await center.dial("13900000002", cardID:"sim")
        let op = try #require(server.requests[0].value(forHTTPHeaderField:"X-Call-Operation"))
        center.update([try card("active", incoming:false, operation:op)])
        for muted in [false,true] {
            center.setMuted(muted)
            server.reply(422, #"{"error":"未配置"}"#)
            #expect(await !center.setQueue(true, cardID:"sim", generation:"call-31"))
            #expect(!center.queuePending)
            #expect(audio.events.last == .mic(!muted))
        }
    }
}
