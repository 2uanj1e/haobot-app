import SwiftUI

struct NumberSettingPicker: View {
    @Environment(AppModel.self) private var model
    let title: String
    let choices: [Int]
    let current: Int
    let label: (Int) -> String
    let select: (Int) async -> Void

    static func ringDelay(_ current: Int, select: @escaping (Int) async -> Void) -> Self {
        Self(title: "响多久后接", choices: [5, 10, 15, 20, 30, 45, 60], current: current,
             label: ringDelayLabel, select: select)
    }

    static func ringDelayLabel(_ seconds: Int) -> String {
        seconds == 0 ? "马上接" : "\(seconds) 秒"
    }

    var body: some View {
        List {
            ForEach(Set(choices + [current]).sorted(), id: \.self) { value in
                Button {
                    if value != current { Task { await select(value) } }
                } label: {
                    HStack {
                        Text(verbatim: label(value)).foregroundStyle(Color.primary)
                        Spacer()
                        if value == current { Image(systemName: "checkmark").accessibilityHidden(true) }
                    }
                    .contentShape(Rectangle())
                }
                .accessibilityAddTraits(value == current ? .isSelected : [])
                .disabled(model.isOffline)
            }
        }
        .navigationTitle(title)
        .navigationBarTitleDisplayMode(.inline)
        .modifier(PageFeedback.settings)
    }
}
