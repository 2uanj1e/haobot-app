import Foundation
import Synchronization

public enum APIError: Error, Equatable {
    case unpaired, unreachable, untrusted, lost, rejected(String), badData

    static func transport(_ code: URLError.Code, bytesSent: Int64?) -> APIError {
        switch code {
        case .cannotFindHost, .dnsLookupFailed, .cannotConnectToHost, .secureConnectionFailed,
             .appTransportSecurityRequiresSecureConnection, .dataNotAllowed, .internationalRoamingOff, .callIsActive:
            return .unreachable
        case .notConnectedToInternet where bytesSent == 0: return .unreachable
        case .serverCertificateHasBadDate, .serverCertificateUntrusted, .serverCertificateHasUnknownRoot,
             .serverCertificateNotYetValid: return .untrusted
        default: return .lost
        }
    }
}

private final class RequestProgress: NSObject, URLSessionTaskDelegate {
    private let task = Mutex<URLSessionTask?>(nil)
    var bytesSent: Int64? { task.withLock { $0?.countOfBytesSent } }

    func urlSession(_ session: URLSession, didCreateTask task: URLSessionTask) {
        self.task.withLock { $0 = task }
    }
}

public func operationErrorText(_ error: any Error) -> String? {
    switch error {
    case APIError.unreachable: "连不上家里"
    case APIError.untrusted: "家里的证书过期或不受信任，没有连"
    case APIError.lost: "家里没回应，不知道有没有成功"
    case APIError.rejected(let text): appWording(text)
    case APIError.badData: "家里的回复读不懂，要更新 App 或家里的程序"
    case APIError.unpaired, is CancellationError: nil
    default: "操作没成功，请再试一次"
    }
}

/// The gateway words its refusals for its web page, which has pages and
/// buttons this app has not.
private func appWording(_ refusal: String) -> String {
    switch refusal {
    case "设备未连接", "模组未连接": "卡没连上"
    case "设备未连接，无法发送": "卡没连上，没发出去"
    case "收到这条彩信的设备未连接，无法下载": "收这条彩信的卡没连上，下载不了"
    case "设备已停用，请先在设备页启用", "这张卡已停用，请先在“SIM 卡”页启用": "这张卡已停用，要在网页的「SIM 卡」里启用"
    case "通话已变化，请刷新后重试": "这通电话刚刚变了，请再试一次"
    case "录音保留期限已变，请刷新后再试": "保留时间刚被改过，请再选一次"
    case "请重新确认要删除的录音": "要删的录音刚变了，请再选一次"
    case "未知号码 已经有规则了": "隐藏号码已经有规则了"
    default: refusal
    }
}

public enum Topic: String, Sendable { case status, messages, calls, events }
public enum LiveEvent: Equatable, Sendable { case connected, changed(Topic) }
public struct OK: Decodable, Sendable {}

struct Rows<Element: Decodable>: Decodable {
    let elements: [Element]

    init(from decoder: Decoder) throws {
        var list = try decoder.unkeyedContainer()
        var elements: [Element] = []
        while !list.isAtEnd {
            // Take the element's decoder first so a bad row still advances the list.
            let row = try list.superDecoder()
            if let element = try? Element(from: row) { elements.append(element) }
        }
        self.elements = elements
    }
}

public struct Items<T: Decodable & Sendable>: Decodable, Sendable {
    public let items: [T]

    private enum CodingKeys: CodingKey { case items }

    public init(from decoder: Decoder) throws {
        let fields = try decoder.container(keyedBy: CodingKeys.self)
        items = try fields.decode(Rows<T>.self, forKey: .items).elements
    }
}

/// The gateway's clock as its answers tell it. The phone's own may be minutes
/// off, and a deadline is checked by the gateway.
final class GatewayClock: Sendable {
    private let reading = Mutex<(time: Int64, at: ContinuousClock.Instant)?>(nil)

    /// An answer never arrives before it was sent, so no reading is ahead of
    /// the real time and the largest is the best. After ten minutes any newer
    /// one replaces it: clocks drift, and the gateway's may have been set back.
    func note(_ header: String?, at instant: ContinuousClock.Instant) {
        guard let time = header.flatMap({ Int64($0) }), (0..<1 << 50).contains(time) else { return }
        reading.withLock { best in
            if let best, best.at.duration(to: instant) < .seconds(600), Self.time(best, at: instant) > time { return }
            best = (time, instant)
        }
    }

    func time(at instant: ContinuousClock.Instant) -> Int64? {
        reading.withLock { $0.map { Self.time($0, at: instant) } }
    }

    private static func time(_ reading: (time: Int64, at: ContinuousClock.Instant), at instant: ContinuousClock.Instant) -> Int64 {
        reading.time + Int64(reading.at.duration(to: instant) / .milliseconds(1))
    }
}

public struct API: Sendable {
    let pairing: Pairing
    private let clock = GatewayClock()
    private let session: URLSession
    private let onUnpaired: @Sendable () -> Void

    public init(_ pairing: Pairing, session: URLSession, onUnpaired: @escaping @Sendable () -> Void) {
        self.pairing = pairing
        self.session = session
        self.onUnpaired = onUnpaired
    }

    var serverHost: String? { pairing.server.host() }

    /// UTC milliseconds by the gateway's clock, never later than it shows.
    /// Nil if it is unknown, as with a gateway that does not send its time.
    func gatewayTime(at instant: ContinuousClock.Instant = .now) -> Int64? { clock.time(at: instant) }

    public static func makeSession() -> URLSession {
        let config = URLSessionConfiguration.ephemeral
        config.httpShouldSetCookies = false
        config.httpCookieStorage = nil
        config.urlCredentialStorage = nil
        config.urlCache = nil
        config.requestCachePolicy = .reloadIgnoringLocalCacheData
        config.timeoutIntervalForRequest = 15
        return URLSession(configuration: config)
    }

    public static func decode<T: Decodable>(_ data: Data) throws -> T {
        let decoder = JSONDecoder()
        do {
            // The log endpoint returns its rows directly, without an items envelope.
            if T.self == [LogEvent].self,
               let events = try decoder.decode(Rows<LogEvent>.self, from: data).elements as? T {
                return events
            }
            return try decoder.decode(T.self, from: data)
        } catch { throw APIError.badData }
    }

    public static func pair(_ link: PairingLink, name: String, session: URLSession) async throws -> Pairing {
        do { return try await exchangeCode(link, name: name, session: session) }
        catch let expired as ExpiredPairingCode { throw expired.rejection }
    }

    static func exchangeCode(_ link: PairingLink, name: String, session: URLSession) async throws -> Pairing {
        struct Reply: Decodable { let token: String }
        let req = try request("POST", "/api/app/pair", server: link.server, body: ["code": link.code, "name": name])
        let data = try await response(req, session: session, onUnpaired: {}, pairingCode: true)
        let reply: Reply = try decode(data)
        guard !reply.token.isEmpty else { throw APIError.badData }
        return Pairing(server: link.server, token: reply.token)
    }

    public func get<T: Decodable & Sendable>(_ path: String) async throws -> T {
        try await Self.decode(data(path))
    }

    public func send<T: Decodable & Sendable>(_ method: String, _ path: String,
                                              _ body: (any Encodable & Sendable)? = nil,
                                              timeout: TimeInterval = 15, call: CallScope? = nil) async throws -> T {
        var req = try request(method, path, body: body, timeout: timeout)
        call?.apply(to: &req)
        return try await Self.decode(Self.response(req, session: session, clock: clock, onUnpaired: onUnpaired))
    }

    func audioTask(cardID: String, call: CallScope? = nil) throws -> URLSessionWebSocketTask {
        var request = try request("GET", callPath(cardID) + "audio")
        call?.apply(to: &request)
        request.setValue("1", forHTTPHeaderField: "X-Call-Audio-Errors")
        guard let url = request.url, var parts = URLComponents(url: url, resolvingAgainstBaseURL: false) else {
            throw APIError.badData
        }
        switch parts.scheme?.lowercased() {
        case "https": parts.scheme = "wss"
        #if DEBUG
        // The same plain-http gateways at home that debug pairing allows.
        case "http" where PairingLink.isLocal(parts.host?.lowercased() ?? ""): parts.scheme = "ws"
        #endif
        default: throw APIError.badData
        }
        // Without the rate the gateway sends 8 kHz whatever the call has, and
        // without the codec no more than 16; one from before either sends what
        // it can all the same.
        parts.queryItems = [URLQueryItem(name: "rate", value: "16000")]
        if SocketAudio.canPack { parts.queryItems?.append(URLQueryItem(name: "codec", value: "opus")) }
        guard let socketURL = parts.url else { throw APIError.badData }
        request.url = socketURL
        return session.webSocketTask(with: request)
    }

    func sendJSON(_ method: String, _ path: String, _ body: Data) async throws -> Data {
        var req = try request(method, path)
        req.httpBody = body
        req.setValue("application/json", forHTTPHeaderField: "Content-Type")
        return try await Self.response(req, session: session, clock: clock, onUnpaired: onUnpaired)
    }

    /// With `first`, asks for only that many bytes; a server may still send everything.
    public func data(_ path: String, first count: Int? = nil) async throws -> Data {
        var req = try request("GET", path)
        if let count { req.setValue("bytes=0-\(count - 1)", forHTTPHeaderField: "Range") }
        return try await Self.response(req, session: session, clock: clock, onUnpaired: onUnpaired)
    }

    private static func request(_ method: String, _ path: String, server: URL,
                                body: (any Encodable & Sendable)?, timeout: TimeInterval = 15) throws -> URLRequest {
        guard let url = URL(string: path, relativeTo: server)?.absoluteURL,
              url.scheme == server.scheme, url.host() == server.host(), url.port == server.port,
              url.user() == nil, url.password() == nil else { throw APIError.badData }
        var request = URLRequest(url: url, timeoutInterval: timeout)
        request.httpMethod = method
        if let body {
            request.httpBody = try JSONEncoder().encode(body)
            request.setValue("application/json", forHTTPHeaderField: "Content-Type")
        }
        return request
    }

    private func request(_ method: String, _ path: String, body: (any Encodable & Sendable)? = nil,
                         timeout: TimeInterval = 15) throws -> URLRequest {
        var request = try Self.request(method, path, server: pairing.server, body: body, timeout: timeout)
        request.setValue("Bearer " + pairing.token, forHTTPHeaderField: "Authorization")
        return request
    }

    private static func response(_ request: URLRequest, session: URLSession, clock: GatewayClock? = nil,
                                 onUnpaired: @Sendable () -> Void, pairingCode: Bool = false) async throws -> Data {
        let progress = RequestProgress()
        do {
            let (body, response) = try await session.data(for: request, delegate: progress)
            let arrived = ContinuousClock.now
            try Task.checkCancellation()
            guard let http = response as? HTTPURLResponse else { throw APIError.badData }
            clock?.note(http.value(forHTTPHeaderField: "X-Gateway-Time"), at: arrived)
            do { try validate(http.statusCode, body: body, onUnpaired: onUnpaired) }
            catch let rejection as APIError where pairingCode && http.statusCode == 403 {
                throw ExpiredPairingCode(rejection: rejection)
            }
            return body
        } catch {
            let failure = transportError(error, bytesSent: progress.bytesSent)
            if request.httpMethod == "GET", failure as? APIError == .lost { throw APIError.unreachable }
            throw failure
        }
    }

    private static func validate(_ status: Int, body: Data, onUnpaired: () -> Void) throws {
        guard (200..<300).contains(status) else {
            struct Problem: Decodable {
                let code: String?
                let error: String?
            }
            let problem = try? JSONDecoder().decode(Problem.self, from: body)
            if status == 401, problem?.code == "phone_removed" {
                onUnpaired()
                throw APIError.unpaired
            }
            if let text = problem?.error, !text.isEmpty { throw APIError.rejected(text) }
            throw APIError.rejected("家里的号码托管出错了（\(status)）")
        }
    }

    private static func transportError(_ error: any Error, bytesSent: Int64?) -> any Error {
        if Task.isCancelled || error is CancellationError { return CancellationError() }
        guard let error = error as? URLError else { return error }
        return APIError.transport(error.code, bytesSent: bytesSent)
    }

    public func events() -> AsyncThrowingStream<LiveEvent, any Error> {
        AsyncThrowingStream { continuation in
            let reader = Task {
                let progress = RequestProgress()
                do {
                    let request = try request("GET", "/api/stream", timeout: 40)
                    let (bytes, response) = try await session.bytes(for: request, delegate: progress)
                    defer { bytes.task.cancel() }
                    try await withTaskCancellationHandler {
                        try Task.checkCancellation()
                        guard let http = response as? HTTPURLResponse else { throw APIError.badData }
                        clock.note(http.value(forHTTPHeaderField: "X-Gateway-Time"), at: .now)
                        if http.statusCode != 200 {
                            var body = Data()
                            for try await byte in bytes { body.append(byte) }
                            try Self.validate(http.statusCode, body: body, onUnpaired: onUnpaired)
                            throw APIError.badData
                        }
                        continuation.yield(.connected)
                        for try await line in bytes.lines {
                            guard line.hasPrefix("event: "), let topic = Topic(rawValue: String(line.dropFirst(7))) else {
                                continue
                            }
                            continuation.yield(.changed(topic))
                        }
                        throw APIError.lost
                    } onCancel: { bytes.task.cancel() }
                } catch {
                    continuation.finish(throwing: Self.transportError(error, bytesSent: progress.bytesSent))
                }
            }
            continuation.onTermination = { _ in reader.cancel() }
        }
    }
}
