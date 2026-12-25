import Foundation

/// A final, unambiguous instruction the caller may confirm once. This has
/// no authority to send DTMF on its own.
public struct QueueKeyOffer: Equatable, Sendable {
    public let generation: String
    public let key: String
    let deadline: ContinuousClock.Instant

    func expiresAt(at instant: ContinuousClock.Instant = .now, date: Date = .now) -> Int64 {
        let remaining = instant.duration(to: deadline).components
        let ms = remaining.seconds * 1000 + remaining.attoseconds / 1_000_000_000_000_000
        return Int64(date.timeIntervalSince1970 * 1000) + min(5000, max(0, ms))
    }

    public func isCurrent(for generation: String, at now: ContinuousClock.Instant = .now) -> Bool {
        generation == self.generation && now < deadline
    }
}

/// Keep a short, strictly enumerated prefix only for "to remain on hold" /
/// "press 1" split across two final transcripts. Never accept a bare key
/// after a generic greeting, replay, unrelated instruction or long pause.
struct QueueKeyPrompt {
    private var pending: (String, ContinuousClock.Instant)?
    private static let intent = #"(?:如(?:果)?|若)?(?:您|你)?(?:需(?:要)?|希望|想要|要)?继续(?:排队|等待|等候)(?:等候|等待)?|(?:为)?(?:保持|保留)(?:您的?)?排队位置|保持在线"#
    private static let english = #"(?:to |if you (?:wish|want|would like) to )?(?:continue (?:waiting|holding|to wait|to hold)|remain on hold|stay on the line|keep your place in (?:the )?queue)"#
    private static let zhKey = #"(?:请您?)?按(?:下)?(?:数字键?)?([0-9*#一二三四五六七八九零幺星井])(?:号)?键?"#
    private static let enKey = #"(?:please )?press (?:the )?([0-9*#]|zero|one|two|three|four|five|six|seven|eight|nine|pound|hash|star)(?: key)?"#
    private static let prefix = regex("(?:\(intent)|\(english))")
    private static let full = regex("(?:当前所有(?:坐席|座席|客服)均忙)?(?:\(intent))\(zhKey)|\(zhKey)(?:以|来)?(?:\(intent))|(?:\(english)) \(enKey)|\(enKey) to (?:\(english))")
    private static let keys = [
        "零":"0","一":"1","幺":"1","二":"2","三":"3","四":"4","五":"5","六":"6","七":"7","八":"8","九":"9","井":"#","星":"*",
        "zero":"0","one":"1","two":"2","three":"3","four":"4","five":"5","six":"6","seven":"7","eight":"8","nine":"9",
        "star":"*","pound":"#","hash":"#"
    ]

    private static func regex(_ body: String) -> NSRegularExpression {
        try! NSRegularExpression(pattern: "^(?:" + body + ")$")
    }

    mutating func consume(_ text: String, at time: ContinuousClock.Instant = .now) -> String? {
        let before = pending
        pending = nil
        guard !text.isEmpty, text.count < 100 else { return nil }
        let folded = text.folding(options: [.widthInsensitive, .caseInsensitive], locale: Locale(identifier: "en-US"))
        let chinese = folded.unicodeScalars.contains { $0.properties.isIdeographic }
        let spacer = chinese ? "" : " "
        let part = folded.split { $0.isWhitespace || ",.!，。！".contains($0) }.joined(separator: spacer)
        if Self.prefix.firstMatch(in: part, range: NSRange(part.startIndex..., in: part)) != nil {
            pending = (part, time + .seconds(2))
            return nil
        }
        var line = part
        if let (lead, expiry) = before, time < expiry { line = lead + spacer + part }
        guard let match = Self.full.firstMatch(in: line, range: NSRange(line.startIndex..., in: line)) else { return nil }
        for i in 1..<match.numberOfRanges {
            if let range = Range(match.range(at: i), in: line) {
                let token = String(line[range])
                return Self.keys[token] ?? token
            }
        }
        return nil
    }
}

/// Apple's classifier produces windows of audio. Require consecutive,
/// distinct music windows, without a competing voice or telephone tone.
struct HoldMusicEvidence: Sendable {
    private var start: Double?
    private var last: Double?
    private var miss = false
    mutating func observe(music: Double, speech: Double, ring: Double, end: Double) -> Bool {
        guard end.isFinite, ring < 0.35 else { self = Self(); return false }
        if let last, end <= last || end - last > 2.5 { self = Self() }
        last = end
        guard music >= 0.70, speech < 0.30 else {
            if miss || music < 0.45 || speech >= 0.8 { start = nil }
            miss = true
            return false
        }
        miss = false
        if start == nil { start = end }
        return end - (start ?? end) >= 8
    }
}
