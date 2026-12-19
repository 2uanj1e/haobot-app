import HandoffKit
import os
import PushKit

extension PushKeyStore {
    /// The key the server seals this phone's pushes with, in the keychain
    /// group the app shares with its notification extension.
    static let app = PushKeyStore(accessGroup: Bundle.main.object(forInfoDictionaryKey: "PushKeychainGroup") as? String)
}

/// Incoming-call pushes. Each one reaches CallKit before the callback
/// returns: iOS stops waking an app that doesn't.
final class PushCalls: NSObject, @preconcurrency PKPushRegistryDelegate {
    private static let log = Logger(subsystem: Bundle.main.bundleIdentifier ?? "app.phonehandoff.ios", category: "push")
    private let registry = PKPushRegistry(queue: .main)
    private let model: AppModel

    init(model: AppModel) {
        self.model = model
        super.init()
        registry.delegate = self
        registry.desiredPushTypes = [.voIP]
    }

    func pushRegistry(_ registry: PKPushRegistry, didUpdate credentials: PKPushCredentials, for type: PKPushType) {
        guard type == .voIP else { return }
        model.pushes.voipToken = credentials.token
        Self.log.notice("call push token ends \(String(hexToken(credentials.token).suffix(6)), privacy: .public)")
    }

    func pushRegistry(_ registry: PKPushRegistry, didInvalidatePushTokenFor type: PKPushType) {
        guard type == .voIP else { return }
        model.pushes.voipToken = nil
    }

    func pushRegistry(_ registry: PKPushRegistry, didReceiveIncomingPushWith payload: PKPushPayload,
                      for type: PKPushType, completion: @escaping () -> Void) {
        defer { completion() }
        guard type == .voIP else { return }
        model.receivePushedCall(payload.dictionaryPayload)
    }
}
