import Foundation
import HandoffKit
import Testing

@MainActor private final class RetryAudio: CallAudio {
    var starts: [Bool] = []
    func prepareAppCall() throws {}
    func start(cardID: String, mic: Bool) async throws { starts.append(mic) }
    func startMuted(cardID: String) async throws { starts.append(false) }
    func setMic(_ on: Bool) {}
    func stop() {}
}

@MainActor struct ContinueRedialTests {
    private let server = StubServer()
    private let audio = RetryAudio()

    private func card(_ state: String = "active", operation: String? = nil, generation: String = "old",
                      number: String = "12368", queued: Bool = false, card: String = "sim") throws -> Card {
        var call: [String: Any] = [
            "generation": generation, "id": 4, "recordId": 9, "incoming": state == "incoming",
            "state": state, "number": number, "answeredAt": "2026-12-25T10:01:00Z",
            "redial": ["attempt": 4]
        ]
        call["operation"] = operation
        if queued { call["queue"] = ["state": "waiting", "presses": 0] }
        let fields: [String: Any] = ["id": card, "calls": state == "empty" ? [] : [call]]
        return try API.decode(JSONSerialization.data(withJSONObject: fields))
    }

    private func connected(redial: Bool = true) async throws -> (CallCenter, String) {
        let c = CallCenter(api: server.api, audio: audio, rules: { nil })
        server.reply()
        await c.beginDial("12368", cardID: "sim", redial: redial)?.value
        let operation = try #require(server.requests.first?.value(forHTTPHeaderField: "X-Call-Operation"))
        c.update([try card(operation: operation)])
        return (c, operation)
    }

    @Test(arguments: [true, false])
    func continuesOnlyAfterEndAndFreshEmptyStatus(statusFirst: Bool) async throws {
        defer { server.close() }
        let (c, operation) = try await connected()
        c.setMuted(true)
        #expect(c.allowsVoicemailDetection(cardID: "sim", generation: "old"))
        #expect(!c.canContinueRedial(cardID: "other", generation: "old"))
        #expect(!c.canContinueRedial(cardID: "sim", generation: "new"))

        let end = server.exchange()
        server.reply()
        let task = Task {
            await c.continueRedial(cardID: "sim", generation: "old", ready: { true }) { number, card in
                #expect(number == "12368")
                #expect(card == "sim")
                _ = c.beginDial(number, cardID: card, redial: true)
            }
        }
        try await waitUntil { server.requests.count == 2 }
        let hangup = server.requests[1]
        #expect(hangup.url?.lastPathComponent == "hangup")
        #expect(hangup.value(forHTTPHeaderField: "X-Call-Generation") == "old")
        #expect(hangup.value(forHTTPHeaderField: "X-Call-State") == "owned")
        #expect(c.continuingRedial)
        #expect(c.continuedRedial?.cardID == "sim" && c.continuedRedial?.number == "12368")
        #expect(!c.canContinueRedial(cardID: "sim", generation: "old"))
        #expect(await !c.continueRedial(cardID: "sim", generation: "old", ready: { true }) { _, _ in
            Issue.record("second restart raced the first")
        })
        if statusFirst { c.update([try card("empty")]) }
        else { finishReply(end, #"{"ok":true}"#) }
        try await Task.sleep(for: .milliseconds(80))
        #expect(server.requests.count == 2)
        if statusFirst { finishReply(end, #"{"ok":true}"#) }
        else { c.update([try card("empty")]) }
        #expect(await task.value)
        #expect(!c.continuingRedial)
        #expect(c.continuedRedial == nil)
        try await waitUntil { audio.starts.count == 2 }
        #expect(c.muted && c.requestedMute)
        #expect(c.displayedRedialAttempt(1) == 5)
        #expect(audio.starts == [true, false])
        let newRequest = try #require(server.requests.last)
        #expect(newRequest.url?.path == "/api/devices/sim/call/redial")
        let next = try #require(newRequest.value(forHTTPHeaderField: "X-Call-Operation"))
        #expect(next != operation)
        #expect(newRequest.value(forHTTPHeaderField: "X-Call-Generation") == nil)
        c.update([try card(operation: next, generation: "new")])
        #expect(c.allowsVoicemailDetection(cardID: "sim", generation: "new"))
        #expect(!c.canContinueRedial(cardID: "sim", generation: "old"))
        #expect(await !c.endCall(cardID: "sim", generation: "old").value)
        #expect(server.requests.count == 3)
        c.update([try card("empty")])
        server.reply()
        await c.beginDial("12368", cardID: "sim", redial: true)?.value
        #expect(c.displayedRedialAttempt(1) == 1)
        c.update([try card(operation: server.requests.last?.value(forHTTPHeaderField: "X-Call-Operation"), generation: "independent")])
    }

    @Test(arguments: ["red", "callkit", "provider", "cancel", "cancelTask", "offline", "interrupted", "changed", "missing", "failed"])
    func cancellationWins(_ reason: String) async throws {
        defer { server.close() }
        let (c, operation) = try await connected()
        var ready = true
        let end = server.exchange()
        let task = Task {
            await c.continueRedial(cardID: "sim", generation: "old", ready: { ready }) { _, _ in
                Issue.record("restarted after \(reason)")
            }
        }
        try await waitUntil { server.requests.count == 2 }
        switch reason {
        case "red": _ = c.endCall()
        case "callkit":
            _ = c.endCall(cardID: "sim", generation: "old")
        case "provider": _ = await c.providerReset(UUID())
        case "cancel": c.cancelContinuedRedial()
        case "cancelTask": task.cancel()
        case "offline": ready = false
        case "interrupted":
            c.update([try card(operation: operation), try card("incoming", generation: "next", card: "other")])
        case "changed":
            c.update([try card(operation: operation, generation: "replacement")])
        case "missing": c.update([])
        default: break
        }
        c.update([try card("empty")])
        if reason == "failed" {
            end.yield(.failure(.networkConnectionLost))
            end.finish()
        } else {
            finishReply(end, #"{"ok":true}"#)
        }
        #expect(await !task.value)
        #expect(!c.continuingRedial)
        #expect(server.requests.filter { $0.url?.lastPathComponent == "redial" }.count == 1)
    }

    @Test(arguments: ["owner", "digit", "hold", "queue", "other", "held", "declinedQueue"])
    func protectsAutoDetectionButAllowsExplicitRetry(_ reason: String) async throws {
        defer { server.close() }
        let (c, op) = try await connected()
        let active = try card(operation: op)
        switch reason {
        case "owner": c.protectFromVoicemail(generation: "old")
        case "digit":
            server.reply()
            #expect(await c.dtmf("1"))
        case "hold":
            server.reply()
            #expect(await c.setHeld(true).value)
        case "queue": c.update([try card(operation: op, queued: true)])
        case "other": c.update([active, try card("incoming", generation: "waiting", card: "other")])
        case "held": c.update([try card("held", operation: op)])
        default:
            server.reply(422)
            #expect(await !c.setQueue(true, cardID: "sim", generation: "old"))
        }
        c.update([active])
        #expect(!c.allowsVoicemailDetection(cardID: "sim", generation: "old"))
        #expect(c.canContinueRedial(cardID: "sim", generation: "old"))
    }

    // The hangup may take longer than the wait for an empty line that follows.
    @Test func slowHangupStillRestarts() async throws {
        defer { server.close() }
        let (c, _) = try await connected()
        let end = server.exchange()
        server.reply()
        let task = Task {
            await c.continueRedial(cardID: "sim", generation: "old", ready: { true }) { number, card in
                _ = c.beginDial(number, cardID: card, redial: true)
            }
        }
        try await waitUntil { server.requests.count == 2 }
        try await Task.sleep(for: .milliseconds(8300))
        c.update([try card("empty")])
        finishReply(end, #"{"ok":true}"#)
        #expect(await task.value)
    }

    @Test func lineThatNeverEmptiesIsReported() async throws {
        defer { server.close() }
        let (c, _) = try await connected()
        server.reply()
        let ok = await c.continueRedial(cardID: "sim", generation: "old", ready: { true }) { _, _ in
            Issue.record("restarted on a line still in use")
        }
        #expect(!ok)
        #expect(c.notice == "电话已挂断，没能继续重拨")
        #expect(!c.continuingRedial)
    }

    @Test func mailboxWindowFollowsThisPhonesClock() async throws {
        defer { server.close() }
        let answered = try Date("2026-12-25T10:01:00Z", strategy: .iso8601)
        for (age, open) in [(-30.0, true), (-0.4, true), (0.4, true), (19, true), (30, false)] {
            let c = CallCenter(api: server.api, audio: audio, rules: { nil }, now: { answered.addingTimeInterval(age) })
            server.reply()
            await c.beginDial("12368", cardID: "sim", redial: true)?.value
            let op = server.requests.last?.value(forHTTPHeaderField: "X-Call-Operation")
            #expect(c.voicemailDeadline(generation: "old") == nil)
            c.update([try card(operation: op)])
            #expect((c.voicemailDeadline(generation: "old") != nil) == open, "\(age)")
            c.update([try card("empty")])
            #expect(c.voicemailDeadline(generation: "old") == nil)
        }
    }

    @Test func rejectsOrdinaryAndChangedNumbers() async throws {
        defer { server.close() }
        let (ordinary, _) = try await connected(redial: false)
        #expect(!ordinary.canContinueRedial(cardID: "sim", generation: "old"))
        let c = CallCenter(api: server.api, audio: audio, rules: { nil })
        server.reply()
        await c.beginDial("12368", cardID: "sim", redial: true)?.value
        let op = try #require(server.requests.last?.value(forHTTPHeaderField: "X-Call-Operation"))
        c.update([try card(operation: op, number: "12345")])
        #expect(!c.canContinueRedial(cardID: "sim", generation: "old"))
        c.update([try card(operation: "another")])
        #expect(!c.canContinueRedial(cardID: "sim", generation: "old"))
        c.update([try card(operation: op)])
        #expect(await !c.continueRedial(cardID: "sim", generation: "old", ready: { false }) { _, _ in
            Issue.record("offline")
        })
        #expect(server.requests.count == 2)
    }
}
