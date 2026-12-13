import SwiftUI

struct OfflineEditFooter: View {
    @Environment(AppModel.self) private var model
    var text: String? = nil

    var body: some View {
        if text != nil || model.isOffline {
            VStack(alignment: .leading, spacing: 4) {
                if let text { Text(verbatim: text) }
                if model.isOffline { Text("连上家里才能改") }
            }
        }
    }
}
