import Foundation

/// How a call's voice gets through, as the gateway tells it. It knows the way
/// between the far end and itself, and what arrives of us. What arrives here
/// only `AudioLink` can tell.
public struct CallQuality: Decodable, Sendable, Equatable {
    public enum Level: String, Sendable, Comparable {
        case poor, fair, good

        private var rank: Int { self == .poor ? 0 : self == .fair ? 1 : 2 }
        public static func < (a: Level, b: Level) -> Bool { a.rank < b.rank }
    }

    /// Whose reception makes the line bad.
    public enum Side: String, Sendable { case home, peer }

    /// Missing while nobody knows, and on a call the module itself has.
    public let line: Level?
    public let side: Side?
    /// Nothing has come from the far end for longer than any silence takes.
    public let gone: Bool
    /// How our own voice gets to the gateway, if badly.
    public let phone: Level?

    private enum CodingKeys: CodingKey { case line, side, gone, phone }

    /// Words from a later gateway count as nothing said.
    public init(from decoder: Decoder) throws {
        let fields = try decoder.container(keyedBy: CodingKeys.self)
        line = try fields.decodeIfPresent(String.self, forKey: .line).flatMap(Level.init)
        side = try fields.decodeIfPresent(String.self, forKey: .side).flatMap(Side.init)
        gone = try fields.decodeIfPresent(Bool.self, forKey: .gone) ?? false
        phone = try fields.decodeIfPresent(String.self, forKey: .phone).flatMap(Level.init)
    }
}

/// What the call page says about it: bars, and in words whose signal is bad.
public struct CallReception: Sendable, Equatable {
    /// That of the worst part of the way; nil when the far end is gone.
    public let level: CallQuality.Level?
    /// Whose signal is bad, or that the far end is gone. Nil when all is well.
    public let note: String?
    public var isGone: Bool { level == nil }

    /// - Parameters:
    ///   - quality: what the gateway says, if that is recent.
    ///   - link: how the call's voice gets from the gateway to here, if it does.
    public init?(_ quality: CallQuality?, link: CallQuality.Level?) {
        if quality?.gone == true {
            level = nil
            note = switch quality?.side {
            case .home: "听不到对方了，家里网关信号很差"
            case .peer: "听不到对方了，对方可能已断线"
            case nil: "听不到对方了，电话可能已断"
            }
            return
        }
        let ours = [link, quality?.phone].compactMap(\.self).min()
        var bad: [(who: String, level: CallQuality.Level)] = []
        if let ours, ours < .good { bad.append(("你这边", ours)) }
        if let line = quality?.line, line < .good {
            bad.append((quality?.side == .home ? "家里网关" : quality?.side == .peer ? "对方" : "线路", line))
        }
        // A good way from the gateway to here says nothing about the rest.
        guard let worst = bad.map(\.level).min() ?? quality?.line else { return nil }
        level = worst
        note = switch bad.count {
        case 0: nil
        case 1: bad[0].who + (worst == .poor ? "信号很差" : "信号不稳")
        default: bad.map(\.who).joined(separator: "和") + "信号都不好"
        }
    }
}

/// Grades how the call's voice gets here. It comes over TCP, so nothing is ever
/// lost on the way: it stops, and then comes all at once, too late to be played.
struct ArrivalMeter {
    // The gateway grades the other parts of the way by the same rules, see
    // internal/agent/quality.
    private static let window = 5, sinking = 2, rising = 10
    /// What the player has in store hides a shorter gap.
    private static let hidden = Duration.milliseconds(100), gap = Duration.milliseconds(200)
    private static let frame = Duration.milliseconds(20)

    private(set) var level: CallQuality.Level?
    private var seconds: [(due: Int, missing: Int)] = []
    private var current = (due: 0, missing: 0)
    private var began: ContinuousClock.Instant?
    private var last: ContinuousClock.Instant?
    private var worse = 0, better = 0

    /// No voice is due until the next frame.
    mutating func pause() { last = nil }

    mutating func frame(at now: ContinuousClock.Instant) {
        if let last, now - last > Self.gap {
            let missing = Int((now - last - Self.hidden) / Self.frame)
            current.due += missing
            current.missing += missing
        }
        last = now
        current.due += 1
        guard let start = began else { began = now; return }
        guard now - start >= .seconds(1) else { return }
        began = now
        seconds.append(current)
        if seconds.count > Self.window { seconds.removeFirst() }
        current = (0, 0)
        judge()
    }

    private mutating func judge() {
        // One bad moment does not show: the worst second is left out, though no
        // more than a second of voice.
        let most = seconds.max { $0.missing < $1.missing }!
        let over = max(0, most.missing - 50)
        let due = seconds.reduce(over - most.due) { $0 + $1.due }, missing = seconds.reduce(over - most.missing) { $0 + $1.missing }
        guard due > 0 else { return }
        let share = Double(missing) / Double(due)
        let poor = level == .poor ? share > 0.05 : share >= 0.08
        let fair = level == .poor || level == .fair ? share > 0.01 : share >= 0.03
        let next: CallQuality.Level = poor ? .poor : fair ? .fair : .good
        guard let now = level else {
            if next == .good || seconds.count == Self.window { level = next }
            return
        }
        worse = next < now ? worse + 1 : 0
        better = next > now ? better + 1 : 0
        if worse >= Self.sinking || better >= Self.rising {
            level = next
            (worse, better) = (0, 0)
        }
    }
}
