import Foundation
import Observation

public struct CallRules: Codable, Sendable, Equatable {
    public enum Action: String, Codable, Sendable { case ring, assistant, hangup }

    public struct Rule: Codable, Sendable, Equatable {
        public var number: String, action: Action, note: String

        public init(number: String, action: Action, note: String) {
            self.number = number
            self.action = action
            self.note = note
        }
    }

    public struct Quiet: Codable, Sendable, Equatable {
        public var enabled: Bool, from: String, to: String
        public var override: String?, source: String?, until: String?

        public init(enabled: Bool, from: String, to: String) {
            self.enabled = enabled
            self.from = from
            self.to = to
        }
    }

    public var rules: [Rule], quiet: Quiet, decline: String

    public init(rules: [Rule], quiet: Quiet, decline: String) {
        self.rules = rules
        self.quiet = quiet
        self.decline = decline
    }

    public struct QuietState: Sendable, Equatable {
        public enum Source: Sendable { case manual, focus, schedule }
        public let source: Source
        public let until: Date?
    }

    public func isQuiet(_ now: Date) -> Bool { quietState(now) != nil }

    public func quietState(_ now: Date) -> QuietState? {
        if quiet.override == "on" {
            let until = quiet.until.flatMap(goTime)
            if (quiet.until ?? "").isEmpty || until.map({ $0 > now }) == true {
                return QuietState(source: quiet.source == "focus" ? .focus : .manual, until: until)
            }
        }
        guard quiet.enabled else { return nil }
        var calendar = Calendar(identifier: .gregorian)
        calendar.timeZone = TimeZone(identifier: "Asia/Shanghai")!
        let hm = String(format: "%02d:%02d", calendar.component(.hour, from: now), calendar.component(.minute, from: now))
        let active = quiet.from > quiet.to ? hm >= quiet.from || hm < quiet.to : hm >= quiet.from && hm < quiet.to
        guard active, let hour = Int(quiet.to.prefix(2)), let minute = Int(quiet.to.suffix(2)) else { return nil }
        let end = calendar.nextDate(after: now, matching: DateComponents(hour: hour, minute: minute), matchingPolicy: .nextTime)
        return QuietState(source: .schedule, until: end)
    }
}

extension API {
    // Shortcuts can run before there is a UI session. Read the current pairing
    // on every invocation and leave pairing changes to the foreground session.
    public static func setFocusQuiet(_ on: Bool, store: any PairingStore, session: URLSession) async throws {
        guard let pairing = try store.load() else { throw APIError.unpaired }
        let api = API(pairing, session: session, onUnpaired: {})
        _ = try await api.setQuietNow(on, source: .focus)
    }

    fileprivate enum QuietSource: String, Encodable { case focus, manual }

    fileprivate func setQuietNow(_ on: Bool, source: QuietSource) async throws -> CallRules {
        struct Change: Encodable {
            let on: Bool
            let until = "" // The gateway supplies the 16-hour limit for Focus.
            let source: QuietSource
        }
        return try await send("PUT", "/api/call-rules/quiet-now", Change(on: on, source: source))
    }
}

@MainActor @Observable public final class CallRulesStore {
    public private(set) var rules: CallRules?
    public private(set) var notice: String?
    private let api: API
    private let path = "/api/settings/calls"
    @ObservationIgnored private var revision = 0
    @ObservationIgnored private var lastSave: Task<Void, Never>?

    public init(api: API) { self.api = api }

    public func load() async {
        guard lastSave == nil else { return }
        revision += 1
        let current = revision
        do {
            let loaded: CallRules = try await api.get(path)
            guard current == revision else { return }
            rules = loaded
            notice = nil
        } catch {
            if current == revision { notice = operationErrorText(error) }
        }
    }

    public func save(_ new: CallRules) async {
        await enqueue {
            self.rules = new
            // A concurrent automation owns the override. Only write the schedule
            // here so an older editor cannot undo a Focus change.
            var edit = new
            edit.quiet = .init(enabled: new.quiet.enabled, from: new.quiet.from, to: new.quiet.to)
            return try await self.api.send("PUT", self.path, edit)
        }
    }

    public func setQuietNow(_ on: Bool) async {
        await enqueue { try await self.api.setQuietNow(on, source: .manual) }
    }

    private func enqueue(_ operation: @escaping @MainActor () async throws -> CallRules) async {
        revision += 1
        let current = revision
        let predecessor = lastSave
        let write = Task {
            await predecessor?.value
            let previous = rules
            notice = nil
            do { rules = try await operation() }
            catch {
                rules = previous
                notice = operationErrorText(error)
            }
        }
        lastSave = write
        await write.value
        if revision == current { lastSave = nil }
    }
}
