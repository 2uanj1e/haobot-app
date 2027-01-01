import AppIntents
import Foundation
import HandoffKit

extension Notification.Name {
    static let focusQuietDidChange = Notification.Name("focusQuietDidChange")
}

struct SetQuietIntent: AppIntent {
    static let title: LocalizedStringResource = "设置来电免打扰"
    static let description = IntentDescription("开了以后来电不响，关掉就回到原来的时间段")
    static let openAppWhenRun = false
    @available(iOS 26.0, *)
    static var supportedModes: IntentModes { .background }

    @Parameter(title: "免打扰", default: true, displayName: Bool.IntentDisplayName(true: "开", false: "关"))
    var on: Bool

    static var parameterSummary: some ParameterSummary {
        Summary("将来电免打扰设为 \(\.$on)")
    }

    init() {}
    init(on: Bool) { self.on = on }

    func perform() async throws -> some IntentResult {
        let session = API.makeSession()
        defer { session.finishTasksAndInvalidate() }
        do {
            try await API.setFocusQuiet(on, store: KeychainPairingStore(), session: session)
        } catch {
            throw QuietError(message: Self.message(error))
        }
        await MainActor.run { NotificationCenter.default.post(name: .focusQuietDidChange, object: nil) }
        return .result()
    }

    /// Nobody watches an automation run: say first that calls go on as before.
    private static func message(_ error: any Error) -> String {
        switch error {
        // Also what a phone that restarted and was not unlocked yet says.
        case APIError.unpaired: return "免打扰没改成，先解锁手机，打开 App 看看有没有连上家里"
        case APIError.unreachable: return "免打扰没改成，连不上家里"
        case APIError.untrusted: return "免打扰没改成，家里的证书过期或不受信任"
        case APIError.lost: return "家里没回应，免打扰不一定改成了"
        default: return "免打扰没改成"
        }
    }

    private struct QuietError: LocalizedError, CustomLocalizedStringResourceConvertible {
        let message: String
        var errorDescription: String? { message }
        var localizedStringResource: LocalizedStringResource { "\(message)" }
    }
}

nonisolated struct HandoffShortcuts: AppShortcutsProvider {
    static var appShortcuts: [AppShortcut] {
        AppShortcut(intent: SetQuietIntent(),
                    phrases: ["设置\(.applicationName)免打扰", "调整\(.applicationName)的免打扰模式"],
                    shortTitle: "来电免打扰", systemImageName: "moon.fill")
    }
}
