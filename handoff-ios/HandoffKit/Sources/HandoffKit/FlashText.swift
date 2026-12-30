import Foundation

/// A class 0 SMS (闪信) that came with a call, usually to say who is calling
/// and why. Anyone can send one, so its sender is shown when that is not the
/// other party of the call.
public struct FlashText: Decodable, Sendable, Equatable {
    public let text: String
    /// nil when the other party of the call sent it.
    public let from: String?
    public let name: String?
}
