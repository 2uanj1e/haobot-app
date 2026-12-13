import HandoffKit
import Intents
import SwiftUI

@main
struct HandoffApp: App {
    @State private var recentNumber: String?

    var body: some Scene {
        WindowGroup {
            RootView(recentNumber: $recentNumber)
                .onContinueUserActivity("INStartCallIntent") { activity in
                    guard let intent = activity.interaction?.intent as? INStartCallIntent else { return }
                    guard let handle = intent.contacts?.first?.personHandle?.value
                        ?? intent.callRecordToCallBack?.participants?.first?.personHandle?.value else { return }
                    recentNumber = dialNumber(from: handle)
                }
        }
    }
}
