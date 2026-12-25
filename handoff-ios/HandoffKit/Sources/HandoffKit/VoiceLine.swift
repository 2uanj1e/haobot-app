import Foundation

/// The way a card's calls go.
public enum VoiceLine: String, Codable, Sendable, CaseIterable {
    /// The computer at home registers with the carrier itself.
    case host
    /// The module's own VoLTE.
    case module

    public var name: String { self == .host ? "走主机" : "走模组" }

    /// What switching to it costs, for the question before it.
    public var cost: String {
        switch self {
        case .host: "模组会重启一次，这张卡大约 30 秒收不到电话和短信；之后主机还要一两分钟登记，这段时间电话也打不进来。"
        case .module: "模组会重启一次，这张卡大约 30 秒收不到电话和短信，之后电话由模组接打。"
        }
    }
}
