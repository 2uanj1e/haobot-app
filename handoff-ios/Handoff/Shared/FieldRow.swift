import SwiftUI

struct FieldRow<Value: View>: View {
    @Environment(\.dynamicTypeSize) private var typeSize
    let label: String
    @ViewBuilder let value: Value

    var body: some View {
        Group {
            if typeSize.isAccessibilitySize {
                VStack(alignment: .leading, spacing: 3) {
                    Text(label)
                    value.foregroundStyle(.secondary)
                }
            } else {
                LabeledContent(label) { value.multilineTextAlignment(.trailing) }
            }
        }
        .accessibilityElement(children: .combine)
    }
}

extension FieldRow where Value == Text {
    init(label: String, value: String) {
        self.label = label
        self.value = Text(verbatim: value)
    }
}
