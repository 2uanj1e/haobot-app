import Foundation
@testable import HandoffKit
import Testing

@Test func confirmedQueueCommandsMustBeUnambiguous() {
    for (text, key) in [
        ("如需继续等待，请按 ７。", "7"), ("请按 1 继续等待。", "1"),
        ("请按星号键继续等候。", "*"), ("如需继续排队，请按井号键。", "#"),
        ("If you wish to remain on hold, please press three.", "3"),
        ("To continue waiting, press pound.", "#")
    ] {
        var prompt = QueueKeyPrompt()
        #expect(prompt.consume(text) == key, "\(text)")
    }
    for text in ["请按七。", "您若不愿继续等待，请按1。", "请按 1 留言，按 2 继续等待", "继续等待请按1？",
                 "如需继续等待请按一，按一同意扣费", "“继续等待请按1”", "请按1确认身份", "继续等待请按十",
                 "继续等待请按11", "继续等待请按 1#。", "如需继续等待，请按 1 2。", "如需继续等待，please press 1。", "继续等待请按 1，预约回拨请按 2。",
                 "If you do not want to continue waiting, press 2.", "To pay, press 2 to remain on hold.",
                 "为保持您的排队位置，请按井号键。", "To keep your place in line, press 1.", "请不要挂机，继续等待，请按1。", "请不要挂机，谢谢，继续等待，请按1。",
                 "请保持在线，客服正忙，继续等待，请按1。", "请按1，保持在线。",
                 "感谢致电中国移动，不要挂断电话，坐席全忙，继续等待，请按1。", "感谢致电小米，保持在线，我们的客服会尽快为您服务，继续等待，请按1。", "Stay on the line, press 1."] {
        var prompt = QueueKeyPrompt()
        #expect(prompt.consume(text) == nil, "\(text)")
    }
    let start = ContinuousClock.now
    var prompt = QueueKeyPrompt()
    #expect(prompt.consume("如需继续等待", at: start) == nil)
    #expect(prompt.consume("请按七", at: start + .seconds(1)) == "7")
    #expect(prompt.consume("如需继续等待", at: start) == nil)
    #expect(prompt.consume("请按七", at: start + .seconds(3)) == nil)
    #expect(prompt.consume("请不要挂机，", at: start) == nil)
    #expect(prompt.consume("谢谢，客服正忙，", at: start + .seconds(2)) == nil)
    #expect(prompt.consume("继续等待，请按七", at: start + .seconds(5)) == nil)
    #expect(prompt.consume("继续等待，请按七", at: start + .seconds(20)) == "7")
    #expect(prompt.consume("如果您不想继续等待", at: start) == nil)
    #expect(prompt.consume("请按七", at: start + .seconds(1)) == nil)
}

// The gateway's tests read the same announcements.
private struct Announcements: Decodable {
    let waiting: [String]       // the queue goes on, nothing to do
    let press: [String: String] // the only key there is means to wait
    let never: [String]         // the key of another choice comes first
    let human: [String]         // somebody picked up

    static func load() throws -> Self {
        let url = try #require(Bundle.module.url(forResource: "queue", withExtension: "json", subdirectory: "Fixtures"))
        return try JSONDecoder().decode(Self.self, from: Data(contentsOf: url))
    }
}

/// The text whole and cut at one, at two and at all of its punctuation marks.
private func cuts(_ text: String) -> [[String]] {
    let ends = text.indices.filter { ",.，。".contains(text[$0]) }.map { text.index(after: $0) }
    let places = [text.startIndex] + ends.filter { $0 < text.endIndex }
    let pairs = places.indices.flatMap { i in places[i...].map { [places[i], $0] } }
    return (pairs + [places]).map { at in
        zip([text.startIndex] + at, at + [text.endIndex])
            .map { text[$0..<$1].trimmingCharacters(in: .whitespaces) }.filter { !$0.isEmpty }
    }
}

private func startsAnywhere(_ text: String) -> [String] {
    text.indices.map { text[$0...].trimmingCharacters(in: .whitespaces) }
}

/// The keys offered when the parts are said with such a pause in between.
/// Interim results come every half second, final ones half a second late.
private func offered(_ parts: [String], pause: Int, midway: Bool = false) -> [String] {
    var events: [(ms: Int, final: String?)] = []
    var at = 0
    for part in parts {
        let length = part.count * (part.utf8.count > part.count ? 200 : 60)
        events += stride(from: at + 400, to: at + length + 500, by: 500).map { ($0, nil) }
        events.append((at + length + 500, part))
        at += length + pause
    }
    var prompt = QueueKeyPrompt(midway: midway)
    let start = ContinuousClock.now
    return events.sorted { $0.ms < $1.ms }.compactMap { event in
        let time = start + .milliseconds(event.ms)
        if let text = event.final { return prompt.consume(text, at: time) }
        prompt.hear(at: time)
        return nil
    }
}

@Test func keyOfAnotherChoiceIsNeverOffered() throws {
    let all = try Announcements.load()
    for text in all.never {
        let anywhere = text.indices.dropFirst().map { [String(text[..<$0]), String(text[$0...])] }
        for parts in cuts(text) + anywhere {
            for pause in [440, 800, 1400] {
                let keys = offered(parts, pause: pause)
                #expect(keys.isEmpty, "\(parts), pauses of \(pause) ms")
            }
        }
        // Listening starts at any moment. The refusal may be over by then.
        for parts in startsAnywhere(text).flatMap(cuts) {
            let keys = offered(parts, pause: 800, midway: true)
            #expect(keys.isEmpty, "\(parts), first words")
        }
    }
    for text in all.waiting + all.human {
        for parts in cuts(text) {
            let keys = offered(parts, pause: 800)
            #expect(keys.isEmpty, "\(parts)")
        }
    }
}

@Test func onlyKeyIsOfferedHoweverTheAnnouncementIsCut() throws {
    for (text, key) in try Announcements.load().press {
        for parts in cuts(text) {
            for pause in [440, 800, 1400] {
                let keys = offered(parts, pause: pause)
                #expect(keys == [key], "\(parts), pauses of \(pause) ms")
            }
        }
    }
}

@Test func firstWordsMayBeTheMiddleOfASentence() {
    for (text, key) in [
        ("继续等待，请按1。", nil), ("继续排队请按井号键，", nil), ("请按1，继续等待，", nil), ("请稍候，请按1，继续等待，", nil),
        ("continue holding, press 1.", nil), ("To stay on the line, press 1.", nil),
        ("如需继续等待，请按1。", "1"), ("所有坐席均忙，继续等待请按1。", "1"),
        ("If you'd like to continue holding, press 1.", "1"), ("All our agents are busy. To continue holding, press 1.", "1")
    ] as [(String, String?)] {
        let start = ContinuousClock.now
        var prompt = QueueKeyPrompt(midway: true)
        #expect(prompt.consume(text, at: start) == key, "\(text)")
        // The announcement comes round again.
        #expect(prompt.consume("所有坐席均忙，请按1继续等待。", at: start + .seconds(20)) == "1", "\(text)")
    }
}

@Test func keyWellAfterTheFirstWordsIsOffered() {
    for parts in [["坐席全忙。", "您前面还有3位客户。", "按1继续等待。"], ["正在为您转接人工客服。", "坐席全忙。", "按1继续等待。"],
                  ["All agents are busy.", "You are number 3 in the queue.", "Press 1 to continue holding."]] {
        for pause in [800, 1400] {
            let keys = offered(parts, pause: pause, midway: true)
            #expect(keys == ["1"], "\(parts), pauses of \(pause) ms")
        }
    }
}

@Test func sameChoiceMayBeAnnouncedAgain() {
    let twice = [String](repeating: "坐席全忙，继续等待请按1，请不要挂机。", count: 2)
    let again = offered(twice, pause: 800), other = offered([twice[0], "继续等待请按0，"], pause: 800)
    #expect(again == ["1", "1"])
    #expect(other == ["1"])
}

/// The regular expressions run on the main actor.
@Test func keyPromptIsFastOnRepeatedPhrases() {
    let clock = ContinuousClock()
    var warm = QueueKeyPrompt()
    _ = warm.consume("您好")
    _ = warm.consume("hello")
    for phrase in ["欢迎致电工商银行，", "欢迎致电工商银行客服中心，", "坐席正在忙，", "欢迎致电工商银行请不要挂断电话，", "感谢来电，", "您好，", "继续等待请按1，", "银行",
                   "正在为您转接人工客服，", "请等待客服接听，", "Connecting you to an agent. ",
                   "Welcome to Acme. ", "Thank you for calling. Hello. ", "Thank you for calling Acme. ", "please hold ", "a "] {
        for end in ["", "请按1", "press 1", "x"] {
            let text = String(String(repeating: phrase, count: 240).prefix(240 - end.count)) + end
            var time = Duration.seconds(9)
            for _ in 0..<5 where time >= .milliseconds(50) { // a busy machine may hold up one try
                var prompt = QueueKeyPrompt()
                time = clock.measure { _ = prompt.consume(text) }
            }
            #expect(time < .milliseconds(50), "\(phrase)\(end): \(time)")
        }
    }
}

@Test func keyAfterOtherWordsNeedsAPause() {
    let start = ContinuousClock.now
    func key(heard: Double?, final: Double) -> String? {
        var prompt = QueueKeyPrompt()
        #expect(prompt.consume("所有坐席均忙，放弃等待，", at: start) == nil)
        if let heard { prompt.hear(at: start + .seconds(heard)) }
        return prompt.consume("请按1，继续等待，", at: start + .seconds(final))
    }
    #expect(key(heard: 2.5, final: 9) == nil)
    #expect(key(heard: 4.5, final: 4.6) == nil) // it takes two seconds to say
    #expect(key(heard: nil, final: 4) == nil)
    #expect(key(heard: 4, final: 6) == "1")
}

@MainActor @Test func interimSpeechCountsForTheKeyOffer() {
    let monitor = QueueSuggestion()
    monitor.start(generation: "now", offerKey: true, transcribe: { packets, _ in
        for await _ in packets { }
    }, classify: { _ in false })
    monitor.offerFinal("当前坐席全忙，放弃等待，", for: "now")
    monitor.clearOffer()
    monitor.offerFinal("请按1，继续等待，", for: "now")
    #expect(monitor.keyOffer == nil)
    #expect(monitor.shownFor == nil)
    monitor.stop()
    monitor.start(generation: "next", offerKey: true, transcribe: { packets, _ in
        for await _ in packets { }
    }, classify: { _ in false })
    monitor.offerFinal("继续等待，请按1，", for: "next") // what came before it?
    #expect(monitor.keyOffer == nil)
    monitor.stop()
    monitor.start(generation: "last", offerKey: true, transcribe: { packets, _ in
        for await _ in packets { }
    }, classify: { _ in false })
    monitor.offerFinal("当前坐席全忙，继续等待，请按1，", for: "last")
    #expect(monitor.keyOffer?.key == "1")
    monitor.stop()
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
