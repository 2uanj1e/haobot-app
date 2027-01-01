import Contacts
import Foundation
import HandoffKit
import Observation

@MainActor @Observable final class ContactsLoader {
    private static let preference = "showContactNames"
    private let names: NameBook
    private var wantsNames = UserDefaults.standard.bool(forKey: preference)
    private var status = CNContactStore.authorizationStatus(for: .contacts)
    private(set) var requesting = false
    @ObservationIgnored private var revision = 0

    var enabled: Bool { wantsNames && allowed }
    var denied: Bool { status == .denied || status == .restricted }
    private var allowed: Bool { status == .authorized || status == .limited }

    init(names: NameBook) { self.names = names }

    func setEnabled(_ on: Bool) async throws {
        guard !requesting else { return }
        status = CNContactStore.authorizationStatus(for: .contacts)
        if on && status == .notDetermined {
            requesting = true
            defer { requesting = false }
            _ = try? await CNContactStore().requestAccess(for: .contacts)
            status = CNContactStore.authorizationStatus(for: .contacts)
        }
        wantsNames = on
        UserDefaults.standard.set(wantsNames, forKey: Self.preference)
        try await refresh()
    }

    func refresh() async throws {
        revision += 1
        let version = revision
        status = CNContactStore.authorizationStatus(for: .contacts)
        guard enabled else {
            names.set([])
            return
        }
        do {
            let people = try await Self.readPeople()
            guard version == revision, !Task.isCancelled else { return }
            status = CNContactStore.authorizationStatus(for: .contacts)
            names.set(enabled ? people : [])
        } catch {
            guard version == revision, !Task.isCancelled else { return }
            status = CNContactStore.authorizationStatus(for: .contacts)
            names.set([])
            if enabled { throw APIError.rejected("没读到通讯录，先显示号码") }
        }
    }

    @concurrent private static func readPeople() async throws -> [(name: String, numbers: [String])] {
        let keys: [any CNKeyDescriptor] = [
            CNContactFormatter.descriptorForRequiredKeys(for: .fullName),
            CNContactOrganizationNameKey as NSString, CNContactPhoneNumbersKey as NSString
        ]
        var people: [(name: String, numbers: [String])] = []
        try CNContactStore().enumerateContacts(with: CNContactFetchRequest(keysToFetch: keys)) { contact, stop in
            if Task.isCancelled {
                stop.pointee = true
                return
            }
            let name = CNContactFormatter.string(from: contact, style: .fullName)?
                .trimmingCharacters(in: .whitespacesAndNewlines) ?? ""
            let numbers = contact.phoneNumbers.map { $0.value.stringValue }
            people.append((name.isEmpty ? contact.organizationName : name, numbers))
        }
        return people
    }
}
