import Foundation

/// The way a card's calls go.
public enum VoiceLine: String, Codable, Sendable, CaseIterable {
    /// The computer at home registers with the carrier itself.
    case host
    /// The module's own VoLTE.
    case module

    public var name: String { self == .host ? "走主机" : "走模组" }

    /// When to choose it.
    public var hint: String {
        switch self {
        case .host: "声音更清楚"
        case .module: "主机连不上运营商时用"
        }
    }

    /// What switching to it costs, for the question before it.
    public var cost: String {
        switch self {
        case .host: "这张卡约 30 秒收不到短信，两分钟左右打不进电话"
        case .module: "这张卡约 30 秒收不到电话和短信"
        }
    }
}
