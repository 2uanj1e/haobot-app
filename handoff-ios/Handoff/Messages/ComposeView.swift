import ContactsUI
import HandoffKit
import SwiftUI

struct ComposeView: View {
    @Environment(AppModel.self) private var model
    @Environment(\.dynamicTypeSize) private var typeSize
    @Environment(\.dismiss) private var dismiss
    @AppStorage("lastMessageCardID") private var lastCardID = ""
    @Bindable var drafts: MessageDrafts
    @State private var choosingNumber = false
    @State private var confirmsDiscard = false
    let library: Library

    private var card: Card? {
        let preferred = drafts.cardID ?? lastCardID
        return library.cards.first { $0.id == preferred } ?? library.cards.first
    }

    private var recipientHint: String? {
        if !drafts.recipient.isEmpty, smsRecipient(drafts.recipient) == nil { return "收件人要填号码" }
        return card == nil ? "没找到 SIM 卡，现在发不了" : nil
    }

    private var hasDraft: Bool { !drafts.recipient.isEmpty || !drafts.sheet.text.isEmpty }

    var body: some View {
        @Bindable var composer = drafts.sheet
        let recipientLayout = typeSize.isAccessibilitySize
            ? AnyLayout(VStackLayout(alignment: .leading))
            : AnyLayout(HStackLayout())
        Form {
            recipientLayout {
                TextField("收件人", text: $drafts.recipient)
                    .keyboardType(.phonePad)
                    .textContentType(.telephoneNumber)
                Button("从通讯录选择号码", systemImage: "person.crop.circle.badge.plus") { choosingNumber = true }
                    .labelStyle(.iconOnly)
                    .buttonStyle(.borderless)
            }
            .background {
                ContactNumberPicker(isPresented: choosingNumber) { number in
                    if let number { drafts.recipient = number.filter { !"()".contains($0) } }
                    choosingNumber = false
                }
            }
            if let reason = recipientHint {
                Text(reason)
                    .font(.footnote)
                    .foregroundStyle(.secondary)
            }
            if library.cards.count >= 2 {
                Picker("SIM 卡", selection: Binding(
                    get: { card?.id ?? "" }, set: { drafts.cardID = $0 }
                )) {
                    ForEach(library.cards) { card in Text(card.smsLabel).tag(card.id) }
                }
                .pickerStyle(.menu)
                .tint(card.flatMap { library.cardTag(for: $0.id) }.map { Color.card($0.slot) })
            }
            VStack(alignment: .leading, spacing: 6) {
                ComposerFeedback(composer: composer)
                TextField("短信", text: $composer.text, axis: .vertical)
                    .lineLimit(1...6)
                    .accessibilityIdentifier("messageBody")
            }
        }
        .scrollDismissesKeyboard(typeSize.isAccessibilitySize ? .immediately : .interactively)
        .disabled(composer.state == .sending)
        .navigationTitle("写短信")
        .navigationBarTitleDisplayMode(.inline)
        .toolbar {
            ToolbarItem(placement: .cancellationAction) {
                Button("取消") {
                    if hasDraft { confirmsDiscard = true } else { dismiss() }
                }
                .disabled(composer.state == .sending)
            }
            ToolbarItem(placement: .confirmationAction) {
                Button {
                    guard let number = smsRecipient(drafts.recipient), let card else { return }
                    Task { await model.send(to: .init(cardID: card.id, peer: number), newMessage: true, library: library) }
                } label: {
                    if composer.state == .sending { ProgressView() } else { Text("发送") }
                }
                .disabled(!composer.canSend || smsRecipient(drafts.recipient) == nil || card == nil)
                .accessibilityLabel(composer.state == .sending ? "发送中…" : "发送")
            }
        }
        .interactiveDismissDisabled(hasDraft || composer.state == .sending)
        .alert("这条短信先留着吗？", isPresented: $confirmsDiscard) {
            Button("放弃", role: .destructive) {
                confirmsDiscard = false
                drafts.clearSheet()
                dismiss()
            }
            Button("留着", role: .cancel) {
                confirmsDiscard = false
                dismiss()
            }
        }
        .modifier(PageFeedback())
    }
}

private struct ContactNumberPicker: UIViewControllerRepresentable {
    let isPresented: Bool
    let finish: (String?) -> Void

    func makeCoordinator() -> Coordinator { Coordinator(finish: finish) }

    func makeUIViewController(context: Context) -> UIViewController {
        let host = UIViewController()
        host.view.backgroundColor = .clear
        return host
    }

    func updateUIViewController(_ host: UIViewController, context: Context) {
        let coordinator = context.coordinator
        guard isPresented, !coordinator.isPresenting, host.view.window != nil else { return }
        coordinator.isPresenting = true
        let picker = CNContactPickerViewController()
        picker.displayedPropertyKeys = [CNContactPhoneNumbersKey]
        picker.predicateForEnablingContact = NSPredicate(format: "phoneNumbers.@count > 0")
        picker.predicateForSelectionOfContact = NSPredicate(value: false)
        picker.predicateForSelectionOfProperty = NSPredicate(format: "key == %@", CNContactPhoneNumbersKey)
        picker.delegate = coordinator
        host.present(picker, animated: true)
        picker.presentationController?.delegate = coordinator
    }

    final class Coordinator: NSObject, CNContactPickerDelegate, UIAdaptivePresentationControllerDelegate {
        var isPresenting = false
        let finish: (String?) -> Void

        init(finish: @escaping (String?) -> Void) { self.finish = finish }

        func contactPicker(_ picker: CNContactPickerViewController, didSelect property: CNContactProperty) {
            complete((property.value as? CNPhoneNumber)?.stringValue)
        }

        func contactPickerDidCancel(_ picker: CNContactPickerViewController) { complete(nil) }

        func presentationControllerDidDismiss(_ presentationController: UIPresentationController) { complete(nil) }

        private func complete(_ number: String?) {
            guard isPresenting else { return }
            isPresenting = false
            finish(number)
        }
    }
}
