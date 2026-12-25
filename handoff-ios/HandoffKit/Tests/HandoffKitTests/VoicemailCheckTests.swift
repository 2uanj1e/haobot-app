import Foundation
@testable import HandoffKit
import Testing

@Test func voicemailWindowStartsAtAnswerAndNeverReopens() {
    let now = Date()
    #expect(!VoicemailCheck.withinWindow(nil, now: now))
    #expect(!VoicemailCheck.withinWindow(now.addingTimeInterval(1), now: now))
    #expect(VoicemailCheck.withinWindow(now, now: now))
    #expect(VoicemailCheck.withinWindow(now.addingTimeInterval(-19.9), now: now))
    #expect(!VoicemailCheck.withinWindow(now.addingTimeInterval(-20), now: now))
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
        let check = VoicemailCheck(answered: Date.now.addingTimeInterval(-Double(age)),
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
    let check = VoicemailCheck(answered: .now, locale: Locale(identifier: "zh-CN")) { decisions.append($0) }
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
