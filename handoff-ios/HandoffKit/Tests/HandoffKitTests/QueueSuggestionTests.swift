import Foundation
@testable import HandoffKit
import Testing

@Test func queueAudioMatchesOnlyOwnedActiveOutgoing() throws {
    func call(_ state: String = "active", incoming: Bool = false, queued: Bool = false) throws -> LiveCall {
        var fields: [String: Any] = ["id": 1, "recordId": 3, "state": state, "number": "12368",
                                     "incoming": incoming, "generation": "g", "operation": "o"]
        if queued { fields["queue"] = ["state": "waiting", "presses": 0] as [String: Any] }
        return try API.decode(JSONSerialization.data(withJSONObject: fields))
    }
    let owned = CallScope(generation: "g", operation: nil, state: "owned", stream: "test")
    let pending = CallScope(generation: nil, operation: "o", state: "owned", stream: "test")
    let replaced = CallScope(generation: "old", operation: "o", state: "owned", stream: "test")
    let assistant = CallScope(generation: "g", operation: nil, state: "assistant", stream: "test")
    let active = try call()
    #expect(owned.ownsQueueAudio(for: active))
    #expect(pending.ownsQueueAudio(for: active))
    #expect(!replaced.ownsQueueAudio(for: active))
    #expect(!assistant.ownsQueueAudio(for: active))
    for other in try [call("held"), call("dialing"), call("alerting"), call(incoming: true), call(queued: true)] {
        #expect(!owned.ownsQueueAudio(for: other))
    }
}

@MainActor @Test func localQueueOnlyShowsForLiveWaitingPrompt() async throws {
    let hints = QueueSuggestion()
    let speech: QueueSuggestion.Transcribe = { packets, emit in
        for await data in packets {
            await emit(String(decoding: data, as: UTF8.self))
        }
    }
    let classify: QueueSuggestion.Classify = { text in
        await QueueIntent.suggestsWaiting(text, locale: Locale(identifier: "zh-CN"))
    }
    let waiting = Data("当前所有坐席均忙，请耐心等候。".utf8)
    hints.receive(waiting)
    hints.start(generation: "a", transcribe: speech, classify: classify)
    hints.receive(Data("等我一下，马上就好了".utf8))
    try await Task.sleep(for: .milliseconds(40))
    #expect(hints.shownFor == nil)
    hints.receive(waiting)
    try await waitUntil { hints.shownFor == "a" }
    hints.dismiss("a")
    hints.start(generation: "a", transcribe: speech, classify: classify)
    hints.receive(waiting)
    try await Task.sleep(for: .milliseconds(40))
    #expect(hints.shownFor == nil)
    hints.start(generation: "b", lifetime: .milliseconds(100), transcribe: speech, classify: classify)
    hints.receive(waiting)
    try await waitUntil { hints.shownFor == "b" }
    try await waitUntil { hints.shownFor == nil }
    hints.stop()
}

@MainActor @Test func localQueueDropsResultsFromEndedOrReplacedCalls() async throws {
    let hints = QueueSuggestion()
    let slow = AsyncStream.makeStream(of: Bool.self)
    hints.start(generation: "old", transcribe: { _, emit in
        await emit("earlier call")
    }, classify: { _ in
        slow.continuation.yield(true)
        try? await Task.sleep(for: .seconds(5))
        return true
    })
    for await _ in slow.stream { break }
    hints.start(generation: "new", transcribe: { _, _ in
        throw CancellationError()
    }, classify: { _ in
        Issue.record("Classified without local speech")
        return true
    })
    try await Task.sleep(for: .milliseconds(50))
    #expect(hints.shownFor == nil)
    hints.stop()
}

@MainActor @Test func previousScreenCannotStopNewQueueHint() async throws {
    let hints = QueueSuggestion()
    let transcribe: QueueSuggestion.Transcribe = { packets, emit in
        for await _ in packets { await emit("已进入排队") }
    }
    let old = hints.start(generation: "outgoing", transcribe: transcribe, classify: { _ in true })
    let now = hints.start(generation: "outgoing", transcribe: transcribe, classify: { _ in true })
    hints.stop(ifCurrent: old)
    hints.stop(ifCurrent: nil)
    hints.receive(Data([42]))
    try await waitUntil { hints.shownFor == "outgoing" }
    hints.stop(ifCurrent: old)
    #expect(hints.shownFor == "outgoing")
    hints.stop(ifCurrent: now)
    #expect(hints.shownFor == nil)
}

@MainActor @Test func expiredHintRestsAndThenListensAgain() async throws {
    let hints = QueueSuggestion()
    let transcribe: QueueSuggestion.Transcribe = { packets, emit in
        for await _ in packets { await emit("当前所有坐席均忙") }
    }
    let packet = Data([42])
    let session = hints.start(generation: "a", lifetime: .milliseconds(60), rest: .milliseconds(300),
                              transcribe: transcribe, classify: { _ in true })
    hints.receive(packet)
    try await waitUntil { hints.shownFor == "a" }
    try await waitUntil { hints.shownFor == nil }
    hints.receive(packet)
    try await Task.sleep(for: .milliseconds(60))
    #expect(hints.shownFor == nil) // resting
    try await waitUntil { hints.receive(packet); return hints.shownFor == "a" }
    hints.dismiss("a")
    try await Task.sleep(for: .milliseconds(500))
    hints.receive(packet)
    try await Task.sleep(for: .milliseconds(40))
    #expect(hints.shownFor == nil) // the owner said no
    #expect(hints.start(generation: "a", transcribe: transcribe, classify: { _ in true }) == nil)
    #expect(session != nil)
}

@MainActor @Test func leavingDuringTheRestEndsIt() async throws {
    let hints = QueueSuggestion()
    let session = hints.start(generation: "a", lifetime: .milliseconds(30), rest: .milliseconds(100), transcribe: { packets, emit in
        for await _ in packets { await emit("当前所有坐席均忙") }
    }, classify: { _ in true })
    hints.receive(Data([42]))
    try await waitUntil { hints.shownFor == "a" }
    try await waitUntil { hints.shownFor == nil }
    hints.stop(ifCurrent: session)
    try await Task.sleep(for: .milliseconds(200))
    hints.receive(Data([42]))
    try await Task.sleep(for: .milliseconds(40))
    #expect(hints.shownFor == nil)
}

/// The announcement names its key just before the hint would go away.
@MainActor @Test func hintStaysForAKeyOfferedAtItsEnd() async throws {
    let hints = QueueSuggestion()
    hints.start(generation: "a", lifetime: .milliseconds(300), rest: .milliseconds(100), offerKey: true, transcribe: { packets, emit in
        for await _ in packets { await emit("当前所有坐席均忙") }
    }, classify: { _ in true })
    hints.receive(Data([42]))
    try await waitUntil { hints.shownFor == "a" }
    hints.offerFinal("如需继续等待，请按1。", for: "a")
    let offer = try #require(hints.keyOffer)
    try await Task.sleep(for: .milliseconds(600))
    #expect(hints.shownFor == "a")
    #expect(hints.consume(offer, for: "a"))
    // The hint has not become permanent.
    try await waitUntil { offer.isCurrent(for: "a") == false }
    try await waitUntil { hints.shownFor == nil }
    hints.stop()
}
