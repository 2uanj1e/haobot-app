import Dispatch
import Network

struct LivePath: Equatable, Sendable {
    let isAvailable: Bool
    let usedInterfaces: Set<NWInterface.InterfaceType>
    let availableInterfaces: Set<String>
    let isExpensive: Bool

    static func updates() -> AsyncStream<LivePath> {
        AsyncStream { continuation in
            let monitor = NWPathMonitor()
            let types: [NWInterface.InterfaceType] = [.wifi, .cellular, .wiredEthernet, .loopback, .other]
            monitor.pathUpdateHandler = { path in
                continuation.yield(LivePath(
                    // A request can bring up an on-demand path in the requiresConnection state.
                    isAvailable: path.status != .unsatisfied,
                    usedInterfaces: Set(types.filter(path.usesInterfaceType)),
                    availableInterfaces: Set(path.availableInterfaces.map { "\($0.type):\($0.name)" }),
                    isExpensive: path.isExpensive
                ))
            }
            continuation.onTermination = { _ in monitor.cancel() }
            monitor.start(queue: DispatchQueue(label: "HandoffKit.LivePath"))
        }
    }
}
