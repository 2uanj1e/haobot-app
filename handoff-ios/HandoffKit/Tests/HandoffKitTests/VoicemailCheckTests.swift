import Foundation
@testable import HandoffKit
import Testing

@Test func voicemailWindowStartsAtAnswerWhateverTheClocksSay() {
    let now = Date(), instant = ContinuousClock.now
    func left(_ age: Double) -> Duration? {
        VoicemailCheck.deadline(answered: now.addingTimeInterval(-age), now: now, instant: instant).map { instant.duration(to: $0) }
    }
    #expect(VoicemailCheck.deadline(answered: nil, now: now) == nil)
    #expect(left(0) == .seconds(20))
    #expect(left(15) == .seconds(5))
    #expect(left(20) == nil)
    #expect(left(500) == nil)
    // Answered in the future: this phone's clock is slow.
    #expect(left(-0.25) == .seconds(20))
    #expect(left(-3600) == .seconds(20))
}

@MainActor @Test func oneMailboxDecisionPerAnsweredCall() async throws {
    let mail = "您的来电已转接至语音信箱，请在提示音后留言。"
    let waiting = "当前所有坐席均忙，请稍候。"
    for (words, age, expected) in [
        ([mail, mail], 0, [VoicemailIntent.Decision.retry]),
        (["您拨打的电话暂时无人接听。", mail], 0, [.retry]),
        (["喂，您好，请问您找谁？", mail], 0, [.protect]),
        ([waiting, mail], 0, [.protect]),
        (["业务咨询请按一。", mail], 0, [.protect]),
        ([mail], 24, [])
    ] {
        let monitor = QueueSuggestion()
        var decisions: [VoicemailIntent.Decision] = []
        let check = VoicemailCheck(deadline: .now + VoicemailCheck.window - .seconds(age),
                                   locale: Locale(identifier: "zh-CN")) { decisions.append($0) }
        let completion = AsyncStream.makeStream(of: Bool.self)
        monitor.start(generation: "test", voicemail: check, transcribe: { _, emit in
            for line in words { await emit(line) }
            completion.continuation.yield(true)
        }, classify: { $0 == waiting })
        for await _ in completion.stream { break }
        #expect(decisions == expected)
        if words.first == waiting { #expect(monitor.shownFor == "test") }
        monitor.stop()
    }
}

@MainActor @Test func discardedSpeechCannotRetryReplacementCall() async throws {
    let monitor = QueueSuggestion()
    var decisions: [VoicemailIntent.Decision] = []
    let check = VoicemailCheck(deadline: .now + VoicemailCheck.window, locale: Locale(identifier: "zh-CN")) { decisions.append($0) }
    let started = AsyncStream.makeStream(of: Bool.self)
    let finished = AsyncStream.makeStream(of: Bool.self)
    monitor.start(generation: "old", voicemail: check, transcribe: { _, emit in
        started.continuation.yield(true)
        try? await Task.sleep(for: .seconds(3))
        await emit("您的来电已转接至语音信箱。")
        finished.continuation.yield(true)
    }, classify: { _ in false })
    for await _ in started.stream { break }
    monitor.stop()
    for await _ in finished.stream { break }
    #expect(decisions.isEmpty)
}
