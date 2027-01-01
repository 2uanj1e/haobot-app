import HandoffKit
import UIKit
import UserNotifications

/// The phone's notifications once the extension has opened them: the
/// permission, the Copy button on codes, and the page a tap opens. Never a badge.
/// On the main actor: UIKit's completion handlers behind the async delegate
/// methods must be called on the main thread, or the app crashes.
final class Notifications: NSObject, UNUserNotificationCenterDelegate {
    private let model: AppModel

    init(model: AppModel) {
        self.model = model
        super.init()
        let center = UNUserNotificationCenter.current()
        // Pressed in the expanded notification, which copies (HandoffCode),
        // without opening the app. Unlocked first: the code is for the owner,
        // and marking it read needs the pairing in the keychain.
        let copy = UNNotificationAction(identifier: NoteKey.copyAction, title: "拷贝", options: [.authenticationRequired])
        center.setNotificationCategories([
            UNNotificationCategory(identifier: NoteKey.codeCategory, actions: [copy], intentIdentifiers: [])
        ])
        center.delegate = self
    }

    /// The owner turned this app's notifications off in the iPhone's settings.
    nonisolated static func turnedOff() async -> Bool {
        await UNUserNotificationCenter.current().notificationSettings().authorizationStatus == .denied
    }

    /// Asks the first time only; afterwards it changes nothing.
    nonisolated static func requestPermission() async {
        _ = try? await UNUserNotificationCenter.current().requestAuthorization(options: [.alert, .sound])
    }

    /// A call answered on the lock screen ended at once: without the microphone
    /// the app can't take it, and no prompt can show there.
    static func microphoneMissing() {
        let content = UNMutableNotificationContent()
        content.title = "没接上这通电话"
        content.body = "打开 App，允许使用麦克风"
        content.sound = .default
        let request = UNNotificationRequest(identifier: microphoneID, content: content, trigger: nil)
        // Sendable: the answer comes on a background queue, never the main actor.
        UNUserNotificationCenter.current().add(request) { @Sendable _ in }
    }

    private static let microphoneID = "microphone"
    private static let queueID = "call-queue"

    static func queueAlert(_ title: String?) {
        let center = UNUserNotificationCenter.current()
        center.removePendingNotificationRequests(withIdentifiers: [queueID])
        center.removeDeliveredNotifications(withIdentifiers: [queueID])
        guard let title else { return }
        let content = UNMutableNotificationContent()
        content.title = title
        content.body = "对方现在听不到你，点开后按「接手」"
        content.sound = .default
        center.add(UNNotificationRequest(identifier: queueID, content: content, trigger: nil)) { @Sendable _ in }
    }

    func userNotificationCenter(_ center: UNUserNotificationCenter,
                                willPresent notification: UNNotification) async -> UNNotificationPresentationOptions {
        let note = NoteInfo(notification.request.content.userInfo)
        return model.presentation(for: note, body: notification.request.content.body)
    }

    func userNotificationCenter(_ center: UNUserNotificationCenter, didReceive response: UNNotificationResponse) async {
        if response.notification.request.identifier == Self.queueID {
            if case let .active(_, call) = model.callCenter?.phase, call.queue != nil { model.callPage = .phone }
            return
        }
        if response.notification.request.identifier == Self.microphoneID {
            if response.actionIdentifier == UNNotificationDefaultActionIdentifier { model.askForMicrophone() }
            return
        }
        let note = NoteInfo(response.notification.request.content.userInfo)
        switch response.actionIdentifier {
        case NoteKey.copyAction:
            await model.codeCopied(note)
        case UNNotificationDefaultActionIdentifier:
            if let url = note.open { model.open(url) }
        default:
            break
        }
    }
}
