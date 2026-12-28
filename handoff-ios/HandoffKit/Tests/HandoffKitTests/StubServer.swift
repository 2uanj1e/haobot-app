import Foundation
import Synchronization
import Testing

final class StubServer: Sendable {
    enum Step: Sendable {
        case headers(Int, [String: String] = [:]), bytes(Data), failure(URLError.Code), end
    }

    private struct State {
        var replies: [AsyncStream<Step>] = []
        var requests: [URLRequest] = []
        var stops = 0
    }

    private static let hosts = Mutex<[String: StubServer]>([:])
    // These ports distinguish parallel URLProtocol stubs. No socket is opened.
    private static let loopbackPort = Mutex(49152)
    private static func address(_ url: URL) -> String { "\(url.host ?? ""):\(url.port ?? 0)" }

    private let state = Mutex(State())
    let url: URL
    let session: URLSession

    init(loopback: Bool = false) {
        if loopback {
            let port = Self.loopbackPort.withLock { port in
                port += 1
                return port
            }
            url = URL(string: "http://127.0.0.1:\(port)")!
        } else {
            url = URL(string: "https://\(UUID().uuidString.lowercased()).invalid")!
        }
        let config = URLSessionConfiguration.ephemeral
        config.protocolClasses = [StubProtocol.self]
        session = URLSession(configuration: config)
        Self.hosts.withLock { $0[Self.address(url)] = self }
    }

    func close() {
        // Not invalidated: a stream reader that only now gets to run may still
        // open its request, which an invalidated session answers with a crash.
        session.getAllTasks { $0.forEach { $0.cancel() } }
        Self.hosts.withLock { $0[Self.address(url)] = nil }
    }

    var requests: [URLRequest] { state.withLock { $0.requests } }
    var stops: Int { state.withLock { $0.stops } }

    @discardableResult
    func exchange() -> AsyncStream<Step>.Continuation {
        let (stream, writer) = AsyncStream<Step>.makeStream()
        state.withLock { $0.replies.append(stream) }
        return writer
    }

    func reply(_ status: Int = 200, _ body: String = "{}", headers: [String: String] = [:]) {
        let writer = exchange()
        writer.yield(.headers(status, headers))
        writer.yield(.bytes(Data(body.utf8)))
        writer.yield(.end)
        writer.finish()
    }

    func fail(_ code: URLError.Code) {
        let writer = exchange()
        writer.yield(.failure(code))
        writer.finish()
    }

    private final class StubProtocol: URLProtocol, @unchecked Sendable {
        private var delivery: Task<Void, Never>?
        private var server: StubServer?

        override class func canInit(with request: URLRequest) -> Bool { true }
        override class func canonicalRequest(for request: URLRequest) -> URLRequest { request }

        override func startLoading() {
            server = hosts.withLock { $0[StubServer.address(request.url!)] }
            let reply = server?.state.withLock { state -> AsyncStream<Step>? in
                state.requests.append(request)
                return state.replies.isEmpty ? nil : state.replies.removeFirst()
            }
            guard let reply else {
                // A test that is over may leave a stream trying to reconnect.
                if server != nil { Issue.record("Unexpected request to the stub server: \(request.url?.path ?? "")") }
                client?.urlProtocol(self, didFailWithError: URLError(.resourceUnavailable))
                return
            }
            delivery = Task {
                for await step in reply {
                    guard !Task.isCancelled else { return }
                    switch step {
                    case .headers(let status, let extra):
                        let type = request.url?.path == "/api/stream" && status == 200
                            ? "text/event-stream" : "application/json"
                        let response = HTTPURLResponse(url: request.url!, statusCode: status,
                                                       httpVersion: "HTTP/1.1",
                                                       headerFields: extra.merging(["Content-Type": type]) { $1 })!
                        client?.urlProtocol(self, didReceive: response, cacheStoragePolicy: .notAllowed)
                    case .bytes(let data):
                        client?.urlProtocol(self, didLoad: data)
                    case .failure(let code):
                        client?.urlProtocol(self, didFailWithError: URLError(code))
                        return
                    case .end:
                        client?.urlProtocolDidFinishLoading(self)
                        return
                    }
                }
            }
        }

        override func stopLoading() {
            delivery?.cancel()
            server?.state.withLock { $0.stops += 1 }
        }
    }
}

@MainActor
func waitUntil(sourceLocation: SourceLocation = #_sourceLocation, _ condition: () -> Bool) async throws {
    let clock = ContinuousClock()
    let deadline = clock.now + .seconds(5)
    while !condition() {
        try #require(clock.now < deadline, "Timed out waiting for test condition", sourceLocation: sourceLocation)
        try await Task.sleep(for: .milliseconds(2))
    }
}

let removedPhoneBody = #"{"code":"phone_removed","error":"这台手机已被移除，请重新扫码"}"#
