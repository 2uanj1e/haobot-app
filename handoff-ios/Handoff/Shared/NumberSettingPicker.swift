import SwiftUI

struct NumberSettingPicker: View {
    @Environment(AppModel.self) private var model
    let title: String
    let choices: [Int]
    let current: Int
    let label: (Int) -> String
    var footer: String?
    let select: (Int) async -> Void

    static func ringDelay(_ current: Int, hasMultipleCards: Bool, select: @escaping (Int) async -> Void) -> Self {
        Self(title: "响多久后接", choices: [5, 10, 15, 20, 30, 45, 60], current: current,
             label: { "\($0) 秒" }, footer: hasMultipleCards ? "所有的卡一样" : nil, select: select)
    }

    var body: some View {
        List {
            Section {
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
            } footer: {
                OfflineEditFooter(text: footer)
            }
        }
        .navigationTitle(title)
        .navigationBarTitleDisplayMode(.inline)
        .modifier(PageFeedback())
    }
}
