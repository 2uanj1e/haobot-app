import HandoffKit
import SwiftUI

struct SignalBars: View {
    let bars: Int
    let link: Live.Link

    var body: some View {
        Image(systemName: "cellularbars", variableValue: Double(bars) / 4)
            .foregroundStyle(color)
            .contentTransition(.identity)
            .accessibilityLabel(Text("信号 \(bars) 格"))
    }

    private var color: Color {
        if case .offline = link { return .secondary }
        return bars <= 1 ? .warningOrange : .green
    }
}
