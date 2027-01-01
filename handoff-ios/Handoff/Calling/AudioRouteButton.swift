import AVKit
import HandoffKit
import SwiftUI

/// The iPhone's own list of where a call can sound. It is laid invisibly over
/// a call button, which gives it the look of its neighbours.
struct AudioRoutePicker: UIViewRepresentable {
    let output: SpeakerRoute.Output

    func makeUIView(context: Context) -> AVRoutePickerView {
        let picker = AVRoutePickerView()
        picker.tintColor = .clear
        picker.activeTintColor = .clear
        picker.isAccessibilityElement = true
        picker.accessibilityLabel = "音频"
        return picker
    }

    func updateUIView(_ picker: AVRoutePickerView, context: Context) {
        let enabled = context.environment.isEnabled
        picker.isUserInteractionEnabled = enabled
        picker.accessibilityTraits = enabled ? .button : [.button, .notEnabled]
        picker.accessibilityValue = switch output {
        case .receiver: "听筒"
        case .speaker: "扬声器"
        default: "耳机或车载"
        }
    }
}
