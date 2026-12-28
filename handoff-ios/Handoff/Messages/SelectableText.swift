import SwiftUI
import UIKit

/// The text of a bubble while a part of it is being selected, as in Messages.
/// SwiftUI's own `textSelection` can only copy the whole text on iOS.
struct SelectableText: UIViewRepresentable {
    let text: String
    let color: UIColor
    let tint: UIColor?
    let copy: (String) -> Void
    /// A copy, or a tap somewhere else in the thread, ends the selection.
    let end: () -> Void

    func makeUIView(context: Context) -> SelectionTextView {
        let view = SelectionTextView()
        view.isEditable = false
        // The thread scrolls, not the bubble.
        view.isScrollEnabled = false
        view.adjustsFontForContentSizeCategory = true
        view.backgroundColor = .clear
        view.textContainer.lineFragmentPadding = 0
        view.textContainerInset = .zero
        view.textLayoutManager?.usesFontLeading = false
        view.accessibilityIdentifier = "selectableText"
        return view
    }

    func updateUIView(_ view: SelectionTextView, context: Context) {
        // Setting the text drops the selection, so only do it for another text.
        if view.text != text {
            // With this strategy, and without the leading, lines break and sit where they do in a SwiftUI Text.
            let paragraph = NSMutableParagraphStyle()
            paragraph.lineBreakStrategy = .standard
            view.attributedText = NSAttributedString(string: text, attributes: [
                .font: UIFont.preferredFont(forTextStyle: .body), .paragraphStyle: paragraph, .foregroundColor: color
            ])
        }
        view.tintColor = tint
        view.copyText = copy
        view.end = end
    }

    func sizeThatFits(_ proposal: ProposedViewSize, uiView: SelectionTextView, context: Context) -> CGSize? {
        uiView.sizeThatFits(CGSize(width: proposal.width ?? .greatestFiniteMagnitude, height: .greatestFiniteMagnitude))
    }
}

final class SelectionTextView: UITextView {
    var copyText: (String) -> Void = { _ in }
    var end: () -> Void = {}
    private let outside = OutsideTap()

    override func didMoveToWindow() {
        super.didMoveToWindow()
        outside.stop()
        guard window != nil else { return }
        outside.watch(self) { [weak self] in self?.end() }
        becomeFirstResponder()
        selectAll(nil)
        UIAccessibility.post(notification: .layoutChanged, argument: self)
    }

    override func copy(_ sender: Any?) {
        guard let range = selectedTextRange, let part = text(in: range), !part.isEmpty else { return }
        copyText(part)
        end()
    }
}

/// Taps around a view in the scroll view that holds it. The system's menu over
/// a selection is not in that scroll view, so choosing from it does not count.
private final class OutsideTap: NSObject, UIGestureRecognizerDelegate {
    private weak var inside: UIView?
    private var action: () -> Void = {}
    private lazy var tap: UITapGestureRecognizer = {
        let tap = UITapGestureRecognizer(target: self, action: #selector(tapped))
        tap.cancelsTouchesInView = false
        tap.delegate = self
        return tap
    }()

    func watch(_ view: UIView, action: @escaping () -> Void) {
        inside = view
        self.action = action
        var parent = view.superview
        while let view = parent, !(view is UIScrollView) { parent = view.superview }
        parent?.addGestureRecognizer(tap)
    }

    func stop() { tap.view?.removeGestureRecognizer(tap) }

    @objc private func tapped() { action() }

    func gestureRecognizer(_ recognizer: UIGestureRecognizer, shouldReceive touch: UITouch) -> Bool {
        guard let inside, let hit = touch.view else { return true }
        return !hit.isDescendant(of: inside)
    }

    func gestureRecognizer(_ recognizer: UIGestureRecognizer,
                           shouldRecognizeSimultaneouslyWith other: UIGestureRecognizer) -> Bool { true }
}
