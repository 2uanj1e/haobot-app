import Foundation

/// A class 0 SMS (闪信) that came with a call, usually to say who is calling
/// and why. Anyone can send one, so its sender is shown when that is not the
/// other party of the call.
public struct FlashText: Decodable, Sendable, Equatable {
    public let text: String
    /// nil when the other party of the call sent it.
    public let from: String?
    public let name: String?
    /// The verification code in the text.
    public let code: String?

    /// The text for the system's call screen, which a locked phone shows too.
    var masked: String {
        guard let code, !code.isEmpty else { return text }
        return text.replacingOccurrences(of: code, with: String(repeating: "•", count: code.count))
    }
}

extension LiveCall {
    /// Whether an SMS notification says what the call's page does. It may have
    /// a note below the text.
    public func shows(_ body: String) -> Bool {
        flash.contains { !$0.text.isEmpty && (body == $0.text || body.hasPrefix($0.text + "\n")) }
    }
}

/// As much of a text as the system's call screen is given: one short line.
/// A push may carry less of a long text than the status does, but never less
/// than this, so the two are the same here.
func callScreenText(_ text: String?) -> String? {
    let line = (text ?? "").split(whereSeparator: \.isWhitespace).joined(separator: " ")
    if line.isEmpty { return nil }
    return line.count > 80 ? line.prefix(80) + "…" : line
}

/// The caller as the system's call screen shows it. A text can only go in the
/// caller's name there, so it says that it is one, and comes last: the end is
/// what the system cuts off.
public func systemCallerName(_ name: String, text: String?) -> String {
    guard let text else { return name }
    return "\(name) · 短信：\(text)"
}
