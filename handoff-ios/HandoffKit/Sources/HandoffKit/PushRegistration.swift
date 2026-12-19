import Foundation

/// Which of Apple's push services this build talks to: a build installed
/// from Xcode or the Mac uses the development one.
public enum PushEnvironment: String, Codable, Sendable {
    case development, production

    /// Reads `aps-environment` from the app's embedded.mobileprovision.
    /// Builds without one (App Store, TestFlight) use production.
    public static func from(provisioningProfile: Data?) -> PushEnvironment {
        guard let profile = provisioningProfile,
              let start = profile.range(of: Data("<?xml".utf8)),
              let end = profile.range(of: Data("</plist>".utf8), in: start.lowerBound..<profile.endIndex),
              let plist = try? PropertyListSerialization.propertyList(from: profile[start.lowerBound..<end.upperBound],
                                                                      format: nil) as? [String: Any],
              let entitlements = plist["Entitlements"] as? [String: Any],
              entitlements["aps-environment"] as? String == "development" else { return .production }
        return .development
    }
}

/// What the phone tells the server so it can push to it. `key` is the push
/// key in Base64; the server keeps it to seal what it sends.
public struct PushRegistration: Encodable, Equatable, Sendable {
    public var alertToken: String, voipToken: String, topic: String
    public var environment: PushEnvironment, key: String

    public init(alertToken: String, voipToken: String, topic: String, environment: PushEnvironment, key: String) {
        self.alertToken = alertToken
        self.voipToken = voipToken
        self.topic = topic
        self.environment = environment
        self.key = key
    }
}

/// Whether pushes can reach this phone, as the server sees it.
public struct PushStatus: Decodable, Equatable, Sendable {
    /// The owner has saved the Apple push key on the server.
    public let configured: Bool
    public let registered: Bool
    public let lastError: String?, lastErrorAt: Date?
}

extension PushStatus {
    private enum CodingKeys: String, CodingKey {
        case configured, registered, lastError, lastErrorAt
    }

    public init(from decoder: any Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        configured = try c.decode(Bool.self, forKey: .configured)
        registered = try c.decode(Bool.self, forKey: .registered)
        lastError = try c.decodeIfPresent(String.self, forKey: .lastError).flatMap { $0.isEmpty ? nil : $0 }
        lastErrorAt = try c.decodeIfPresent(String.self, forKey: .lastErrorAt).flatMap(goTime)
    }
}

/// The notification settings' push row, most pressing first.
public enum PushState: Equatable, Sendable {
    case working
    /// The owner turned this app's notifications off in the iPhone's settings.
    case notificationsOff
    /// The Apple push key isn't saved on the server's web page yet.
    case noKey
    case failed(String, at: Date?)
    /// The server has no address for this phone yet.
    case notRegistered

    public init(_ status: PushStatus, notificationsOff: Bool) {
        if notificationsOff { self = .notificationsOff }
        else if !status.configured { self = .noKey }
        else if let error = status.lastError { self = .failed(error, at: status.lastErrorAt) }
        else if !status.registered { self = .notRegistered }
        else { self = .working }
    }
}

extension API {
    public func registerPush(_ r: PushRegistration) async throws {
        let _: OK = try await send("PUT", "/api/app/push", r)
    }

    public func pushStatus() async throws -> PushStatus {
        try await get("/api/app/push")
    }
}
