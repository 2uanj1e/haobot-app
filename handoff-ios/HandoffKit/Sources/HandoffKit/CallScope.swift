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

// Route changes (including CallKit controls) supersede any local request.
// A graph restart must not reapply an old speaker override.
public struct SpeakerRoute: Sendable {
    public enum Output: Sendable { case speaker, receiver, accessory, interrupted }
    private var output: Output = .interrupted
    public var speaker: Bool { output == .speaker }
    public var monitorProximity: Bool { output == .receiver }
    public init() {}
    public mutating func observe(_ output: Output) { self.output = output }
}
