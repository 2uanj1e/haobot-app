import CoreFoundation
import Foundation
import Observation

@MainActor @Observable public final class SettingsStore {
    private enum Resource: String {
        case assistant = "/api/settings/assistant"
        case rules = "/api/settings/notify"
        case events = "/api/events?limit=50"
    }

    private let api: API
    @ObservationIgnored private var rawAssistant: [String: Any]?
    @ObservationIgnored private var rawRules: [String: Any]?
    public private(set) var assistant: AssistantSettings?
    public private(set) var recordingUsage: RecordingUsage?
    @ObservationIgnored private var usageVersion = 0
    public private(set) var rules: [String: Bool]?
    /// Kinds of SMS, and of calls the AI took, left out of the notifications on the web page.
    public private(set) var skippedCategories: [String] = []
    public private(set) var skippedCallCategories: [String] = []
    public private(set) var bark: BarkSettings?
    public private(set) var events: [LogEvent] = []
    public private(set) var notice: String?
    public private(set) var hasLoaded = false
    public private(set) var hasLoadedEvents = false

    @ObservationIgnored private var loadVersion = 0
    @ObservationIgnored private var writeVersions: [Resource: Int] = [:]
    @ObservationIgnored private var writing: Resource?
    @ObservationIgnored private var waiting: [(Resource, CheckedContinuation<Void, Never>)] = []

    public init(api: API) { self.api = api }

    public func clearNotice() { notice = nil }

    public func loadRecordingUsage() async {
        usageVersion += 1
        let version = usageVersion
        if let usage: RecordingUsage = try? await api.get("/api/settings/recordings"),
           !Task.isCancelled, version == usageVersion {
            recordingUsage = usage
        }
    }

    /// Whether new SMS get a kind. Without it every SMS counts as "_unclassified".
    public private(set) var classifiesSMS: Bool?

    /// From the status, as a phone may not read the classifier's own settings.
    public func loadClassifier() async {
        struct Reply: Decodable, Sendable {
            struct Classifier: Decodable, Sendable { let enabled: Bool }
            let classifier: Classifier
        }
        if let reply: Reply = try? await api.get("/api/status"), !Task.isCancelled {
            classifiesSMS = reply.classifier.enabled
        }
    }

    public func recordingPreview(days: Int) async throws -> RecordingPreview {
        let preview: RecordingPreview = try await api.get("/api/settings/recordings?keepDays=\(days)")
        guard preview.keepDays == days else { throw APIError.badData }
        return preview
    }

    @discardableResult
    public func saveRetention(_ days: Int, confirming preview: RecordingPreview? = nil) async -> Bool {
        guard let current = assistant?.keepDays else { return false }
        var change: [String: any Encodable & Sendable] = ["keepDays": days]
        let shortening = RecordingRetention.shortens(from: current, to: days)
        if let preview {
            guard shortening, preview.keepDays == days else { return false }
            change["recordingConfirmation"] = preview.confirmation
        } else if shortening { return false }
        let saved = await save(change)
        if preview != nil { await loadRecordingUsage() }
        return saved
    }

    public func load() async {
        loadVersion += 1
        let version = loadVersion
        async let assistant = read(.assistant, version)
        async let rules = read(.rules, version)
        async let events = read(.events, version)
        let reasons = await [assistant, rules, events]
        guard version == loadVersion, !Task.isCancelled else { return }
        hasLoaded = true
        if let first = reasons.compactMap({ $0 }).first { notice = first }
    }

    /// Only the events. A full load under way goes on.
    public func loadEvents() async {
        if let reason = await read(.events, loadVersion) { notice = reason }
    }

    private func read(_ resource: Resource, _ version: Int) async -> String? {
        let writeVersion = writeVersions[resource]
        func isCurrent() -> Bool {
            !Task.isCancelled && loadVersion == version && writing != resource && writeVersions[resource] == writeVersion
        }
        do {
            let data = try await api.data(resource.rawValue)
            guard isCurrent() else { return nil }
            switch resource {
            case .assistant: try installAssistant(data)
            case .rules: try installRules(data)
            case .events:
                events = try API.decode(data)
                hasLoadedEvents = true
            }
        } catch {
            if isCurrent() { return operationErrorText(error) }
        }
        return nil
    }

    private func jsonObject(_ data: Data) throws -> [String: Any] {
        guard let object = try? JSONSerialization.jsonObject(with: data) as? [String: Any] else {
            throw APIError.badData
        }
        return object
    }

    private func installAssistant(_ data: Data) throws {
        let settings: AssistantSettings = try API.decode(data)
        rawAssistant = try jsonObject(data)
        assistant = settings
    }

    private func installRules(_ data: Data) throws {
        struct NotifyResponse: Decodable { let bark: BarkSettings? }
        guard let object = try jsonObject(data)["rules"] as? [String: Any] else { throw APIError.badData }
        let response: NotifyResponse = try API.decode(data)
        bark = response.bark
        rawRules = object
        skippedCategories = object["skipCategories"] as? [String] ?? []
        skippedCallCategories = object["skipCallCategories"] as? [String] ?? []
        rules = object.compactMapValues { value in
            guard let number = value as? NSNumber, CFGetTypeID(number) == CFBooleanGetTypeID() else { return nil }
            return number.boolValue
        }
    }

    @discardableResult
    public func save(_ change: [String: any Encodable & Sendable]) async -> Bool {
        await beginWrite(.assistant)
        defer { endWrite(.assistant) }
        guard !Task.isCancelled, let rawAssistant else { return false }
        let previous = assistant
        do {
            let patch = try change.mapValues { value in
                let data = try JSONEncoder().encode(value)
                return try JSONSerialization.jsonObject(with: data, options: .fragmentsAllowed)
            }
            let merged = rawAssistant.merging(patch) { _, new in new }
            assistant = try API.decode(JSONSerialization.data(withJSONObject: merged))
            let body = try JSONSerialization.data(withJSONObject: patch)
            try installAssistant(await api.sendJSON("PATCH", Resource.assistant.rawValue, body))
            return true
        } catch {
            assistant = previous
            notice = operationErrorText(error)
            return false
        }
    }

    public func setRule(_ key: String, _ on: Bool) async {
        await beginWrite(.rules)
        defer { endWrite(.rules) }
        guard !Task.isCancelled, let rawRules else { return }
        let previous = rules
        rules?[key] = on
        do {
            var next = rawRules
            next[key] = on
            let body = try JSONSerialization.data(withJSONObject: next)
            try installRules(await api.sendJSON("PUT", Resource.rules.rawValue + "/rules", body))
        } catch {
            rules = previous
            notice = operationErrorText(error)
        }
    }

    public func setBarkSound(_ sound: String, call: Bool) async {
        // Rule writes also return Bark settings. Serialize both against the same snapshot.
        await beginWrite(.rules)
        defer { endWrite(.rules) }
        guard !Task.isCancelled, let previous = bark else { return }
        var next = previous
        if call { next.callSound = sound } else { next.smsSound = sound }
        guard next != previous else { return }
        bark = next
        do {
            let body = ["callSound": next.callSound, "smsSound": next.smsSound]
            let _: OK = try await api.send("PUT", Resource.rules.rawValue + "/bark", body)
        } catch {
            bark = previous
            notice = operationErrorText(error)
        }
    }

    private func beginWrite(_ resource: Resource) async {
        if writing == nil {
            writing = resource
        } else {
            await withCheckedContinuation { waiting.append((resource, $0)) }
        }
    }

    private func endWrite(_ resource: Resource) {
        writeVersions[resource, default: 0] += 1
        if waiting.isEmpty {
            writing = nil
        } else {
            let (next, continuation) = waiting.removeFirst()
            writing = next
            continuation.resume()
        }
    }
}
