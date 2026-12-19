import HandoffKit
import os
import UIKit

/// Builds the app's one AppModel at launch. An incoming-call push can launch
/// the app in the background, where no scene ever appears.
final class AppDelegate: NSObject, UIApplicationDelegate {
    // Lazy: SwiftUI may create this delegate while prewarming, before first
    // unlock. The model reads the pairing from the keychain, so it waits for launch.
    private(set) lazy var model = AppModel()
    private var pushCalls: PushCalls?
    private var notifications: Notifications?

    func application(_ application: UIApplication,
                     didFinishLaunchingWithOptions launchOptions: [UIApplication.LaunchOptionsKey: Any]? = nil) -> Bool {
        // The simulator would get its push tokens from Apple through the Mac.
        // Walks there never touch Apple's push service.
        // Before returning, so a tap that launched the app reaches it.
        notifications = Notifications(model: model)
        #if !targetEnvironment(simulator)
        pushCalls = PushCalls(model: model)
        application.registerForRemoteNotifications()
        #endif
        return true
    }

    func application(_ application: UIApplication, didRegisterForRemoteNotificationsWithDeviceToken deviceToken: Data) {
        Self.log.notice("push token ends \(String(hexToken(deviceToken).suffix(6)), privacy: .public)")
        model.pushes.alertToken = deviceToken
    }

    func application(_ application: UIApplication, didFailToRegisterForRemoteNotificationsWithError error: any Error) {
        Self.log.error("no push token code=\((error as NSError).code)")
    }

    private static let log = Logger(subsystem: Bundle.main.bundleIdentifier ?? "app.phonehandoff.ios", category: "push")
}
