import Foundation
import Observation

/// Whether forwarding was tried on the owner's SIM and found not to use mobile data.
/// Until then only the simulated backend on this Mac may be asked.
private let forwardingTried = false

public func trimmedCardName(_ name: String) -> String? {
    let trimmed = name.trimmingCharacters(in: .whitespacesAndNewlines)
    return (1...24).contains(trimmed.unicodeScalars.count) ? trimmed : nil
}

public func forwardingNumber(_ text: String) -> String? {
    let trimmed = text.trimmingCharacters(in: .whitespacesAndNewlines)
    guard let number = smsRecipient(trimmed.filter { !"()".contains($0) }) else { return nil }
    let digits = number.dropFirst(number.hasPrefix("+") ? 1 : 0)
    return (3...20).contains(digits.count) ? number : nil
}

@MainActor @Observable public final class CardStore {
    public enum Forward: Equatable, Sendable { case notAsked, asking, loaded([Forwarding]), failed(String) }

    private struct CardAssistant: Codable { let enabled: Bool }
    private struct LineChange: Encodable { let line: VoiceLine }
    private struct ForwardChange: Encodable { let reason: Int, enabled: Bool, number: String }

    private let api: API
    private let cardPath: String
    private let settingsPath = "/api/settings/assistant"
    private let carrierTimeout: TimeInterval = 125
    private var forwardPath: String { cardPath + "/forwarding" }

    public var canAskForwarding: Bool { forwardingTried || api.serverHost == "127.0.0.1" }

    public private(set) var forward: Forward = .notAsked
    public private(set) var assistantOn: Bool?
    public private(set) var assistant: AssistantSettings?
    public private(set) var hasLoaded = false
    public private(set) var notice: String?
    public private(set) var pendingName: String?
    public private(set) var savingSwitch = false
    public private(set) var savingDelay = false
    public private(set) var renaming = false
    public private(set) var switchingLine = false
    // A GET already in flight must not undo a later edit or refresh.
    @ObservationIgnored private var switchRevision = 0
    @ObservationIgnored private var settingsRevision = 0

    public init(api: API, cardID: String) {
        self.api = api
        let allowed = CharacterSet.alphanumerics.union(CharacterSet(charactersIn: "-._~"))
        cardPath = "/api/devices/" + cardID.addingPercentEncoding(withAllowedCharacters: allowed)!
    }

    public func clearNotice() { notice = nil }

    public func load() async {
        async let switchError = loadSwitch()
        async let settingsError = loadSettings()
        let reasons = await [switchError, settingsError].compactMap { $0 }
        if let first = reasons.first {
            notice = reasons.last == first ? first : reasons.joined(separator: "\n")
        }
        if !Task.isCancelled { hasLoaded = true }
    }

    private func loadSwitch() async -> String? {
        switchRevision += 1
        let revision = switchRevision
        do {
            let reply: CardAssistant = try await api.get(cardPath + "/assistant")
            if revision == switchRevision, !savingSwitch { assistantOn = reply.enabled }
        } catch {
            guard revision == switchRevision, !savingSwitch, !Task.isCancelled else { return nil }
            return operationErrorText(error)
        }
        return nil
    }

    private func loadSettings() async -> String? {
        settingsRevision += 1
        let revision = settingsRevision
        do {
            let reply: AssistantSettings = try await api.get(settingsPath)
            if revision == settingsRevision, !savingDelay { assistant = reply }
        } catch {
            guard revision == settingsRevision, !savingDelay, !Task.isCancelled else { return nil }
            return operationErrorText(error)
        }
        return nil
    }

    public func setAssistant(on: Bool) async {
        guard !savingSwitch, on != assistantOn else { return }
        let previous = assistantOn
        savingSwitch = true
        defer { savingSwitch = false; switchRevision += 1 }
        switchRevision += 1
        assistantOn = on
        do {
            let _: OK = try await api.send("PUT", cardPath + "/assistant", CardAssistant(enabled: on))
        } catch {
            assistantOn = previous
            notice = operationErrorText(error)
        }
    }

    public func setRingDelay(_ seconds: Int) async {
        guard !savingDelay, let previous = assistant, seconds != previous.ringDelaySec else { return }
        savingDelay = true
        defer { savingDelay = false; settingsRevision += 1 }
        settingsRevision += 1
        assistant?.ringDelaySec = seconds
        do {
            assistant = try await api.send("PATCH", settingsPath, ["ringDelaySec": seconds])
        } catch {
            assistant = previous
            notice = operationErrorText(error)
        }
    }

    /// Moves the card's calls to the host or the module, or tries the same line again.
    /// True once the server is at it; the card's status tells the rest.
    public func setLine(_ line: VoiceLine) async -> Bool {
        guard !switchingLine else { return false }
        switchingLine = true
        defer { switchingLine = false }
        do {
            let _: OK = try await api.send("PUT", cardPath + "/voice-line", LineChange(line: line), timeout: 30)
            return true
        } catch {
            notice = operationErrorText(error)
            return false
        }
    }

    public func rename(_ name: String) async {
        guard !renaming else { return }
        guard let trimmed = trimmedCardName(name) else {
            notice = "名称不能为空，且不超过 24 个字"
            return
        }
        renaming = true
        defer { renaming = false }
        let previous = pendingName
        pendingName = trimmed
        do {
            let _: OK = try await api.send("PATCH", cardPath, ["name": trimmed])
        } catch {
            pendingName = previous
            notice = operationErrorText(error)
        }
    }

    public func receivedName(_ name: String) {
        if name == pendingName || !renaming { pendingName = nil }
    }

    public func askForwarding() async {
        guard canAskForwarding, forward != .asking else { return }
        forward = .asking
        await readForwarding()
    }

    public func setForwarding(_ reason: Int, on: Bool, number: String) async {
        guard canAskForwarding, forward != .asking else { return }
        guard let destination = on ? forwardingNumber(number) : "" else {
            forward = .failed("号码格式不正确，只能包含数字，国际号码以 + 开头")
            return
        }
        forward = .asking
        do {
            let change = ForwardChange(reason: reason, enabled: on, number: destination)
            let _: OK = try await api.send("PUT", forwardPath, change, timeout: carrierTimeout)
            await readForwarding()
        } catch {
            forward = operationErrorText(error).map(Forward.failed) ?? .notAsked
        }
    }

    private func readForwarding() async {
        do {
            let reply: Items<Forwarding> = try await api.send("GET", forwardPath, timeout: carrierTimeout)
            forward = .loaded(reply.items)
        } catch {
            forward = operationErrorText(error).map(Forward.failed) ?? .notAsked
        }
    }
}
