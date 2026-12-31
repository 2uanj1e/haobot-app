import Foundation

/// The people the dial pad finds while a number is typed: the phone's contacts,
/// and the names home gives to numbers in the call history.
public struct DialDirectory: Sendable {
    public struct Match: Equatable, Identifiable, Sendable {
        /// What was typed, as it was understood. `letters` is a name without Chinese.
        public enum Reason: Equatable, Sendable { case number, pinyin(String), initials(String), letters(String) }

        public let name: String
        /// Ready to dial.
        public let number: String
        public let avatar: String?
        public let reason: Reason
        public var id: [String] { [name, number] }
    }

    private struct Entry: Sendable {
        let name: String
        let number: String
        let key: [UInt8]
        /// Whether the call history shows this name, of all that have the number.
        let first: Bool
        let avatar: String?
        let chinese: Bool
        let readings: [[Syllable]]
        /// 0 is the last number called or calling, `Int.max` one never seen.
        let recency: Int
    }

    private let entries: [Entry]

    /// `calls` is newest first. Reading thousands of names takes a while: not on the main thread.
    public init(people: [NameBook.Person] = [], calls: [CallRecord] = []) {
        var history: [String: (recency: Int, avatar: String?)] = [:]
        for call in calls {
            let key = searchKey(call.number)
            if history[key] == nil { history[key] = (history.count, call.avatar) }
        }
        var seen: [String: Set<String>] = [:]
        var entries: [Entry] = []
        func add(_ name: String?, _ text: String, unlessNamed: Bool = false) {
            guard let name = name?.trimmingCharacters(in: .whitespacesAndNewlines), !name.isEmpty,
                  let number = dialNumber(from: text).map(withCountry) ?? pastedNumber(in: text) else { return }
            let key = searchKey(number)
            let first = seen[key] == nil
            guard first || !unlessNamed, seen[key, default: []].insert(name).inserted else { return }
            let past = history[key]
            entries.append(Entry(name: name, number: number, key: Array(key.utf8), first: first, avatar: past?.avatar,
                                 chinese: name.unicodeScalars.contains { $0.properties.isIdeographic },
                                 readings: syllables(of: name), recency: past?.recency ?? .max))
        }
        // Several contacts may share a number, such as the one at home. As in
        // NameBook, a contact's name comes before the one from home.
        for person in people { for number in person.numbers { add(person.name, number) } }
        for call in calls { add(call.name, call.number, unlessNamed: true) }
        self.entries = entries.sorted { $0.name.localizedStandardCompare($1.name) == .orderedAscending }
    }

    /// The best match first: the whole number, then names and numbers that
    /// begin with what was typed, then a later part of the name, then the
    /// middle or end of the number. Among equals, whoever was on the phone
    /// last, then the whole name, part of it, and the number.
    public func matches(_ typed: String, limit: Int = 10) -> [Match] {
        let key = searchKey(typed)
        let digits = key.drop { $0 == "+" }
        guard digits.count >= 2, digits.allSatisfy({ $0.isASCII && $0.isNumber }) else { return [] }
        let keys = Array(key.utf8)
        let found = entries.indices.compactMap { index -> (order: (Int, Int, Int, Int), entry: Entry, reason: Match.Reason)? in
            let entry = entries[index]
            var group: Int?
            var rank = 0
            var reason = Match.Reason.number
            if entry.key == keys {
                group = 0
                rank = entry.first ? 0 : 1
            } else if let spelling = spelling(keys, in: entry), spelling.start == 0 || !entry.key.starts(with: keys) {
                group = spelling.start == 0 ? 1 : 2
                rank = spelling.rank
                reason = spelling.reason(chinese: entry.chinese)
            } else if entry.key.starts(with: keys) {
                group = 1
                rank = entry.first ? 3 : 4
            } else if keys.count >= 4, entry.key.firstRange(of: keys) != nil {
                group = 3
            }
            return group.map { (($0, entry.recency, rank, index), entry, reason) }
        }
        return found.sorted { $0.order < $1.order }.prefix(limit).map {
            Match(name: $0.entry.name, number: $0.entry.number, avatar: $0.entry.avatar, reason: $0.reason)
        }
    }

    /// The earliest place in the name that the keys spell, in any of its
    /// readings, best the one of which they spell the most.
    private func spelling(_ keys: [UInt8], in entry: Entry) -> Spelling? {
        var best: Spelling?
        for reading in entry.readings {
            for start in reading.indices where start <= best?.start ?? .max {
                guard let parts = spell(keys[...], reading[start...]) else { continue }
                let initials = keys.count == reading.count && zip(keys, reading).allSatisfy { $0 == $1.keys.first }
                let whole = parts.count == reading.count
                let rank = start > 0 ? 2 : whole && parts.last?.count == reading.last?.letters.count ? 0 : whole || initials ? 1 : 2
                if start < best?.start ?? .max || rank < best?.rank ?? .max {
                    best = Spelling(start: start, parts: parts, rank: rank)
                }
                break
            }
        }
        return best
    }
}

/// One key for all ways to write a number: 010 6234 5678 is also +86 10 6234 5678.
private func searchKey(_ number: String) -> String {
    let key = phoneKey(number)
    let landline = number.hasPrefix("+86") && (9...11).contains(key.count)
        && key.range(of: "^(0|1[3-9]|[48]00)", options: .regularExpression) == nil
    return landline ? "0" + key : key
}

private struct Spelling {
    let start: Int
    /// The letters typed of each syllable.
    let parts: [Substring]
    /// 0 is the name to its last letter, 1 all of its characters, if only by their initials, 2 a part.
    let rank: Int

    func reason(chinese: Bool) -> DialDirectory.Match.Reason {
        guard chinese else { return .letters(parts.joined(separator: " ")) }
        let initials = parts.count > 1 && parts.allSatisfy { $0.count == 1 || doubleInitials.contains(String($0)) }
        return initials ? .initials(parts.joined()) : .pinyin(parts.joined(separator: " "))
    }
}

/// One character's pinyin, or one word in Latin letters.
private struct Syllable: Hashable, Sendable {
    let letters: String
    let keys: [UInt8]
    /// How much of it can be typed before going on to the next: all of it, or its initial.
    let stops: [Int]

    init(_ letters: Substring) {
        self.letters = String(letters)
        keys = letters.utf8.map(key)
        var stops = [keys.count]
        if keys.count > 2, doubleInitials.contains(String(letters.prefix(2))) { stops.append(2) }
        if keys.count > 1 { stops.append(1) }
        self.stops = stops
    }
}

private let doubleInitials: Set<String> = ["zh", "ch", "sh"]

/// The phone key a lowercase letter is on. A digit is on its own.
private func key(_ letter: UInt8) -> UInt8 {
    letter < UInt8(ascii: "a") ? letter : letterKeys[Int(letter - UInt8(ascii: "a"))]
}

private let letterKeys = Array("22233344455566677778889999".utf8)

/// The letters the keys stand for if they spell these syllables from the
/// first: each in full or by its initial, and only part of the last.
private func spell(_ keys: ArraySlice<UInt8>, _ syllables: ArraySlice<Syllable>) -> [Substring]? {
    guard let first = syllables.first else { return nil }
    if first.keys.starts(with: keys) { return [first.letters.prefix(keys.count)] }
    // 994 is 王志刚 by its initials, though 94 also begins zhi.
    if keys.count == syllables.count, zip(keys, syllables).allSatisfy({ $0 == $1.keys.first }) {
        return syllables.map { $0.letters.prefix(1) }
    }
    for stop in first.stops where keys.starts(with: first.keys.prefix(stop)) {
        if let rest = spell(keys.dropFirst(stop), syllables.dropFirst()) { return [first.letters.prefix(stop)] + rest }
    }
    return nil
}

/// How these are mostly read in what people and companies are called, as in
/// 工商银行, 厦门, 地产, 成都, 佛山, 王会计 and 空调. ICU reads one character at a time.
private let usualReadings: [Character: String] = [
    "行": "hang", "厦": "xia", "廈": "xia", "地": "di", "都": "du", "佛": "fo", "会": "kuai", "晟": "sheng", "朴": "piao", "调": "tiao",
]

/// A name's syllables, read as a name (单 is shan) and as plain text (dan).
/// ICU has both readings, and 吕 becomes lu, whose u is on the same key as v.
private func syllables(of name: String) -> [[Syllable]] {
    var readings: [[Syllable]] = []
    // 乐 alone stays le: 乐乐 is a name.
    let usual = name.replacingOccurrences(of: "音乐", with: "音 yue ")
        .map { character in usualReadings[character].map { " \($0) " } ?? String(character) }.joined()
    for (text, transform) in [(name, "Han-Latin/Names; Latin-ASCII; Lower"), (usual, "Han-Latin; Latin-ASCII; Lower")] {
        guard let latin = text.applyingTransform(StringTransform(transform), reverse: false) else { continue }
        let reading = latin.split { !($0.isASCII && ($0.isLetter || $0.isNumber)) }.map(Syllable.init)
        if !reading.isEmpty, !readings.contains(reading) { readings.append(reading) }
    }
    // 曾校长 is zeng in the one and zhang in the other: either, at each place,
    // unless there are so many that it is no name.
    guard let name = readings.first, let usual = readings.last, name.count == usual.count,
          zip(name, usual).count(where: { $0 != $1 }) <= 6 else { return readings }
    return zip(name, usual).reduce([[]]) { all, pair in
        all.map { $0 + [pair.0] } + (pair.0 == pair.1 ? [] : all.map { $0 + [pair.1] })
    }
}
