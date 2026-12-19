import HandoffKit
import UIKit
import UserNotifications
import UserNotificationsUI

/// What a code's notification shows when held down, and where its Copy button
/// is pressed. Copies here, not in the app: a button on a notification wakes
/// the app in the background, where iOS drops what it puts on the clipboard.
/// The press then goes on to the app, which marks the conversation read.
final class CodeViewController: UIViewController, UNNotificationContentExtension {
    private let code = UILabel()

    override func viewDidLoad() {
        super.viewDidLoad()
        let caption = UILabel()
        caption.text = "验证码"
        caption.font = .preferredFont(forTextStyle: .footnote)
        caption.textColor = .secondaryLabel
        code.textColor = .label
        code.adjustsFontSizeToFitWidth = true
        code.minimumScaleFactor = 0.5
        let stack = UIStackView(arrangedSubviews: [caption, code])
        stack.axis = .vertical
        stack.alignment = .center
        stack.spacing = 2
        stack.translatesAutoresizingMaskIntoConstraints = false
        view.addSubview(stack)
        NSLayoutConstraint.activate([
            stack.centerXAnchor.constraint(equalTo: view.centerXAnchor),
            stack.centerYAnchor.constraint(equalTo: view.centerYAnchor),
            stack.leadingAnchor.constraint(greaterThanOrEqualTo: view.layoutMarginsGuide.leadingAnchor),
            stack.trailingAnchor.constraint(lessThanOrEqualTo: view.layoutMarginsGuide.trailingAnchor),
        ])
        preferredContentSize = CGSize(width: view.bounds.width, height: 96)
    }

    func didReceive(_ notification: UNNotification) {
        let text = NoteInfo(notification.request.content.userInfo).code ?? ""
        code.attributedText = NSAttributedString(string: text, attributes: [
            .font: UIFont.monospacedDigitSystemFont(ofSize: 34, weight: .semibold),
            .kern: 3,
        ])
    }

    func didReceive(_ response: UNNotificationResponse,
                    completionHandler completion: @escaping (UNNotificationContentExtensionResponseOption) -> Void) {
        if let text = NoteInfo(response.notification.request.content.userInfo).copied(by: response.actionIdentifier) {
            UIPasteboard.general.string = text
        }
        completion(.dismissAndForwardAction)
    }
}
