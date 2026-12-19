import CryptoKit
import Foundation

/// Tells home how to push to this phone: once each launch, and again when a
/// token, the key or the pairing changes. One send at a time; a failed send
/// is tried again on the next `update()`.
@MainActor public final class PushRegistrar {
    /// From PushKit, for incoming calls.
    public var voipToken: Data? {
        didSet { if voipToken != oldValue { update() } }
    }
    /// From `registerForRemoteNotifications`, for everything else.
    public var alertToken: Data? {
        didSet { if alertToken != oldValue { update() } }
    }

    private let topic: String
    private let environment: PushEnvironment
    private let key: () throws -> SymmetricKey
    private let newKey: () throws -> SymmetricKey
    private var api: API?
    /// A digest of what home last accepted in this launch.
    private var sent: String?
    private var sending: Task<Void, Never>?
    private var again = false

    /// `key` reads the push key, making one if there is none; `newKey` replaces it.
    public init(topic: String, environment: PushEnvironment,
                key: @escaping () throws -> SymmetricKey, newKey: @escaping () throws -> SymmetricKey) {
        self.topic = topic
        self.environment = environment
        self.key = key
        self.newKey = newKey
    }

    /// The pairing in use, nil without one. A new pairing gets a new key, so
    /// nothing sealed for an earlier one can be read with it.
    public func use(_ api: API?, newPairing: Bool = false) {
        if newPairing { _ = try? newKey() }
        self.api = api
        update()
    }

    public func update() {
        guard sending == nil else {
            again = true
            return
        }
        // The key can't be read before the first unlock after a restart: try later.
        guard let api, voipToken != nil || alertToken != nil, let key = try? key() else { return }
        let registration = PushRegistration(alertToken: alertToken.map(hexToken) ?? "",
                                            voipToken: voipToken.map(hexToken) ?? "", topic: topic,
                                            environment: environment,
                                            key: key.withUnsafeBytes { Data($0) }.base64EncodedString())
        let digest = Self.digest(registration, api)
        guard digest != sent else { return }
        sending = Task {
            do {
                try await api.registerPush(registration)
                sent = digest
            } catch {}
            sending = nil
            if again {
                again = false
                update()
            }
        }
    }

    /// Waits until nothing is being sent.
    func settled() async {
        while let sending { await sending.value }
    }

    private static func digest(_ r: PushRegistration, _ api: API) -> String {
        var hash = SHA256()
        for field in [api.pairing.server.absoluteString, api.pairing.token, r.alertToken, r.voipToken,
                      r.topic, r.environment.rawValue, r.key] {
            hash.update(data: Data(field.utf8))
            hash.update(data: Data([0]))
        }
        return hexToken(Data(hash.finalize()))
    }
}
