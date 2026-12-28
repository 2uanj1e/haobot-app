import Foundation
@testable import HandoffKit
import Testing

@Test func mailboxDoesNotActOnRingingBeepsOrNoise() {
    for rate in [8000, 16000, 48000] {
        let width = rate / 50
        var detector = MailboxAnnouncement()
        var random: UInt32 = 187
        var triggered = false
        for i in 0..<600 {
            let samples: [Float] = (0..<width).map { j in
                random = random &* 1664525 &+ 1013904223
                if i < 130 { return 0 }
                if i < 350 {
                    return i % 100 < 65 ? 0.35 * sin(Float(i * width + j) * 2 * .pi * 450 / Float(rate)) : 0
                }
                return Float(Int32(bitPattern: random)) / Float(Int32.max) * 0.15
            }
            if detector.consume(PCM.int16(samples)) { triggered = true }
        }
        #expect(!triggered)
    }
}

@MainActor @Test func unavailableSpeechKeepsOnlyTheShortLocalCheck() async throws {
    let hints = QueueSuggestion()
    let check = VoicemailCheck(deadline: .now + .milliseconds(700), locale: Locale(identifier: "zh-CN")) { _ in
        Issue.record("Silence must never trigger a redial")
    }
    hints.start(generation: "a", voicemail: check, transcribe: { _, _ in throw CancellationError() },
                classify: { _ in false })
    try await waitUntil { hints.detection == .matchingAudio }
    hints.receive(Data(repeating: 0, count: 640))
    try await waitUntil { hints.detection == nil }
    #expect(hints.shownFor == nil)
    hints.stop()
}

@MainActor @Test func protectedMailboxCannotBeRearmedByALateStatus() async throws {
    let hints = QueueSuggestion()
    var decisions = [VoicemailIntent.Decision]()
    let check = VoicemailCheck(deadline: .now + VoicemailCheck.window, locale: Locale(identifier: "zh-CN")) { decisions.append($0) }
    hints.start(generation: "a", voicemail: check, transcribe: { _, emit in
        await emit("请问您找谁？")
        await emit("通话移转至语音留言。")
    }, classify: { _ in false })
    try await waitUntil { !decisions.isEmpty }
    hints.speechAvailable(true, for: "a")
    #expect(hints.detection == nil)
    #expect(decisions == [.protect])
    hints.stop()
}

/// Optional private fixture for local verification. Never include actual
/// recorded calls in the package, build products, repository or logs.
@Test(.enabled(if: ProcessInfo.processInfo.environment["LOCAL_MESSAGE_PROMPT_DIR"] != nil))
func repeatedSystemMessageMatchesOnLocalPCM() throws {
    let folder = try #require(ProcessInfo.processInfo.environment["LOCAL_MESSAGE_PROMPT_DIR"])
    for rate in [8000, 16000, 48000] {
        let data = try Data(contentsOf: URL(fileURLWithPath: folder).appendingPathComponent("prompt.\(rate).pcm"))
        let chunk = rate / 50 * 2
        var matcher = MailboxAnnouncement()
        var matched = false
        for start in stride(from: 0, through: data.count - chunk, by: chunk) {
            if matcher.consume(data.subdata(in: start..<start+chunk)) {
                #expect(start < 7 * rate * 2)
                matched = true
                break
            }
        }
        #expect(matched)
    }
}
