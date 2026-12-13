import SwiftUI

/// The full status when a named card issue outgrows the native toolbar.
struct HomeStatusHeading: View {
    let title: String

    var body: some View {
        Text(verbatim: title)
            .font(.largeTitle.bold())
            .lineLimit(nil)
            .fixedSize(horizontal: false, vertical: true)
            .accessibilityAddTraits(.isHeader)
    }
}
