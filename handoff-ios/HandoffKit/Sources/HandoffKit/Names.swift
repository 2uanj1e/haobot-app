import Foundation
import Observation

@MainActor @Observable public final class NameBook {
    private var contacts: [String: String] = [:]

    public init() {}

    public func set(_ people: [(name: String, numbers: [String])]) {
        var names: [String: String] = [:]
        for person in people where !person.name.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty {
            for number in person.numbers {
                let key = phoneKey(number)
                if !key.isEmpty && names[key] == nil { names[key] = person.name }
            }
        }
        contacts = names
    }

    public func name(_ number: String, server: String?) -> String {
        if let name = contacts[phoneKey(number)] { return name }
        if let server, !server.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty { return server }
        return phoneText(number)
    }
}
