import ContactsUI
import HandoffKit
import SwiftUI

struct ComposeView: View {
    @Environment(AppModel.self) private var model
    @Environment(\.dynamicTypeSize) private var typeSize
    /// The symbol's own empty side, which shows where it stands below the text field.
    @ScaledMetric(relativeTo: .body) private var symbolMargin = 1.0
    @Environment(\.dismiss) private var dismiss
    @AppStorage("lastMessageCardID") private var lastCardID = ""
    @Bindable var drafts: MessageDrafts
    @State private var choosingNumber = false
    @State private var confirmsDiscard = false
    /// Settled when the page opens, so the card never changes by itself while someone writes.
    @State private var firstChoice: String?
    @FocusState private var writesRecipient: Bool
    let library: Library

    private var card: Card? {
        library.cards.first { $0.id == drafts.cardID } ?? library.cards.first { $0.id == firstChoice } ?? library.cards.first
    }

    /// Whom the number belongs to, or that it is none.
    private var recipientNote: String? {
        guard !drafts.recipient.isEmpty else { return nil }
        guard let number = smsRecipient(drafts.recipient) else { return "只能填号码，或从通讯录选" }
        let name = model.names.name(number, server: nil)
        return name == phoneText(number) ? drafts.pickedName : name
    }

    /// Only a word of warning: the status may be a few seconds old.
    private var cardIssue: String? {
        guard !model.isOffline else { return nil }
        guard let card else { return library.hasStatus ? "没找到 SIM 卡，现在发不了" : nil }
        return card.smsIssue(named: library.cards.count >= 2)
    }

    private var hasDraft: Bool { !drafts.recipient.isEmpty || !drafts.sheet.text.isEmpty }

    var body: some View {
        let composer = drafts.sheet
        let recipientLayout = typeSize.isAccessibilitySize
            ? AnyLayout(VStackLayout(alignment: .leading))
            : AnyLayout(HStackLayout())
        VStack(spacing: 0) {
            Form {
                Section {
                    VStack(alignment: .leading, spacing: 4) {
                        recipientLayout {
                            TextField("收件人", text: $drafts.recipient)
                                .keyboardType(.phonePad)
                                .textContentType(.telephoneNumber)
                                .focused($writesRecipient)
                            Button("从通讯录选择号码", systemImage: "plus.circle") { choosingNumber = true }
                                .labelStyle(.iconOnly)
                                .buttonStyle(.borderless)
                                .padding(.leading, typeSize.isAccessibilitySize ? -symbolMargin : 0)
                        }
                        if let recipientNote {
                            Text(verbatim: recipientNote)
                                .font(.footnote)
                                .foregroundStyle(.secondary)
                        }
                    }
                    .background {
                        ContactNumberPicker(isPresented: choosingNumber) { picked in
                            if let picked { drafts.pick(picked.number.filter { !"()".contains($0) }, name: picked.name) }
                            choosingNumber = false
                        }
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
                } footer: {
                    if let cardIssue { Text(verbatim: cardIssue) }
                }
            }
            .scrollDismissesKeyboard(typeSize.isAccessibilitySize ? .immediately : .interactively)
            .modifier(PageFeedback(offline: "连不上家里，现在发不了"))
            ThreadInputBar(composer: composer, ready: smsRecipient(drafts.recipient) != nil && card != nil, send: {
                guard let number = smsRecipient(drafts.recipient), let card else { return }
                Task { await model.send(to: .init(cardID: card.id, peer: number), newMessage: true, library: library) }
            })
        }
        .background(Color(uiColor: .systemGroupedBackground))
        .disabled(composer.state == .sending)
        .task { if drafts.recipient.isEmpty { writesRecipient = true } }
        .onChange(of: library.cards.isEmpty, initial: true) {
            let last = library.cards.first { $0.id == lastCardID }
            firstChoice = (last ?? library.cards.first { $0.smsIssue(named: false) == nil })?.id
        }
        .navigationTitle("写短信")
        .navigationBarTitleDisplayMode(.inline)
        .toolbar {
            ToolbarItem(placement: .cancellationAction) {
                Button("取消") {
                    if hasDraft { confirmsDiscard = true } else { dismiss() }
                }
                .disabled(composer.state == .sending)
            }
        }
        .interactiveDismissDisabled(composer.state == .sending)
        .alert("保留草稿？", isPresented: $confirmsDiscard) {
            Button("保留") {
                confirmsDiscard = false
                dismiss()
            }
            Button("删除", role: .destructive) {
                confirmsDiscard = false
                drafts.clearSheet()
                dismiss()
            }
            Button("继续写", role: .cancel) {}
        }
    }
}

private struct ContactNumberPicker: UIViewControllerRepresentable {
    typealias Picked = (number: String, name: String)
    let isPresented: Bool
    let finish: (Picked?) -> Void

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
        // With a single number a tap on the name is enough. With more, it opens the contact to choose one.
        picker.predicateForSelectionOfContact = NSPredicate(format: "phoneNumbers.@count == 1")
        picker.predicateForSelectionOfProperty = NSPredicate(format: "key == %@", CNContactPhoneNumbersKey)
        picker.delegate = coordinator
        host.present(picker, animated: true)
        picker.presentationController?.delegate = coordinator
    }

    final class Coordinator: NSObject, CNContactPickerDelegate, UIAdaptivePresentationControllerDelegate {
        var isPresenting = false
        let finish: (Picked?) -> Void

        init(finish: @escaping (Picked?) -> Void) { self.finish = finish }

        func contactPicker(_ picker: CNContactPickerViewController, didSelect contact: CNContact) {
            let number = contact.isKeyAvailable(CNContactPhoneNumbersKey) ? contact.phoneNumbers.first?.value : nil
            complete(number, of: contact)
        }

        func contactPicker(_ picker: CNContactPickerViewController, didSelect property: CNContactProperty) {
            complete(property.value as? CNPhoneNumber, of: property.contact)
        }

        func contactPickerDidCancel(_ picker: CNContactPickerViewController) { complete(nil) }

        func presentationControllerDidDismiss(_ presentationController: UIPresentationController) { complete(nil) }

        private func complete(_ number: CNPhoneNumber?, of contact: CNContact) {
            complete(number.map { (number: $0.stringValue, name: name(of: contact)) })
        }

        private func complete(_ picked: Picked?) {
            guard isPresenting else { return }
            isPresenting = false
            finish(picked)
        }

        /// Reading a field that the system left out would end the app.
        private func name(of contact: CNContact) -> String {
            if contact.areKeysAvailable([CNContactFormatter.descriptorForRequiredKeys(for: .fullName)]),
               let name = CNContactFormatter.string(from: contact, style: .fullName) { return name }
            return contact.isKeyAvailable(CNContactOrganizationNameKey) ? contact.organizationName : ""
        }
    }
}
