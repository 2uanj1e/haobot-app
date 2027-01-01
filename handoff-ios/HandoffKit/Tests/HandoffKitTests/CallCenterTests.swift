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
                  attempt: Int? = nil, retrying: Bool = false, queue: String? = nil, features: Bool = false,
                  quality: [String: Any]? = nil) throws -> Card {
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
    call["quality"] = quality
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
        #expect(!center.dialing)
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

    // What the status says of the signal changes all the time; the call does not.
    @Test func signalDoesNotTouchTheCall() async throws {
        defer { server.close() }
        let center = center, system = SystemCalls()
        center.update([try card("incoming")])
        let reply = server.exchange()
        let answer = try #require(center.beginAnswer())
        finishReply(reply, "{}")
        await answer.value
        center.update([try card("active", quality: ["line": "good"])])
        #expect(!system.update(center.phase).isEmpty)
        let events = audio.events
        for quality in [["line": "poor", "side": "peer"], ["line": "good", "gone": true], ["line": "good"], nil] as [[String: Any]?] {
            let next = try card("active", quality: quality)
            center.update([next])
            #expect(center.phase == .active(cardID: "sim", call: next.calls[0]))
            #expect(system.update(center.phase).isEmpty)
        }
        #expect(audio.events == events)
        #expect(server.requests.count == 1)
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
            #expect(center.dialing)
            center.update([active])
            #expect(center.phase == .active(cardID: "sim", call: active.calls[0]))
            #expect(!center.dialing)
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
        #expect(center.notice?.contains("版本太旧") == true)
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
        for (problem, expected) in [("设备已停用，请先在设备页启用", "这张卡已停用，要在网页的「SIM 卡」里启用"),
                                    ("通话已变化，请刷新后重试", "这通电话刚刚变了，请再试一次"),
                                    ("主号打不了电话：模组断开了", "主号打不了电话：模组断开了"),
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
        #expect(center.notice == "没能确认挂断，请再挂一次")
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
        #expect(center.waitingCall?.aiAt == nil && center.waitingCall?.sharesCard == true)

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

    /// The two clocks may differ by minutes, and only the gateway's counts.
    @Test(arguments: [-420.0, 0, 420]) func queueKeyExpiresByTheGatewayClock(ahead: TimeInterval) async throws {
        defer { server.close() }
        let center = center
        func gatewayNow() -> Int64 { Int64((Date.now.timeIntervalSince1970 + ahead) * 1000) }
        server.reply(headers: ["X-Gateway-Time": String(gatewayNow())])
        await center.dial("13900000002", cardID: "sim")
        let op = try #require(server.requests[0].value(forHTTPHeaderField: "X-Call-Operation"))
        center.update([try card("active", incoming: false, operation: op, features: true)])
        server.reply()
        let offer = QueueKeyOffer(generation: "call-31", key: "7", deadline: .now + .seconds(4))
        #expect(await center.setQueue(true, cardID: "sim", generation: "call-31", initialKey: offer))
        let expires = try #require(callRequestBody(server.requests[1])["initialKeyExpiresAt"] as? Int64)
        #expect((1...4005).contains(expires - gatewayNow()))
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

/// Two calls at once, and what goes wrong between them.
@MainActor extension CallCenterTests {
    private func dialed(_ state: String, record: Int, operation: String) -> [String: Any] {
        var call = leg(state, record: record)
        call["incoming"] = false
        call["operation"] = operation
        return call
    }

    private var paths: [String] {
        server.requests.compactMap { $0.url?.path.replacingOccurrences(of: "/api/devices/", with: "") }
    }

    /// Our call 1 on sim1, answered here.
    private func talking(_ center: CallCenter, id: String = "sim1") async throws {
        center.update([try cardWithCalls([leg("incoming", record: 1)], id: id)])
        server.reply()
        await center.answer()
        center.update([try cardWithCalls([leg("active", record: 1)], id: id)])
    }

    @Test func systemHangupWhileAnswering() async throws {
        defer { server.close() }
        let center = center
        center.update([try cardWithCalls([leg("incoming", record: 1)])])
        server.reply()
        await center.answer()
        center.update([try cardWithCalls([leg("answering", record: 1)])])
        server.reply()
        #expect(await center.endCall(cardID: "sim", generation: "call-1").value)
        #expect(server.requests.last?.url?.path == "/api/devices/sim/call/hangup")
        #expect(server.requests.last?.value(forHTTPHeaderField: "X-Call-State") == "owned")
    }

    @Test(arguments: [true, false]) func answeringEndsAnUnansweredDial(hold: Bool) async throws {
        defer { server.close() }
        let center = center
        server.reply()
        await center.dial("13900000002", cardID: "sim1")
        let operation = try #require(server.requests.first?.value(forHTTPHeaderField: "X-Call-Operation"))
        center.update([try cardWithCalls([dialed("alerting", record: 1, operation: operation)], id: "sim1"),
                       try cardWithCalls([leg("incoming", record: 2)], id: "sim2")])
        #expect(!center.canHoldCurrent)
        server.reply()
        server.reply()
        await center.beginAnswerWaiting(holdCurrent: hold)?.value
        #expect(paths == ["sim1/call/dial", "sim1/call/hangup", "sim2/call/answer"])
        let active = try cardWithCalls([leg("active", record: 2)], id: "sim2")
        center.update([active])
        #expect(center.phase == .active(cardID: "sim2", call: active.calls[0]))
        #expect(audio.events.last == .start("sim2", mic: true))
    }

    @Test func answeringWaitsForTheHangupUnderWay() async throws {
        defer { server.close() }
        let center = center
        server.reply()
        await center.dial("13900000002", cardID: "sim1")
        let operation = try #require(server.requests.first?.value(forHTTPHeaderField: "X-Call-Operation"))
        let ringing = try cardWithCalls([leg("incoming", record: 2)], id: "sim2")
        center.update([try cardWithCalls([dialed("alerting", record: 1, operation: operation)], id: "sim1"), ringing])
        let hangup = server.exchange()
        let ending = center.endCall()
        try await waitUntil { paths.last == "sim1/call/hangup" }
        let start = SystemCallStart()
        start.accept()
        start.activate()
        let answer = try #require(center.beginAnswerWaiting(holdCurrent: true) { try await center.prepareAudio(using: start) })
        try await Task.sleep(for: .milliseconds(50))
        #expect(paths.last == "sim1/call/hangup")
        server.reply()
        finishReply(hangup, "{}")
        #expect(await ending.value)
        await answer.value
        #expect(paths == ["sim1/call/dial", "sim1/call/hangup", "sim2/call/answer"])
        let active = try cardWithCalls([leg("active", record: 2)], id: "sim2")
        center.update([active])
        #expect(center.phase == .active(cardID: "sim2", call: active.calls[0]))
        #expect(audio.events.last == .start("sim2", mic: true))
    }

    @Test func failedHangupKeepsTheWaitingCallRinging() async throws {
        defer { server.close() }
        let center = center
        server.reply()
        await center.dial("13900000002", cardID: "sim1")
        let operation = try #require(server.requests.first?.value(forHTTPHeaderField: "X-Call-Operation"))
        center.update([try cardWithCalls([dialed("alerting", record: 1, operation: operation)], id: "sim1"),
                       try cardWithCalls([leg("incoming", record: 2)], id: "sim2")])
        server.reply(422, #"{"error":"模组忙，请稍后重试"}"#)
        await center.beginAnswerWaiting(holdCurrent: false)?.value
        #expect(paths == ["sim1/call/dial", "sim1/call/hangup"])
        #expect(center.notice == "上一通没能挂断，请重试")
    }

    @Test func systemEndAndAcceptDuringRedial() async throws {
        defer { server.close() }
        let center = center
        server.reply()
        await center.beginDial("13900000002", cardID: "sim", redial: true)?.value
        let operation = try #require(server.requests.first?.value(forHTTPHeaderField: "X-Call-Operation"))
        center.update([try card("alerting", incoming: false, operation: operation, attempt: 2), try card("incoming", id: "other")])
        server.reply()
        server.reply()
        let ending = center.endCall()
        let answer = try #require(center.beginAnswerWaiting(holdCurrent: true))
        #expect(await ending.value)
        await answer.value
        #expect(paths == ["sim/call/redial", "sim/call/hangup", "other/call/answer"])
    }

    @Test func callTakenFromTheAssistantOnHoldIsOurs() async throws {
        defer { server.close() }
        let center = center
        center.update([try cardWithCalls([leg("active", record: 1), leg("waiting", record: 2)], ai: true, aiRecord: 1)])
        server.reply()
        await center.beginAnswerWaiting(holdCurrent: true)?.value
        #expect(try callRequestBody(#require(server.requests.last)) == ["hold": true])
        center.update([try cardWithCalls([leg("held", record: 1), leg("active", record: 2)])])
        #expect(center.heldCall?.call.recordId == 1)
        let resumed = try cardWithCalls([leg("active", record: 1)])
        center.update([resumed])
        #expect(center.phase == .active(cardID: "sim", call: resumed.calls[0]))
        try await waitUntil { audio.events.filter { $0 == .start("sim", mic: true) }.count == 2 }
    }

    @Test func systemHoldIsNotUndoneByAnOldStatus() async throws {
        defer { server.close() }
        let center = center, system = center.systemCalls
        func sync() -> [SystemCallCommand] {
            system.sync(phase: center.phase, held: center.heldCall, waiting: center.waitingCall,
                        switching: center.switching || center.holdSettling)
        }
        center.update([try cardWithCalls([leg("incoming", record: 1)])])
        #expect(sync().isEmpty)
        server.reply()
        await center.answer()
        let active = try cardWithCalls([leg("active", record: 1)])
        center.update([active])
        _ = sync()
        let id = try #require(system.systemID(cardID: "sim", recordID: 1))
        #expect(sync().isEmpty)
        system.systemHeld(id, onHold: true)
        server.reply()
        #expect(await center.setHeld(true).value)
        #expect(!center.switching && center.holdSettling)
        #expect(sync().isEmpty)
        center.update([active])
        #expect(sync().isEmpty)
        center.update([try cardWithCalls([leg("held", record: 1)])])
        #expect(!center.holdSettling)
        #expect(sync().isEmpty)
        // A resume that never shows is told to the system after all.
        system.systemHeld(id, onHold: false)
        server.reply()
        #expect(await center.setHeld(false).value)
        #expect(sync().isEmpty)
        try await Task.sleep(for: .milliseconds(3200))
        #expect(!center.holdSettling)
        #expect(sync() == [.setHeld(id, onHold: true)])
    }

    @Test func firstCallResumesWhenTheSecondIsGone() async throws {
        defer { server.close() }
        let center = center
        try await talking(center)
        let active = try cardWithCalls([leg("active", record: 1)], id: "sim1")
        let held = try cardWithCalls([leg("held", record: 1)], id: "sim1")
        let ringing = try cardWithCalls([leg("incoming", record: 2)], id: "sim2")
        center.update([active, ringing])
        server.reply()
        let answer = server.exchange()
        let task = try #require(center.beginAnswerWaiting(holdCurrent: true))
        try await waitUntil { paths.last == "sim2/call/answer" }
        center.update([held, ringing])
        server.reply()
        reject(answer, "没有正在响铃的来电")
        await task.value
        #expect(paths == ["sim1/call/answer", "sim1/call/hold", "sim2/call/answer", "sim1/call/hold"])
        #expect(try callRequestBody(#require(server.requests.last)) == ["held": false])
        #expect(center.notice == "来电已结束，或已在别处接听")
        audio.events = []
        center.update([active])
        try await waitUntil { audio.events.last == .start("sim1", mic: true) }
    }

    @Test func muteStaysWithItsCall() async throws {
        defer { server.close() }
        let center = center
        try await talking(center, id: "sim")
        center.setMuted(true)
        server.reply()
        #expect(await center.setHeld(true).value)
        center.update([try cardWithCalls([leg("held", record: 1)])])
        server.reply()
        #expect(await center.setHeld(false).value)
        audio.events = []
        center.update([try cardWithCalls([leg("active", record: 1)])])
        try await waitUntil { audio.events.contains(.start("sim", mic: false)) }
        #expect(center.muted && center.requestedMute)
        #expect(!audio.events.contains(.start("sim", mic: true)))
        #expect(audio.events.last == .mic(false))

        // The next caller is heard and hears us; the first one still doesn't.
        center.update([try cardWithCalls([leg("active", record: 1), leg("waiting", record: 2)])])
        audio.events = []
        server.reply()
        await center.beginAnswerWaiting(holdCurrent: true)?.value
        center.update([try cardWithCalls([leg("held", record: 1), leg("active", record: 2)])])
        #expect(!center.muted && !center.requestedMute)
        #expect(audio.events.last == .start("sim", mic: true))
        audio.events = []
        center.update([try cardWithCalls([leg("active", record: 1)])])
        try await waitUntil { audio.events.last == .mic(false) }
        #expect(center.muted && center.requestedMute)
        #expect(!audio.events.contains(.start("sim", mic: true)))
    }

    @Test func ownHeldCallComesBeforeSomebodyElses() async throws {
        defer { server.close() }
        let center = center
        try await talking(center)
        let other = try cardWithCalls([leg("active", record: 2)], id: "sim2")
        let held = try cardWithCalls([leg("held", record: 1)], id: "sim1")
        center.update([other, try cardWithCalls([leg("active", record: 1)], id: "sim1")])
        server.reply()
        #expect(await center.setHeld(true).value)
        center.update([other, held])
        #expect(center.phase == .active(cardID: "sim1", call: held.calls[0]))
    }

    @Test func soundOfAnEndedCallStopsAndTheNextStartsOnce() async throws {
        defer { server.close() }
        let center = center
        try await talking(center, id: "sim")
        center.update([try cardWithCalls([leg("active", record: 1), leg("waiting", record: 2)])])
        server.reply()
        await center.beginAnswerWaiting(holdCurrent: true)?.value
        center.update([try cardWithCalls([leg("held", record: 1), leg("active", record: 2)])])
        center.update([try cardWithCalls([leg("held", record: 1)])])
        #expect(audio.events.last == .stop)
        audio.events = []
        let active = try cardWithCalls([leg("active", record: 1)])
        center.update([active])
        center.update([active])
        try await waitUntil { !audio.events.isEmpty }
        try await Task.sleep(for: .milliseconds(100)) // time for a second start
        #expect(audio.events == [.start("sim", mic: true)])
    }

    @Test func lostAnswerIsAskedAgain() async throws {
        defer { server.close() }
        let center = center
        center.update([try cardWithCalls([leg("incoming", record: 1)])])
        server.fail(.networkConnectionLost)
        server.fail(.cannotConnectToHost)
        server.reply()
        let answer = try #require(center.beginAnswer())
        try await waitUntil { server.requests.count == 1 }
        let active = try cardWithCalls([leg("active", record: 1)])
        center.update([active])
        #expect(center.phase == .connecting(cardID: "sim", number: "13900000002"))
        await answer.value
        #expect(paths == ["sim/call/answer", "sim/call/answer", "sim/call/answer"])
        #expect(center.phase == .active(cardID: "sim", call: active.calls[0]))
        #expect(audio.events.last == .start("sim", mic: true))
    }

    @Test func lostAnswerThatSomebodyElseTook() async throws {
        defer { server.close() }
        let center = center
        center.update([try cardWithCalls([leg("incoming", record: 1)])])
        server.fail(.networkConnectionLost)
        server.reply(422, #"{"error":"没有正在响铃的来电"}"#)
        let answer = try #require(center.beginAnswer())
        try await waitUntil { server.requests.count == 1 }
        let active = try cardWithCalls([leg("active", record: 1)])
        center.update([active])
        await answer.value
        #expect(center.phase == .elsewhere(cardID: "sim", call: active.calls[0]))
        #expect(center.notice == "家里没回应，不知道有没有成功")
        #expect(audio.events.isEmpty)
    }
}

/// The first call while a second one, on another card, is answered or not.
@MainActor extension CallCenterTests {
    private var states: [String] {
        server.requests.map { $0.value(forHTTPHeaderField: "X-Call-State") ?? "" }
    }

    private func sync(_ center: CallCenter) -> [SystemCallCommand] {
        center.systemCalls.sync(phase: center.phase, held: center.heldCall, waiting: center.waitingCall,
                                switching: center.switching || center.holdSettling)
    }

    private func first(_ state: String) throws -> Card { try cardWithCalls([leg(state, record: 1)], id: "sim1") }
    private func second(_ state: String, ai: Bool = false) throws -> Card {
        try cardWithCalls([leg(state, record: 2)], id: "sim2", ai: ai, aiRecord: ai ? 2 : 0)
    }

    /// Our call 1 is under way on sim1 and call 2 rings on sim2.
    private func ringingSecond(_ center: CallCenter) async throws {
        center.answerRetries = [.milliseconds(5), .milliseconds(5)]
        try await talking(center)
        center.update([try first("active"), try second("incoming")])
    }

    private var resumes: Int {
        server.requests.count {
            $0.url?.path == "/api/devices/sim1/call/hold" && (try? callRequestBody($0))?["held"] as? Bool == false
        }
    }

    enum Taker: CaseIterable, Sendable { case otherPhone, assistant, nobody }

    @Test(arguments: Taker.allCases) func firstCallIsShownAgainWhenTheSecondIsRefused(taker: Taker) async throws {
        defer { server.close() }
        let center = center
        center.update([try first("incoming")])
        _ = sync(center)
        try await ringingSecond(center)
        _ = sync(center)
        let id = try #require(center.systemCalls.systemID(cardID: "sim1", recordID: 1))
        center.systemCalls.systemHeld(id, onHold: true)
        server.reply()
        let answer = server.exchange()
        let task = try #require(center.beginAnswerWaiting(holdCurrent: true))
        try await waitUntil { paths.last == "sim2/call/answer" }
        // The focus moves to the second call before it is refused.
        center.update([try first("held"), try second("incoming")])
        // The system is told of the second one as soon as it is being answered.
        #expect(sync(center).contains { if case .start = $0 { true } else { false } })
        server.reply()
        reject(answer, taker == .nobody ? "模组忙，请稍后重试" : "没有正在响铃的来电")
        await task.value
        #expect(resumes == 1)
        audio.events = []
        let other = try second(taker == .nobody ? "incoming" : "active", ai: taker == .assistant)
        let active = try first("active")
        center.update([active, other])
        #expect(center.phase == .active(cardID: "sim1", call: active.calls[0]))
        #expect(center.waitingCall?.cardID == (taker == .nobody ? "sim2" : nil))
        try await waitUntil { audio.events == [.start("sim1", mic: true)] }
        let ended = sync(center).contains { if case .end(id, _) = $0 { true } else { false } }
        #expect(!ended)
        #expect(center.systemCalls.systemID(cardID: "sim1", recordID: 1) == id)
        server.reply()
        #expect(await center.endCall().value)
        #expect(paths.last == "sim1/call/hangup")
    }

    @Test func refusedHoldKeepsTheFirstCallOnScreen() async throws {
        defer { server.close() }
        let center = center
        try await ringingSecond(center)
        audio.events = []
        let hold = server.exchange()
        let task = try #require(center.beginAnswerWaiting(holdCurrent: true))
        try await waitUntil { paths.last == "sim1/call/hold" }
        let active = try first("active"), ringing = try second("incoming")
        center.update([active, ringing])
        reject(hold, "当前线路不支持呼叫等待或保持")
        await task.value
        #expect(center.phase == .active(cardID: "sim1", call: active.calls[0]))
        #expect(center.waitingCall?.cardID == "sim2")
        #expect(center.notice == "当前线路不支持呼叫等待或保持")
        center.update([active, ringing])
        try await Task.sleep(for: .milliseconds(30))
        #expect(resumes == 0)
        #expect(audio.events.isEmpty)
    }

    /// `seen`: a status had already moved the focus to the second call.
    @Test(arguments: [true, false], [true, false])
    func firstCallResumesWhenTheSecondGoesDuringTheHold(assistant: Bool, seen: Bool) async throws {
        defer { server.close() }
        let center = center
        try await ringingSecond(center)
        let hold = server.exchange()
        let task = try #require(center.beginAnswerWaiting(holdCurrent: true))
        try await waitUntil { paths.last == "sim1/call/hold" }
        if seen { center.update([try first("active"), try second("incoming")]) }
        let rest = assistant ? [try second("active", ai: true)] : []
        let before = try first("active")
        center.update([before] + rest)
        #expect(center.phase == .active(cardID: "sim1", call: before.calls[0]))
        #expect(resumes == 0)
        server.reply()
        finishReply(hold, "{}")
        await task.value
        #expect(paths == ["sim1/call/answer", "sim1/call/hold", "sim1/call/hold"])
        #expect(resumes == 1)
        #expect(center.notice == "来电已结束，或已在别处接听")
        let held = try first("held"), active = try first("active")
        center.update([held] + rest)
        #expect(center.phase == .active(cardID: "sim1", call: held.calls[0]))
        audio.events = []
        center.update([active] + rest)
        #expect(center.phase == .active(cardID: "sim1", call: active.calls[0]))
        try await waitUntil { audio.events == [.start("sim1", mic: true)] }
        // End is about this call again, not the one that is gone.
        server.reply()
        #expect(await center.endCall().value)
        #expect(paths.last == "sim1/call/hangup")
        #expect(resumes == 1)
    }

    @Test(arguments: [true, false]) func firstCallResumesWhenTheReplyToTheHoldIsLost(held: Bool) async throws {
        defer { server.close() }
        let center = center
        try await ringingSecond(center)
        server.fail(.networkConnectionLost)
        await center.beginAnswerWaiting(holdCurrent: true)?.value
        #expect(paths.last == "sim1/call/hold")
        #expect(center.notice == "家里没回应，不知道有没有成功")
        #expect(resumes == 0)
        if held { server.reply() }
        for _ in 0..<2 { center.update([try first(held ? "held" : "active"), try second("incoming")]) }
        if held { try await waitUntil { resumes == 1 } } else { try await Task.sleep(for: .milliseconds(30)) }
        #expect(resumes == (held ? 1 : 0))
        let active = try first("active")
        center.update([active, try second("incoming")])
        #expect(center.phase == .active(cardID: "sim1", call: active.calls[0]))
        // From now on a hold is the owner's own.
        try await waitUntil { !center.switching }
        server.reply()
        #expect(await center.setHeld(true).value)
        center.update([try first("held"), try second("incoming")])
        try await Task.sleep(for: .milliseconds(30))
        #expect(resumes == (held ? 1 : 0))
    }

    @Test(arguments: [true, false]) func firstCallResumesWhenTheSecondIsEnded(answering: Bool) async throws {
        defer { server.close() }
        let center = center
        try await ringingSecond(center)
        let hold = server.exchange()
        let task = try #require(center.beginAnswerWaiting(holdCurrent: true))
        try await waitUntil { paths.last == "sim1/call/hold" }
        if answering {
            server.exchange()
            finishReply(hold, "{}")
            try await waitUntil { paths.last == "sim2/call/answer" }
        }
        server.reply()
        // No status has come since the tap: the focus is still on the first call.
        #expect(await center.endCall(cardID: "sim2", generation: "call-2").value)
        #expect(paths.last == "sim2/call/hangup")
        #expect(states.last == (answering ? "owned" : "ringing"))
        if !answering { finishReply(hold, "{}") }
        await task.value
        #expect(resumes == 0)
        server.reply()
        center.update([try first("held")])
        try await waitUntil { resumes == 1 }
        center.update([try first("held")])
        let active = try first("active")
        audio.events = []
        center.update([active])
        try await waitUntil { audio.events == [.start("sim1", mic: true)] }
        #expect(center.phase == .active(cardID: "sim1", call: active.calls[0]))
        #expect(center.notice == nil)
        #expect(paths.count { $0 == "sim2/call/answer" } == (answering ? 1 : 0))
        #expect(resumes == 1)
    }

    @Test func firstCallResumesWhenTheAnsweredOneEndsAtOnce() async throws {
        defer { server.close() }
        let center = center
        try await ringingSecond(center)
        server.reply()
        server.reply()
        await center.beginAnswerWaiting(holdCurrent: true)?.value
        #expect(audio.events.last == .start("sim2", mic: true))
        server.reply()
        center.update([try first("held")])
        try await waitUntil { resumes == 1 }
        #expect(audio.events.last == .stop)
        center.update([try first("active")])
        try await waitUntil { audio.events.last == .start("sim1", mic: true) }
        #expect(resumes == 1)
    }

    @Test func failedResumeIsTriedAgainWhileOnHold() async throws {
        defer { server.close() }
        let center = center
        try await ringingSecond(center)
        server.reply()
        server.reply(422, #"{"error":"没有正在响铃的来电"}"#)
        server.fail(.cannotConnectToHost)
        await center.beginAnswerWaiting(holdCurrent: true)?.value
        #expect(resumes == 1)
        #expect(center.notice == "连不上家里")
        server.reply()
        let held = try first("held")
        center.update([held])
        #expect(center.phase == .active(cardID: "sim1", call: held.calls[0]))
        try await waitUntil { resumes == 2 && center.notice == "来电已结束，或已在别处接听" }
        center.update([held])
        try await Task.sleep(for: .milliseconds(30))
        #expect(resumes == 2)
    }

    @Test func firstCallIsHeardOnlyOnceItIsBack() async throws {
        defer { server.close() }
        let center = center
        try await ringingSecond(center)
        server.reply()
        server.reply(422, #"{"error":"没有正在响铃的来电"}"#)
        let resume = server.exchange()
        let task = try #require(center.beginAnswerWaiting(holdCurrent: true))
        try await waitUntil { resumes == 1 }
        audio.events = []
        // A status from before the hold. The gateway still drops its sound.
        center.update([try first("active")])
        try await Task.sleep(for: .milliseconds(30))
        #expect(audio.events.isEmpty)
        finishReply(resume, "{}")
        await task.value
        #expect(audio.events == [.start("sim1", mic: true)])
    }

    @Test func endedFirstCallIsNotResumed() async throws {
        defer { server.close() }
        let center = center
        try await ringingSecond(center)
        server.reply()
        server.reply(422, #"{"error":"没有正在响铃的来电"}"#)
        server.fail(.cannotConnectToHost)
        await center.beginAnswerWaiting(holdCurrent: true)?.value
        #expect(resumes == 1)
        server.reply()
        #expect(await center.endCall().value)
        #expect(paths.last == "sim1/call/hangup")
        center.update([try first("held")])
        try await Task.sleep(for: .milliseconds(30))
        #expect(resumes == 1)
        center.update([])
        #expect(center.phase == .ended("通话结束"))
    }

    @Test func firstCallIsNotResumedOnceAnotherIsBeingAnswered() async throws {
        defer { server.close() }
        let center = center
        try await ringingSecond(center)
        let third = try cardWithCalls([leg("incoming", record: 3)], id: "sim3")
        server.fail(.networkConnectionLost)
        await center.beginAnswerWaiting(holdCurrent: true)?.value
        center.update([try first("active"), try second("incoming"), third])
        // Something else is still on its way when the resume is due.
        let decline = server.exchange()
        let declining = center.endCall(cardID: "sim3", generation: "call-3")
        try await waitUntil { paths.last == "sim3/call/hangup" }
        center.update([try first("held"), try second("incoming"), third])
        #expect(center.waitingCall?.cardID == "sim2")
        try await Task.sleep(for: .milliseconds(10))
        let answer = server.exchange()
        let task = try #require(center.beginAnswerWaiting(holdCurrent: true))
        try await waitUntil { paths.last == "sim2/call/answer" }
        finishReply(decline, "{}")
        #expect(await declining.value)
        try await Task.sleep(for: .milliseconds(30))
        #expect(resumes == 0)
        finishReply(answer, "{}")
        await task.value
        center.update([try first("held"), try second("active")])
        #expect(center.heldCall?.cardID == "sim1")
        #expect(resumes == 0)
    }

    @Test func bothStayOnHoldWhenTheOwnerWantsThat() async throws {
        defer { server.close() }
        let center = center
        try await ringingSecond(center)
        server.reply()
        server.reply()
        var ready: CheckedContinuation<Void, Never>?
        audio.beforeStart = { await withCheckedContinuation { ready = $0 } }
        let task = try #require(center.beginAnswerWaiting(holdCurrent: true))
        // The sound takes longer than the first status.
        try await waitUntil { ready != nil }
        center.update([try first("held"), try second("active")])
        server.reply()
        #expect(await center.setHeld(true).value)
        #expect(paths.last == "sim2/call/hold")
        center.update([try first("held"), try second("held")])
        audio.beforeStart = nil
        ready?.resume()
        await task.value
        center.update([try first("held"), try second("held")])
        try await Task.sleep(for: .milliseconds(30))
        #expect(resumes == 0)
        #expect(center.heldCall?.cardID == "sim1")
    }

    @Test func endOfTheFirstCallIsNotTakenForThatOfTheSecond() async throws {
        defer { server.close() }
        let center = center
        try await ringingSecond(center)
        server.reply()
        server.exchange()
        let task = try #require(center.beginAnswerWaiting(holdCurrent: true))
        try await waitUntil { paths.last == "sim2/call/answer" }
        let end = server.exchange()
        let ending = center.endCall()
        try await waitUntil { paths.last == "sim2/call/hangup" }
        server.reply()
        #expect(await center.endCall(cardID: "sim1", generation: "call-1").value)
        #expect(paths.last == "sim1/call/hangup")
        finishReply(end, "{}")
        #expect(await ending.value)
        await task.value
        center.update([try first("held")])
        try await Task.sleep(for: .milliseconds(30))
        #expect(resumes == 0)
        center.update([])
        #expect(center.phase == .ended("通话结束"))
    }

    @Test func firstCallStaysOnHoldWhileTheSecondIsAnswered() async throws {
        defer { server.close() }
        let center = center
        try await ringingSecond(center)
        server.reply()
        let answer = server.exchange()
        let task = try #require(center.beginAnswerWaiting(holdCurrent: true))
        try await waitUntil { paths.last == "sim2/call/answer" }
        center.update([try first("held"), try second("incoming")])
        #expect(await !center.swapCalls().value)
        #expect(await !center.setHeld(false, cardID: "sim1", generation: "call-1").value)
        finishReply(answer, "{}")
        await task.value
        let active = try second("active")
        center.update([try first("held"), active])
        #expect(center.phase == .active(cardID: "sim2", call: active.calls[0]))
        #expect(center.heldCall?.cardID == "sim1")
        // Now they can be switched, and call 1 is not resumed on its own later.
        server.reply()
        server.reply()
        #expect(await center.swapCalls().value)
        center.update([try first("active"), try second("held")])
        server.reply()
        #expect(await center.setHeld(true).value)
        center.update([try first("held"), try second("held")])
        try await Task.sleep(for: .milliseconds(30))
        #expect(resumes == 1)
    }

    @Test func firstCallStaysOnHoldWhenTheOtherCannotBeHeld() async throws {
        defer { server.close() }
        let center = center
        try await ringingSecond(center)
        server.reply()
        server.reply()
        await center.beginAnswerWaiting(holdCurrent: true)?.value
        let active = try second("active"), held = try first("held")
        center.update([held, active])
        server.reply(422, #"{"error":"模组忙，请稍后重试"}"#)
        #expect(await !center.setHeld(false, cardID: "sim1", generation: "call-1").value)
        #expect(paths.last == "sim2/call/hold")
        #expect(center.notice == "卡正忙，请稍后重试")
        #expect(resumes == 0)
        center.update([held, active])
        #expect(center.phase == .active(cardID: "sim2", call: active.calls[0]))
        #expect(center.heldCall?.cardID == "sim1")
    }

    @Test func bothOwnCallsStayReachable() async throws {
        defer { server.close() }
        let center = center
        try await ringingSecond(center)
        server.reply()
        server.reply()
        await center.beginAnswerWaiting(holdCurrent: true)?.value
        // The other line gave call 1 back by itself.
        let both = [try first("active"), try second("active")]
        for _ in 0..<2 { center.update(both) }
        #expect(center.phase == .active(cardID: "sim2", call: both[1].calls[0]))
        #expect(center.heldCall?.cardID == "sim1")
        server.reply()
        #expect(await center.endCall(cardID: "sim1", generation: "call-1").value)
        #expect(paths.last == "sim1/call/hangup")
        center.update(both)
        #expect(center.heldCall == nil)
    }

    @Test func refusedSecondCallKeepsTheFirstMuted() async throws {
        defer { server.close() }
        let center = center
        try await talking(center)
        center.setMuted(true)
        center.update([try first("active"), try second("incoming")])
        server.reply()
        server.reply(422, #"{"error":"没有正在响铃的来电"}"#)
        server.reply()
        audio.events = []
        // The system would not take the second call, which opens the app's own audio.
        await center.beginAnswerWaiting(holdCurrent: true) { try await center.prepareAudio(using: nil) }?.value
        #expect(resumes == 1)
        center.update([try first("active")])
        try await waitUntil { audio.events.last == .mic(false) }
        #expect(center.muted && center.requestedMute)
        #expect(!audio.events.contains(.start("sim1", mic: true)))
    }

    @Test func muteEndsWithItsCall() async throws {
        defer { server.close() }
        let center = center
        try await talking(center)
        center.setMuted(true)
        server.reply()
        #expect(await center.setHeld(true).value)
        center.update([try first("held")])
        #expect(center.muted)
        center.update([try second("incoming")])
        #expect(!center.muted && !center.requestedMute)
        audio.events = []
        server.reply()
        await center.answer()
        #expect(audio.events == [.start("sim2", mic: true)])
    }

    // MARK: The assistant's call that the second one was answered over

    /// The assistant talks on call 1, and call 2 waits on the same card.
    private func waitingOverAssistant(_ center: CallCenter) throws {
        center.answerRetries = []
        center.askAgain = .milliseconds(5)
        center.update([try cardWithCalls([leg("active", record: 1), leg("waiting", record: 2)], ai: true, aiRecord: 1)])
    }

    private func alone(_ state: String) throws -> Card { try cardWithCalls([leg(state, record: 1)]) }

    private var asked: [String] {
        server.requests.filter { $0.url?.path.hasSuffix("/dial-status") == true }
            .map { $0.value(forHTTPHeaderField: "X-Call-Generation") ?? "" }
    }

    @Test(arguments: ["active", "held"]) func assistantsCallIsOursAfterAFailedAnswer(state: String) async throws {
        defer { server.close() }
        let center = center
        try waitingOverAssistant(center)
        server.reply(422, #"{"error":"网络没有及时回应，请重试"}"#)
        await center.beginAnswerWaiting(holdCurrent: true)?.value
        audio.events = []
        server.reply(200, #"{"state":"ended"}"#) // the gateway has not seen it yet
        server.fail(.networkConnectionLost)
        server.reply(200, #"{"state":"placed"}"#)
        center.update([try alone(state)])
        try await waitUntil { if case .active = center.phase { true } else { false } }
        #expect(asked == ["call-1", "call-1", "call-1"])
        if state == "active" { try await waitUntil { audio.events == [.start("sim", mic: true)] } }
        server.reply()
        #expect(await center.endCall().value)
        #expect(server.requests.last?.value(forHTTPHeaderField: "X-Call-Generation") == "call-1")
        #expect(states.last == "owned")
    }

    @Test func assistantsCallIsOursAfterEndWhileAnswering() async throws {
        defer { server.close() }
        let center = center
        try waitingOverAssistant(center)
        let answer = server.exchange()
        defer { answer.finish() }
        let task = try #require(center.beginAnswerWaiting(holdCurrent: true))
        try await waitUntil { server.requests.last?.url?.path.hasSuffix("/answer") == true }
        server.reply()
        #expect(await center.endCall().value)
        await task.value
        server.reply(200, #"{"state":"placed"}"#)
        for state in ["held", "active"] { center.update([try alone(state)]) }
        try await waitUntil { audio.events.last == .start("sim", mic: true) }
        #expect(asked == ["call-1"])
        server.reply()
        #expect(await center.endCall().value)
    }

    @Test func assistantsCallTakenBySomebodyElseIsNotOurs() async throws {
        defer { server.close() }
        let center = center
        try waitingOverAssistant(center)
        server.reply(422, #"{"error":"没有正在响铃的来电"}"#)
        await center.beginAnswerWaiting(holdCurrent: true)?.value
        // The assistant goes on, so there is nothing to ask.
        for _ in 0..<3 { center.update([try cardWithCalls([leg("active", record: 1)], ai: true, aiRecord: 1)]) }
        #expect(asked.isEmpty)
        for _ in 0..<5 { server.reply(200, #"{"state":"ended"}"#) }
        center.update([try alone("active")])
        try await waitUntil { asked.count == 5 }
        try await Task.sleep(for: .milliseconds(50))
        center.update([try alone("active")])
        try await Task.sleep(for: .milliseconds(50))
        #expect(asked.count == 5)
        guard case .elsewhere = center.phase else { Issue.record("\(center.phase)"); return }
    }

    /// What goes on on another card must not hide the assistant's call on this one.
    @Test(arguments: ["ours", "somebody else's", "the assistant's"], [true, false])
    func assistantsCallIsOursWhateverElseGoesOn(other: String, answered: Bool) async throws {
        defer { server.close() }
        let center = center
        center.answerRetries = []
        center.askAgain = .milliseconds(5)
        func third(_ state: String) throws -> Card {
            try cardWithCalls([leg(state, record: 3)], id: "sim3", ai: other == "the assistant's", aiRecord: 3)
        }
        if other == "ours" {
            center.update([try cardWithCalls([leg("incoming", record: 3)], id: "sim3")])
            server.reply()
            await center.answer()
        }
        center.update([try third("active")])
        center.update([try third("active"),
                       try cardWithCalls([leg("active", record: 1), leg("waiting", record: 2)], ai: true, aiRecord: 1)])
        if other == "ours" { server.reply() } // put on hold for the answer
        if answered { server.reply() } else { server.reply(422, #"{"error":"网络没有及时回应，请重试"}"#) }
        if other == "ours", !answered { server.reply() } // and resumed
        await center.beginAnswerWaiting(holdCurrent: true)?.value
        if answered {
            center.update([try third(other == "ours" ? "held" : "active"),
                           try cardWithCalls([leg("held", record: 1), leg("active", record: 2)])])
            #expect(asked.isEmpty)
        } else {
            server.reply(200, #"{"state":"placed"}"#)
            center.update([try third("active"), try alone("active")])
            try await waitUntil { asked == ["call-1"] }
        }
        // Only the call the assistant had is left, and the line has resumed it.
        try await waitUntil {
            if let status = try? alone("active") { center.update([status]) }
            guard case let .active(_, call) = center.phase else { return false }
            return call.generation == "call-1"
        }
        server.reply()
        #expect(await center.endCall().value)
        #expect(states.last == "owned")
    }

    /// The assistant has answered and its sound does not open, so no status
    /// names it. The gateway still gives us its call.
    @Test(arguments: [true, false]) func unheardAssistantsCallIsOurs(answered: Bool) async throws {
        defer { server.close() }
        let center = center
        center.answerRetries = []
        center.askAgain = .milliseconds(5)
        center.update([try cardWithCalls([leg("active", record: 1), leg("waiting", record: 2)])])
        if answered { server.reply() } else { server.reply(422, #"{"error":"网络没有及时回应，请重试"}"#) }
        server.reply(200, #"{"state":"placed"}"#)
        await center.beginAnswerWaiting(holdCurrent: true)?.value
        center.update([try answered ? cardWithCalls([leg("held", record: 1), leg("active", record: 2)]) : alone("held")])
        try await waitUntil { asked == ["call-1"] }
        if answered { try await waitUntil { center.heldCall?.call.generation == "call-1" } }
        #expect((center.notice == nil) == answered)
        center.update([try alone("active")])
        try await waitUntil { if case .active = center.phase { true } else { false } }
        server.reply()
        #expect(await center.endCall().value)
        #expect(states.last == "owned")
    }

    /// Our own call on another card is hung up. The assistant's caller on this
    /// one has nothing to do with that.
    @Test(arguments: [true, false]) func hangingUpOnAnotherCardKeepsTheAssistantsCaller(first: Bool) async throws {
        defer { server.close() }
        let center = center
        center.answerRetries = []
        func third(_ state: String) throws -> Card { try cardWithCalls([leg(state, record: 3)], id: "sim3") }
        center.update([try third("incoming")])
        server.reply()
        await center.answer()
        center.update([try third("active"),
                       try cardWithCalls([leg("active", record: 1), leg("waiting", record: 2)], ai: true, aiRecord: 1)])
        server.reply(); server.reply()
        let end = first ? center.endCall() : nil
        await center.beginAnswerWaiting(holdCurrent: first)?.value
        _ = await end?.value
        #expect(server.requests.filter { $0.url?.path.hasSuffix("/hangup") == true }.map { $0.url?.path } == ["/api/devices/sim3/call/hangup"])
        let answer = try #require(server.requests.last { $0.url?.path == "/api/devices/sim/call/answer" })
        #expect(try callRequestBody(answer) == ["hold": true])
        center.update([try cardWithCalls([leg("held", record: 1), leg("active", record: 2)])])
        #expect(center.heldCall?.call.generation == "call-1")
    }

    /// The first call is over before the answer to the second one goes out,
    /// whether the status or only the gateway knows it.
    @Test(arguments: [true, false], [true, false])
    func secondCallIsAnsweredAfterTheFirstOneEnded(hold: Bool, known: Bool) async throws {
        defer { server.close() }
        let center = center
        try await ringingSecond(center)
        let before = server.requests.count
        var go: CheckedContinuation<Void, Never>?
        let tap = try #require(center.beginAnswerWaiting(holdCurrent: hold) { await withCheckedContinuation { go = $0 } })
        try await waitUntil { go != nil }
        if known { center.update([try second("incoming")]) }
        else { server.reply(422, #"{"error":"通话已变化，请刷新后重试"}"#) }
        server.reply()
        go?.resume()
        await tap.value
        #expect(paths.dropFirst(before) == (known ? [] : [hold ? "sim1/call/hold" : "sim1/call/hangup"]) + ["sim2/call/answer"])
        center.update([try second("active")])
        guard case let .active(_, call) = center.phase else { Issue.record("\(center.phase)"); return }
        #expect(call.generation == "call-2")
        #expect(center.notice == nil)
        #expect(center.heldCall == nil)
    }

    /// The same when the owner has ended it: End and the answer cross.
    @Test(arguments: [true, false]) func secondCallIsAnsweredAfterEndingTheFirst(hold: Bool) async throws {
        defer { server.close() }
        let center = center
        try await ringingSecond(center)
        let before = server.requests.count
        server.reply()
        let end = center.endCall()
        var go: CheckedContinuation<Void, Never>?
        let tap = try #require(center.beginAnswerWaiting(holdCurrent: hold) { await withCheckedContinuation { go = $0 } })
        _ = await end.value
        try await waitUntil { go != nil }
        center.update([try second("incoming")])
        server.reply()
        go?.resume()
        await tap.value
        #expect(paths.dropFirst(before) == ["sim1/call/hangup", "sim2/call/answer"])
        center.update([try second("active")])
        guard case .active = center.phase else { Issue.record("\(center.phase)"); return }
    }

    /// Another answer is tried while the gateway is still asked about the first
    /// one. What it says of the first counts for nothing then.
    @Test(arguments: ["ended", "placed"]) func anotherTryIsAskedAboutAfresh(late: String) async throws {
        defer { server.close() }
        let center = center
        center.answerRetries = []
        center.askAgain = .milliseconds(5)
        let ringing = try cardWithCalls([leg("active", record: 1), leg("waiting", record: 2)])
        center.update([ringing])
        server.reply(422, #"{"error":"网络没有及时回应，请重试"}"#)
        for _ in 0..<4 { server.reply(200, #"{"state":"ended"}"#) }
        let fifth = server.exchange()
        await center.beginAnswerWaiting(holdCurrent: true)?.value
        center.update([ringing])
        try await waitUntil { asked.count == 5 }
        let answer = server.exchange()
        let tap = try #require(center.beginAnswerWaiting(holdCurrent: true))
        try await waitUntil { paths.last == "sim/call/answer" }
        finishReply(fifth, #"{"state":"\#(late)"}"#)
        try await Task.sleep(for: .milliseconds(50))
        #expect(center.notice == nil)
        finishReply(answer, "{}")
        await tap.value
        server.reply(200, #"{"state":"placed"}"#)
        center.update([try cardWithCalls([leg("held", record: 1), leg("active", record: 2)])])
        try await waitUntil { center.heldCall?.call.generation == "call-1" }
        #expect(asked.count == 6)
        #expect(center.notice == nil)
    }

    /// The answer waits for something else while the first call becomes ours.
    @Test func handoverIsNotAnnouncedWhileAnotherCallIsAnswered() async throws {
        defer { server.close() }
        let center = center
        try waitingOverAssistant(center)
        server.reply(422, #"{"error":"网络没有及时回应，请重试"}"#)
        await center.beginAnswerWaiting(holdCurrent: true)?.value
        let ask = server.exchange()
        center.update([try cardWithCalls([leg("active", record: 1), leg("waiting", record: 2)])])
        try await waitUntil { asked == ["call-1"] }
        var go: CheckedContinuation<Void, Never>?
        let tap = try #require(center.beginAnswerWaiting(holdCurrent: true) { await withCheckedContinuation { go = $0 } })
        try await waitUntil { go != nil }
        finishReply(ask, #"{"state":"placed"}"#)
        try await Task.sleep(for: .milliseconds(50))
        #expect(center.notice == nil)
        server.reply()
        go?.resume()
        await tap.value
        center.update([try cardWithCalls([leg("held", record: 1), leg("active", record: 2)])])
        #expect(center.heldCall?.call.generation == "call-1")
        #expect(center.notice == nil)
    }

    @Test func somebodyElsesCallDoesNotEndTheWaitForTheAssistants() async throws {
        defer { server.close() }
        let center = center
        func other(_ a: String, _ b: String) throws -> Card {
            try cardWithCalls([leg(a, record: 3), leg(b, record: 4)], id: "sim3")
        }
        try waitingOverAssistant(center)
        server.reply(422, #"{"error":"网络没有及时回应，请重试"}"#)
        await center.beginAnswerWaiting(holdCurrent: true)?.value
        center.update([try cardWithCalls([leg("active", record: 1)], ai: true, aiRecord: 1), try other("active", "waiting")])
        server.reply()
        server.reply(200, #"{"state":"placed"}"#)
        await center.beginAnswerWaiting(holdCurrent: true)?.value
        #expect(paths.last == "sim3/call/answer")
        center.update([try alone("held"), try other("held", "active")])
        try await waitUntil { center.heldCall?.call.generation == "call-1" }
        #expect(asked == ["call-1"])
    }

    /// The first answer got through and took the assistant off, its reply was lost.
    @Test func assistantsCallIsOursAfterALostReply() async throws {
        defer { server.close() }
        let center = center
        try waitingOverAssistant(center)
        server.fail(.networkConnectionLost)
        await center.beginAnswerWaiting(holdCurrent: true)?.value
        server.reply()
        let both = try cardWithCalls([leg("held", record: 1), leg("active", record: 2)])
        center.update([both])
        try await waitUntil { if case .active = center.phase { true } else { false } }
        center.update([both])
        #expect(center.heldCall?.call.generation == "call-1")
        #expect(asked.isEmpty)
    }

    /// In the background only this keeps the status coming.
    @Test func handoverIsWaitedForButNotForever() async throws {
        defer { server.close() }
        let center = center
        center.handoverWait = .milliseconds(100)
        try waitingOverAssistant(center)
        #expect(!center.awaitsHandover)
        server.reply(422, #"{"error":"网络没有及时回应，请重试"}"#)
        await center.beginAnswerWaiting(holdCurrent: true)?.value
        guard case .assistant = center.phase else { Issue.record("\(center.phase)"); return }
        #expect(center.awaitsHandover)
        try await waitUntil { !center.awaitsHandover }
        // They ring again, and answering fails once more.
        server.reply(422, #"{"error":"网络没有及时回应，请重试"}"#)
        await center.beginAnswerWaiting(holdCurrent: true)?.value
        #expect(center.awaitsHandover)
        try await waitUntil { !center.awaitsHandover }
        // In the foreground it is still not too late.
        server.reply(200, #"{"state":"placed"}"#)
        center.update([try alone("held")])
        try await waitUntil { if case .active = center.phase { true } else { false } }
        #expect(!center.awaitsHandover)
    }

    @Test func handoverEndsTheWait() async throws {
        defer { server.close() }
        let center = center
        try waitingOverAssistant(center)
        server.reply(422, #"{"error":"网络没有及时回应，请重试"}"#)
        await center.beginAnswerWaiting(holdCurrent: true)?.value
        #expect(center.awaitsHandover)
        server.reply(200, #"{"state":"placed"}"#)
        center.update([try alone("active")])
        try await waitUntil { !center.awaitsHandover }
        guard case .active = center.phase else { Issue.record("\(center.phase)"); return }
    }

    @Test func swapIsNotUndoneByAnOldHold() async throws {
        defer { server.close() }
        let center = center
        center.answerRetries = []
        func third(_ state: String) throws -> Card { try cardWithCalls([leg(state, record: 3)], id: "sim3") }
        center.update([try third("incoming")])
        server.reply()
        await center.answer()
        center.update([try third("active"), try first("incoming")])
        server.reply(); server.reply()
        await center.beginAnswerWaiting(holdCurrent: true)?.value
        center.update([try third("held"), try first("active"), try second("incoming")])
        server.fail(.cannotConnectToHost) // call 1 stays as it is
        await center.beginAnswerWaiting(holdCurrent: true)?.value
        center.update([try third("held"), try first("active")])
        let before = server.requests.count
        server.reply()
        let resume = server.exchange()
        let swap = center.swapCalls()
        try await waitUntil { server.requests.count == before + 2 }
        // The status between the two halves of the swap.
        center.update([try third("held"), try first("held")])
        finishReply(resume, "{}")
        #expect(await swap.value)
        try await Task.sleep(for: .milliseconds(50))
        #expect(server.requests.count == before + 2)
    }

    // MARK: Taps and End while a call is being answered

    @Test func secondTapDoesNotEndTheCallBeingAnswered() async throws {
        defer { server.close() }
        let center = center
        server.reply()
        await center.dial("13900000002", cardID: "sim1")
        let operation = try #require(server.requests.first?.value(forHTTPHeaderField: "X-Call-Operation"))
        let dial = try cardWithCalls([dialed("alerting", record: 1, operation: operation)], id: "sim1")
        center.update([dial, try second("incoming")])
        server.reply()
        let answer = server.exchange()
        let tap = try #require(center.beginAnswerWaiting(holdCurrent: false))
        #expect(center.phase == .connecting(cardID: "sim2", number: "13900000002"))
        #expect(center.waitingCall == nil && center.otherRinging == nil)
        #expect(center.beginAnswerWaiting(holdCurrent: false) == nil)
        try await waitUntil { paths.last == "sim2/call/answer" }
        #expect(center.beginAnswerWaiting(holdCurrent: false) == nil)
        // The system may end the dialed call once more. The focus is still on it.
        server.reply(422, #"{"error":"通话已变化，请刷新后重试"}"#)
        #expect(await !center.endCall(cardID: "sim1", generation: "call-1").value)
        finishReply(answer, "{}")
        await tap.value
        #expect(paths == ["sim1/call/dial", "sim1/call/hangup", "sim2/call/answer", "sim1/call/hangup"])
        let active = try second("active")
        center.update([active])
        #expect(center.phase == .active(cardID: "sim2", call: active.calls[0]))
    }

    @Test func dialThatCouldNotBeEndedStaysOnScreen() async throws {
        defer { server.close() }
        let center = center
        server.reply()
        await center.dial("13900000002", cardID: "sim1")
        let operation = try #require(server.requests.first?.value(forHTTPHeaderField: "X-Call-Operation"))
        let dial = try cardWithCalls([dialed("alerting", record: 1, operation: operation)], id: "sim1")
        center.update([dial, try second("incoming")])
        let hangup = server.exchange()
        let tap = try #require(center.beginAnswerWaiting(holdCurrent: false))
        try await waitUntil { paths.last == "sim1/call/hangup" }
        center.update([dial, try second("incoming")])
        reject(hangup, "模组忙，请稍后重试")
        await tap.value
        #expect(center.notice == "上一通没能挂断，请重试")
        #expect(center.phase == .connecting(cardID: "sim1", number: "13900000002"))
        #expect(center.waitingCall?.cardID == "sim2")
        server.reply()
        #expect(await center.endCall().value)
        #expect(paths.last == "sim1/call/hangup")
        #expect(server.requests.last?.value(forHTTPHeaderField: "X-Call-Generation") == "call-1")
    }

    @Test(arguments: [true, false]) func endBeforeTheAnswerIsSentDeclines(system: Bool) async throws {
        defer { server.close() }
        let center = center
        center.update([try second("incoming")])
        // The microphone question, say, stays open longer than the End takes.
        var ready: CheckedContinuation<Void, Never>?
        let answer = try #require(center.beginAnswer { await withCheckedContinuation { ready = $0 } })
        try await waitUntil { ready != nil }
        server.reply()
        #expect(await (system ? center.endCall(cardID: "sim2", generation: "call-2") : center.endCall()).value)
        ready?.resume()
        await answer.value
        #expect(paths == ["sim2/call/hangup"])
        #expect(states == ["ringing"])
        #expect(server.requests.last?.value(forHTTPHeaderField: "X-Call-Generation") == "call-2")
        // Not a second ring before the line has let go of it.
        center.update([try second("incoming")])
        #expect(center.phase == .connecting(cardID: "sim2", number: "13900000002"))
        center.update([])
        #expect(center.phase == .ended("通话结束"))
        #expect(server.requests.count == 1)
    }

    @Test func endWhileTheGatewayHoldsTheAnswerBackDeclines() async throws {
        defer { server.close() }
        let center = center
        center.update([try second("incoming")])
        server.exchange()
        let answer = try #require(center.beginAnswer())
        try await waitUntil { paths.last == "sim2/call/answer" }
        server.reply(422, #"{"error":"通话已变化，请刷新后重试"}"#)
        server.reply()
        #expect(await center.endCall().value)
        await answer.value
        #expect(paths == ["sim2/call/answer", "sim2/call/hangup", "sim2/call/hangup"])
        #expect(states == ["ringing", "owned", "ringing"])
        #expect(center.notice == nil)
        center.update([])
        #expect(center.phase == .ended("通话结束"))
    }

    @Test func refusedEndGivesTheRingingCallBack() async throws {
        defer { server.close() }
        let center = center
        let ringing = try second("incoming")
        center.update([ringing])
        server.exchange()
        let answer = try #require(center.beginAnswer())
        try await waitUntil { paths.last == "sim2/call/answer" }
        server.reply(422, #"{"error":"通话已变化，请刷新后重试"}"#)
        server.reply(422, #"{"error":"模组忙，请稍后重试"}"#)
        #expect(await !center.endCall().value)
        await answer.value
        #expect(center.phase == .ringing(cardID: "sim2", call: ringing.calls[0], aiAt: nil, silent: false))
        #expect(center.notice == "卡正忙，请稍后重试")
        server.reply()
        await center.beginAnswer()?.value
        #expect(paths.last == "sim2/call/answer")
    }

    @Test(arguments: [true, false]) func endDoesNotDeclineACallAnsweredElsewhere(sent: Bool) async throws {
        defer { server.close() }
        let center = center
        center.update([try second("incoming")])
        let start = SystemCallStart(timeout: .seconds(60))
        if sent {
            start.refuse()
            server.exchange()
        }
        let answer = try #require(center.beginAnswer { try await center.prepareAudio(using: start) })
        try await waitUntil { sent ? paths.last == "sim2/call/answer" : start.isWaiting }
        let taken = try second("active")
        center.update([taken])
        if sent { server.reply(422, #"{"error":"通话已变化，请刷新后重试"}"#) }
        #expect(await center.endCall().value == !sent)
        await answer.value
        #expect(states == (sent ? ["ringing", "owned"] : []))
        #expect(center.phase == .elsewhere(cardID: "sim2", call: taken.calls[0]))
    }

    @Test func endThatGotLostIsSentAgainAndNothingIsAnswered() async throws {
        defer { server.close() }
        let center = center
        center.answerRetries = []
        center.update([try second("incoming")])
        server.fail(.networkConnectionLost)
        await center.answer()
        #expect(center.answering)
        server.fail(.cannotConnectToHost)
        #expect(await !center.endCall().value)
        #expect(center.notice == "连不上家里")
        server.reply()
        center.update([try second("active")])
        try await waitUntil { server.requests.count == 3 }
        #expect(paths == ["sim2/call/answer", "sim2/call/hangup", "sim2/call/hangup"])
        #expect(states == ["ringing", "owned", "owned"])
        center.update([])
        #expect(center.phase == .ended("通话结束"))
        #expect(!audio.events.contains(.start("sim2", mic: true)))
    }

    @Test func endIsNotTriedForEver() async throws {
        defer { server.close() }
        let center = center
        center.answerRetries = []
        center.update([try second("incoming")])
        server.fail(.networkConnectionLost)
        await center.answer()
        // Asked for as often as allowed. End starts to count again.
        let active = try second("active")
        for ask in 1...2 {
            server.fail(.timedOut)
            center.update([active])
            try await waitUntil { server.requests.count == 1 + ask && center.notice != nil }
        }
        server.exchange()
        center.update([active])
        try await waitUntil { server.requests.count == 4 }
        server.fail(.cannotConnectToHost)
        #expect(await !center.endCall().value)
        for end in 1...3 {
            #expect(center.phase == .connecting(cardID: "sim2", number: "13900000002"))
            server.fail(.cannotConnectToHost)
            center.update([active])
            try await waitUntil { server.requests.count == 5 + end && center.notice != nil }
        }
        for _ in 0..<2 { center.update([active]) }
        #expect(center.phase == .elsewhere(cardID: "sim2", call: active.calls[0]))
        try await Task.sleep(for: .milliseconds(30))
        #expect(paths.count { $0 == "sim2/call/answer" } == 4)
        #expect(paths.count { $0 == "sim2/call/hangup" } == 4)
    }

    // MARK: An answer whose reply never came

    @Test(arguments: [true, false]) func answerIsAskedAgainOnceHomeIsBack(ours: Bool) async throws {
        defer { server.close() }
        let center = center
        try await ringingSecond(center)
        server.reply()
        server.fail(.networkConnectionLost)
        server.fail(.cannotConnectToHost)
        server.fail(.cannotConnectToHost)
        await center.beginAnswerWaiting(holdCurrent: true)?.value
        #expect(center.phase == .connecting(cardID: "sim2", number: "13900000002"))
        #expect(center.notice == "正在确认有没有接上…")
        #expect(resumes == 0)
        #expect(paths.count == 5)
        let answer = server.exchange()
        audio.events = []
        let active = try second("active")
        center.update([try first("held"), active])
        // Connected, but the status does not say to whom.
        #expect(center.phase == .connecting(cardID: "sim2", number: "13900000002"))
        try await waitUntil { paths.count == 6 }
        center.update([try first("held"), active])
        #expect(paths.last == "sim2/call/answer")
        #expect(states.last == "ringing")
        if ours {
            finishReply(answer, "{}")
            try await waitUntil { audio.events == [.start("sim2", mic: true)] }
            #expect(center.phase == .active(cardID: "sim2", call: active.calls[0]))
            #expect(center.heldCall?.cardID == "sim1")
            #expect(center.notice == nil)
            server.reply()
            #expect(await center.endCall().value)
            #expect(paths.last == "sim2/call/hangup")
            #expect(resumes == 0)
        } else {
            server.reply()
            reject(answer, "没有正在响铃的来电")
            try await waitUntil { center.notice == "来电已结束，或已在别处接听" }
            let back = try first("active")
            center.update([back, active])
            #expect(center.phase == .active(cardID: "sim1", call: back.calls[0]))
            try await waitUntil { audio.events == [.start("sim1", mic: true)] }
            #expect(resumes == 1)
        }
        #expect(paths.count == 7)
    }

    @Test func answerIsNotAskedForEver() async throws {
        defer { server.close() }
        let center = center
        center.answerRetries = []
        center.update([try second("incoming")])
        server.fail(.networkConnectionLost)
        await center.answer()
        let active = try second("active")
        for ask in 1...3 {
            #expect(center.phase == .connecting(cardID: "sim2", number: "13900000002"))
            server.fail(.timedOut)
            center.update([active])
            try await waitUntil { server.requests.count == 1 + ask && center.notice != nil }
        }
        #expect(center.notice == "家里没回应，不知道有没有成功")
        for _ in 0..<2 { center.update([active]) }
        #expect(center.phase == .elsewhere(cardID: "sim2", call: active.calls[0]))
        try await Task.sleep(for: .milliseconds(30))
        #expect(server.requests.count == 4)
    }

    @Test func unconfirmedAnswerCanBeEnded() async throws {
        defer { server.close() }
        let center = center
        center.answerRetries = []
        center.update([try second("incoming")])
        server.fail(.networkConnectionLost)
        await center.answer()
        let ask = server.exchange()
        center.update([try second("active")])
        try await waitUntil { server.requests.count == 2 }
        server.reply()
        #expect(await center.endCall().value)
        ask.finish()
        #expect(paths == ["sim2/call/answer", "sim2/call/answer", "sim2/call/hangup"])
        #expect(states.last == "owned")
        center.update([try second("active")])
        #expect(center.phase == .connecting(cardID: "sim2", number: "13900000002"))
        center.update([])
        #expect(center.phase == .ended("通话结束"))
        #expect(server.requests.count == 3)
        #expect(audio.events.allSatisfy { $0 == .stop })
    }

    /// The class 0 SMS that came with a call are read with it; most calls have none.
    @Test func textWithCall() throws {
        let texted: Card = try API.decode(Data("""
        {"id":"sim","calls":[{"id":1,"recordId":31,"state":"incoming","incoming":true,"number":"13900000002",
         "flash":[{"text":"快递到楼下了"},{"text":"稍后来电","from":"10690000","name":"快递"}]}]}
        """.utf8))
        let flash = texted.calls[0].flash
        #expect(flash.map(\.text) == ["快递到楼下了", "稍后来电"])
        #expect(flash.map(\.from) == [nil, "10690000"])
        #expect(flash[1].name == "快递")
        #expect(try card("incoming").calls[0].flash.isEmpty)
    }
}
