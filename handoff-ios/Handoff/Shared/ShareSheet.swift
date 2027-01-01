import SwiftUI
import UIKit

/// The system's share sheet, in a sheet of SwiftUI's own, which steps aside in
/// order when a call's page comes up.
struct ShareSheet: UIViewControllerRepresentable {
    let file: URL
    let close: () -> Void

    func makeUIViewController(context: Context) -> UIActivityViewController {
        let sheet = UIActivityViewController(activityItems: [file], applicationActivities: nil)
        sheet.completionWithItemsHandler = { activity, completed, _, _ in
            // Backing out of one app leads back to the list of them.
            if completed || activity == nil { close() }
        }
        return sheet
    }

    func updateUIViewController(_ controller: UIActivityViewController, context: Context) {}
}
