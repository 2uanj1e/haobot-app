import Foundation

public enum RecordingRetention {
    public static let forever = -1
    public static let choices = [7, 30, 90, 180, 365, forever]

    /// The choices, with a number of days set on the web page in its place among them.
    public static func options(current: Int) -> [Int] {
        Set(choices + [current]).subtracting([forever]).sorted() + [forever]
    }

    public static func label(_ days: Int) -> String {
        days == forever ? "永久保留" : "\(days) 天"
    }

    public static func shortens(from old: Int, to days: Int) -> Bool {
        days > 0 && (old == forever || days < old)
    }
}

public struct RecordingUsage: Decodable, Sendable, Equatable {
    public let count: Int
    public let bytes: Int64
    public var label: String { count == 0 ? "还没有录音" : "录音共 \(count) 个，占用 \(size)" }

    fileprivate var size: String {
        guard bytes > 0 else { return "0 字节" }
        return bytes.formatted(.byteCount(style: .file, allowedUnits: .all)
            .locale(Locale(identifier: "zh_CN")))
            .replacingOccurrences(of: "\u{a0}", with: " ")
            .replacingOccurrences(of: "kB", with: "KB")
    }
}

public struct RecordingPreview: Decodable, Sendable {
    public let keepDays: Int
    private let usage: RecordingUsage
    let confirmation: String
    /// Whether any recording is old enough to go now.
    public var deletes: Bool { usage.count > 0 }
    public var message: String {
        "将删除 \(keepDays) 天前的 \(usage.count) 个录音（共 \(usage.size)），删除后找不回来。通话文字记录会保留。"
    }

    private enum CodingKeys: CodingKey { case keepDays, confirmation }

    public init(from decoder: Decoder) throws {
        let fields = try decoder.container(keyedBy: CodingKeys.self)
        keepDays = try fields.decode(Int.self, forKey: .keepDays)
        usage = try RecordingUsage(from: decoder)
        confirmation = try fields.decode(String.self, forKey: .confirmation)
        guard !confirmation.isEmpty, usage.count >= 0, usage.bytes >= 0 else { throw APIError.badData }
    }
}
