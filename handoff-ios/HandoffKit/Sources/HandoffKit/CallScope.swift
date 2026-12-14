import Foundation

public struct CallScope: Sendable {
    let generation: String?
    let operation: String?
    let state: String
    let stream: String

    func apply(to request: inout URLRequest) {
        request.setValue(stream, forHTTPHeaderField: "X-Call-Stream")
        request.setValue(generation, forHTTPHeaderField: "X-Call-Generation")
        request.setValue(operation, forHTTPHeaderField: "X-Call-Operation")
        request.setValue(state, forHTTPHeaderField: "X-Call-State")
    }
}

public struct SpeakerRoute: Sendable {
    public enum Output: Sendable { case speaker, receiver, accessory, interrupted }
    public enum Change: Sendable { case snapshot, configuration, override(previous: Output?), external }

    private struct Request: Sendable {
        let expires: ContinuousClock.Instant
        var reconfigured = false
    }
    private var request: Request?
    private var output: Output = .interrupted
    public var speaker: Bool { output == .speaker }
    public var monitorProximity: Bool { output == .receiver }
    public init() {}

    // Only a fresh receiver -> speaker tap can survive a graph rebuild.
    // Turning speaker off releases the override and leaves routing to iOS.
    public mutating func beginToggle(at now: ContinuousClock.Instant = .now) -> Bool {
        request = output == .receiver ? Request(expires: now + .seconds(1)) : nil
        return !speaker
    }

    public mutating func cancelRequest() { request = nil }

    // A temporary teardown is distinct from a session interruption.
    public mutating func graphStopped() { output = .interrupted }

    public mutating func observe(_ output: Output, change: Change = .snapshot) {
        self.output = output
        guard output == .receiver || output == .speaker else {
            request = nil
            return
        }
        switch change {
        case .snapshot: break
        case .configuration: request?.reconfigured = true
        case .external: request = nil
        case .override(let previous):
            // iOS doesn't identify the sender. Only our expected transition
            // can be an acknowledgement. A CallKit override takes precedence.
            if previous != .receiver || output != .speaker { request = nil }
        }
    }

    // Consume before calling AVAudioSession: the retry can itself change the graph.
    public mutating func takeSpeakerRetry(at now: ContinuousClock.Instant = .now) -> Bool {
        guard let request, now < request.expires else {
            self.request = nil
            return false
        }
        guard request.reconfigured, output == .receiver else { return false }
        self.request = nil
        return true
    }
}
