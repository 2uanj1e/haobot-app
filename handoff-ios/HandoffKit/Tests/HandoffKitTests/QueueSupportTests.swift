import Foundation
@testable import HandoffKit
import Testing

@Test func confirmedQueueCommandsMustBeUnambiguous() {
    for (text, key) in [
        ("如需继续等待，请按 ７。", "7"), ("请按 1 继续等待。", "1"),
        ("请按星号键继续等候。", "*"), ("为保持您的排队位置，请按井号键。", "#"),
        ("If you wish to remain on hold, please press three.", "3"),
        ("To continue waiting, press pound.", "#")
    ] {
        var prompt = QueueKeyPrompt()
        #expect(prompt.consume(text) == key, "\(text)")
    }
    for text in ["请按七。", "您若不愿继续等待，请按1。", "请按 1 留言，按 2 继续等待", "继续等待请按1？",
                 "如需继续等待请按一，按一同意扣费", "“继续等待请按1”", "请按1确认身份", "继续等待请按十",
                 "继续等待请按11", "继续等待请按 1#。", "继续等待请按 1，预约回拨请按 2。",
                 "If you do not want to continue waiting, press 2.", "To pay, press 2 to remain on hold."] {
        var prompt = QueueKeyPrompt()
        #expect(prompt.consume(text) == nil, "\(text)")
    }
    let start = ContinuousClock.now
    var prompt = QueueKeyPrompt()
    #expect(prompt.consume("如需继续等待", at: start) == nil)
    #expect(prompt.consume("请按七", at: start + .seconds(1)) == "7")
    #expect(prompt.consume("如需继续等待", at: start) == nil)
    #expect(prompt.consume("请按七", at: start + .seconds(3)) == nil)
    #expect(prompt.consume("如果您不想继续等待", at: start) == nil)
    #expect(prompt.consume("请按七", at: start + .seconds(1)) == nil)
}

@Test func musicNeedsSustainedEvidenceAndNoRingingOrSpeech() {
    var evidence = HoldMusicEvidence()
    func observe(music: Double, speech: Double, ring: Double, end: Double) -> Bool {
        evidence.observe(music: music, speech: speech, ring: ring, end: end)
    }
    for sec in 0..<8 { #expect(!observe(music: 0.92, speech: 0.05, ring: 0.04, end: Double(sec))) }
    #expect(!observe(music: 0.96, speech: 0.51, ring: 0.04, end: 8))
    #expect(!observe(music: 0.96, speech: 0.01, ring: 0.55, end: 9))
    for sec in stride(from: 10.0, through: 17.5, by: 1.5) {
        #expect(!observe(music: 0.94, speech: 0.01, ring: 0.04, end: sec))
    }
    #expect(observe(music: 0.94, speech: 0.01, ring: 0.04, end: 19))
    #expect(!observe(music: 0.95, speech: 0.01, ring: 0.04, end: 43))
    #expect(!observe(music: 0.91, speech: 0.01, ring: 0, end: 44.5))
    #expect(!observe(music: 0.61, speech: 0.44, ring: 0, end: 46))
    for end in [47.5, 49.0, 50.5] {
        #expect(!observe(music: 0.89, speech: 0.12, ring: 0, end: end))
    }
    #expect(observe(music: 0.87, speech: 0.12, ring: 0, end: 52))
}

@Test func queueTonePatternRejectsSilenceSingleToneAndPeriodicRinging() {
    // No recording or test melody. A fixed sine wave and a discontinuous
    // signal exercise the same short FFT windows as the downlink.
    let silence = [Float](repeating: 0, count: 1024)
    let tone = (0..<1024).map { Float(sin(2 * Double.pi * 425 * Double($0) / 16_000)) / 8 }
    var quiet = QueueTonePattern()
    var continuous = QueueTonePattern()
    var ring = QueueTonePattern()
    for index in 0..<190 {
        let falseAlarm = quiet.add(silence) || continuous.add(tone) || ring.add(index % 32 < 16 ? tone : silence)
        #expect(!falseAlarm)
    }
}

@MainActor @Test func firstKeyNeedsCurrentLiveGenerationAndCanOnlyBeUsedOnce() async throws {
    let monitor = QueueSuggestion()
    monitor.start(generation: "now", offerKey: true, transcribe: { packets, _ in
        for await _ in packets { }
    }, classify: { _ in false })
    monitor.offerFinal("如需继续等待请按五", for: "other")
    #expect(monitor.keyOffer == nil)
    monitor.offerFinal("如需继续等待请按七", for: "now")
    let first = try #require(monitor.keyOffer)
    #expect(!first.isCurrent(for: "now", at: .now + .seconds(6)))
    #expect(!monitor.consume(first, for: "other"))
    #expect(monitor.consume(first, for: "now"))
    #expect(!monitor.consume(first, for: "now"))
    monitor.offerFinal("如需继续等待请按三", for: "now")
    monitor.offerFinal("请勿操作", for: "now")
    #expect(monitor.keyOffer == nil)
    monitor.stop()
}

@Test func replayAcceptsOnlyBoundedMonoPCMAndNoFiles() throws {
    func sample(rate: UInt32, seconds: Int) throws -> QueueReplay {
        let size = Int(rate) * 2 * seconds
        var wave = Data("RIFF".utf8)
        func u32(_ n: UInt32) { withUnsafeBytes(of: n.littleEndian) { wave.append(contentsOf: $0) } }
        u32(36+UInt32(size))
        wave.append(Data("WAVEfmt ".utf8))
        u32(16); u32(65537); u32(rate); u32(rate*2); u32(16*65536+2)
        wave.append(Data("data".utf8)); u32(UInt32(size))
        wave.append(Data(repeating: 0, count: size))
        return try API.decode(JSONSerialization.data(withJSONObject: ["text":"您好", "audio":wave.base64EncodedString()]))
    }
    for rate: UInt32 in [8000,16000] {
        let replay = try sample(rate: rate, seconds: 8)
        #expect(replay.text == "您好")
        #expect(replay.audio?.count == Int(rate) * 16)
        #expect(replay.rate == Double(rate))
        #expect(try sample(rate: rate, seconds: 9).audio == nil)
    }
    #expect(try sample(rate: 44100, seconds: 1).audio == nil)
    let textOnly: QueueReplay = try API.decode(Data(#"{"text":"请问哪位","audio":"invalid"}"#.utf8))
    #expect(textOnly.audio == nil)
    #expect(throws: APIError.badData) { let _: QueueReplay = try API.decode(Data(#"{"audio":"%%%%"}"#.utf8)) }
}
