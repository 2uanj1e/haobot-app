import CryptoKit
import Foundation

// Pushes carry their contents sealed with this phone's push key, so Apple
// only sees "有一条新通知". The format is shared with the server
// (internal/agent/notify/apple.go): base64(12-byte nonce ‖ AES-256-GCM
// ciphertext ‖ 16-byte tag), no associated data, version 1.

public enum PushError: Error, Equatable {
    case unreadable
}

/// Opens the `h` field of a push.
public func openSealed(_ sealed: String, key: SymmetricKey) throws -> Data {
    guard let data = Data(base64Encoded: sealed) else { throw PushError.unreadable }
    return try AES.GCM.open(AES.GCM.SealedBox(combined: data), using: key)
}

private func opened<T: Decodable>(_ type: T.Type, from payload: [AnyHashable: Any], key: SymmetricKey?) throws -> T {
    guard let key, let sealed = payload["h"] as? String else { throw PushError.unreadable }
    return try JSONDecoder().decode(T.self, from: openSealed(sealed, key: key))
}

private extension KeyedDecodingContainer {
    func version1() throws {
        guard let v = Key(stringValue: "v"), try decode(Int.self, forKey: v) == 1 else { throw PushError.unreadable }
    }

    func time(_ key: Key) throws -> Date {
        guard let date = goTime(try decode(String.self, forKey: key)) else { throw PushError.unreadable }
        return date
    }
}

/// An incoming call pushed while the app may be asleep.
public struct IncomingPush: Decodable, Equatable, Sendable {
    public let cardID: String, cardName: String, recordID: Int
    public let number: String, name: String
    /// `until` is when the AI picks up, or when the call gives up ringing.
    public let startedAt: Date, until: Date
    /// The owner's ringtone: "system" follows the iPhone, "" is the default.
    public let sound: String
    /// The class 0 SMS that came just before the call.
    public let text: String?

    private enum CodingKeys: String, CodingKey {
        case v, t, card, cardName, record, number, name, startedAt, until, sound, text
    }

    public init(from decoder: any Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        try c.version1()
        guard try c.decode(String.self, forKey: .t) == "ring" else { throw PushError.unreadable }
        cardID = try c.decode(String.self, forKey: .card)
        cardName = try c.decode(String.self, forKey: .cardName)
        recordID = try c.decode(Int.self, forKey: .record)
        number = try c.decode(String.self, forKey: .number)
        name = try c.decode(String.self, forKey: .name)
        startedAt = try c.time(.startedAt)
        until = try c.time(.until)
        sound = try c.decode(String.self, forKey: .sound)
        // A call rings whatever its text is.
        text = try? c.decodeIfPresent(String.self, forKey: .text)
    }
}

public enum PushedCall: Equatable, Sendable {
    case call(IncomingPush)
    /// Still has to be reported to CallKit, or iOS stops waking the app.
    case unreadable
}

/// Reads an incoming-call push. Never throws: anything it cannot open is `.unreadable`.
public func pushedCall(from payload: [AnyHashable: Any], key: SymmetricKey?) -> PushedCall {
    guard let call = try? opened(IncomingPush.self, from: payload, key: key) else { return .unreadable }
    return .call(call)
}

/// What a notification says once opened on the phone.
public struct NotePush: Decodable, Equatable, Sendable {
    /// sms, missed, summary, assistant, quiet or test.
    public let kind: String
    public let title: String, subtitle: String, body: String
    public let code: String?, cardID: String?, peer: String?
    public let open: URL?, thread: String?
}

extension NotePush {
    private enum CodingKeys: String, CodingKey {
        case v, t, title, subtitle, body, code, card, peer, open, thread
    }

    public init(from decoder: any Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        try c.version1()
        kind = try c.decode(String.self, forKey: .t)
        title = try c.decode(String.self, forKey: .title)
        subtitle = try c.decodeIfPresent(String.self, forKey: .subtitle) ?? ""
        body = try c.decodeIfPresent(String.self, forKey: .body) ?? ""
        code = try c.decodeIfPresent(String.self, forKey: .code)
        cardID = try c.decodeIfPresent(String.self, forKey: .card)
        peer = try c.decodeIfPresent(String.self, forKey: .peer)
        open = try c.decodeIfPresent(String.self, forKey: .open).flatMap { URL(string: $0) }
        thread = try c.decodeIfPresent(String.self, forKey: .thread)
    }
}

public func notePush(from userInfo: [AnyHashable: Any], key: SymmetricKey?) throws -> NotePush {
    try opened(NotePush.self, from: userInfo, key: key)
}

/// The sound files bundled with the app, named as in the owner's settings.
public enum Ringtone {
    public static let defaultCall = "multiwayinvitation"
    /// The call ringtone setting that follows the iPhone's own ringtone.
    public static let system = "system"

    private static func file(_ name: String) -> String? {
        name.wholeMatch(of: /[A-Za-z0-9_-]+/) != nil ? name + ".caf" : nil
    }

    /// nil means the iPhone's own ringtone.
    public static func callFile(_ setting: String) -> String? {
        if setting == system { return nil }
        return file(setting) ?? defaultCall + ".caf"
    }

    /// nil means the system's default notification sound.
    public static func smsFile(_ setting: String) -> String? {
        setting == system ? nil : file(setting)
    }
}

/// Push registrations are sent to the server as lowercase hex.
public func hexToken(_ data: Data) -> String {
    let digits = Array("0123456789abcdef".utf8)
    var out = [UInt8]()
    out.reserveCapacity(data.count * 2)
    for byte in data {
        out.append(digits[Int(byte >> 4)])
        out.append(digits[Int(byte & 0x0f)])
    }
    return String(decoding: out, as: UTF8.self)
}
