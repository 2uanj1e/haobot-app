import HandoffKit
import UserNotifications

/// Opens each sealed notification on the phone. Apple only ever sees
/// 「号码托管」「有一条新通知」 and the sealed text.
nonisolated final class NotificationService: UNNotificationServiceExtension {
    /// The app's push key, read through the keychain group the two share.
    private static let keys = PushKeyStore(
        accessGroup: Bundle.main.object(forInfoDictionaryKey: "PushKeychainGroup") as? String)

    override func didReceive(_ request: UNNotificationRequest,
                             withContentHandler contentHandler: @escaping (UNNotificationContent) -> Void) {
        contentHandler(openedNote(request.content, key: Self.keys.load()))
    }
}
