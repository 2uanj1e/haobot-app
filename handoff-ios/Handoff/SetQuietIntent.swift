import AppIntents
import Foundation
import HandoffKit

extension Notification.Name {
    static let focusQuietDidChange = Notification.Name("focusQuietDidChange")
}

struct SetQuietIntent: AppIntent {
    static let title: LocalizedStringResource = "号码托管免打扰"
    static let description = IntentDescription("专注模式打开时开启免打扰，关闭时恢复原来的时间段。")
    static let openAppWhenRun = false
    @available(iOS 26.0, *)
    static var supportedModes: IntentModes { .background }

    @Parameter(title: "免打扰", default: true)
    var on: Bool

    static var parameterSummary: some ParameterSummary {
        Summary("号码托管免打扰 \(\.$on)")
    }

    init() {}
    init(on: Bool) { self.on = on }

    func perform() async throws -> some IntentResult {
        let session = API.makeSession()
        defer { session.finishTasksAndInvalidate() }
        do {
            try await API.setFocusQuiet(on, store: KeychainPairingStore(), session: session)
        } catch APIError.unpaired {
            throw QuietError(message: "请先解锁手机，打开号码托管检查配对。")
        } catch {
            throw QuietError(message: operationErrorText(error) ?? "没能同步免打扰，请重试。")
        }
        await MainActor.run { NotificationCenter.default.post(name: .focusQuietDidChange, object: nil) }
        return .result()
    }

    private struct QuietError: LocalizedError {
        let message: String
        var errorDescription: String? { message }
    }
}

nonisolated struct HandoffShortcuts: AppShortcutsProvider {
    static var appShortcuts: [AppShortcut] {
        AppShortcut(intent: SetQuietIntent(),
                    phrases: ["设置\(.applicationName)免打扰", "调整\(.applicationName)的免打扰模式"],
                    shortTitle: "号码托管免打扰", systemImageName: "moon.fill")
    }
}
