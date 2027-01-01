import Foundation
import Synchronization
import Testing
@testable import HandoffKit

func pairingURL(_ server: String, code: String = "abc") -> URL {
    var parts = URLComponents(string: "phonehandoff://pair")!
    parts.queryItems = [.init(name: "server", value: server), .init(name: "code", value: code)]
    return parts.url!
}

@Test func pairingLinks() throws {
    func link(_ server: String, loopback: Bool = false) throws -> PairingLink {
        try PairingLink(pairingURL(server), allowLocalHTTP: loopback)
    }
    #expect(try link("https://example.com:19081").server.absoluteString == "https://example.com:19081")
    #expect(throws: PairingLinkError.needsHTTPS) { try link("http://example.com") }
    #expect(throws: PairingLinkError.needsDomain) { try link("https://192.168.1.2:9081") }
    #expect(throws: PairingLinkError.needsHTTPS) { try link("http://127.0.0.1:9191") }
    #expect(try link("http://127.0.0.1:9191", loopback: true).code == "abc")
    #expect(throws: PairingLinkError.notOurs) {
        try PairingLink(URL(string: "https://example.com/?code=abc")!, allowLocalHTTP: true)
    }
    #expect(throws: PairingLinkError.needsDomain) { try link("https://[::1]") }
    #expect(throws: PairingLinkError.needsHTTPS) { try link("http://example.com", loopback: true) }
    #expect(throws: PairingLinkError.notOurs) {
        try PairingLink(pairingURL("https://example.com", code: ""), allowLocalHTTP: false)
    }
}

extension StubServer {
    var pairing: Pairing { Pairing(server: url, token: "test-only") }
    var api: API { API(pairing, session: session, onUnpaired: {}) }
}

@Test func errors() async throws {
    let server = StubServer()
    defer { server.close() }
    let unauthorized = Mutex(0)
    let api = API(server.pairing, session: server.session) { unauthorized.withLock { $0 += 1 } }
    func expectError(_ expected: APIError) async {
        await #expect(throws: expected) { () -> OK in try await api.get("/api/status") }
    }
    server.reply(401, removedPhoneBody)
    await expectError(.unpaired)
    server.reply(403, #"{"error":"不行"}"#)
    await expectError(.rejected("不行"))
    server.reply(503, "no response")
    await expectError(.rejected("家里的号码托管出错了（503）"))
    server.reply(500, #"{"error":""}"#)
    await expectError(.rejected("家里的号码托管出错了（500）"))
    for code: URLError.Code in [.notConnectedToInternet, .cannotConnectToHost] {
        server.fail(code)
        await expectError(.unreachable)
    }
    for code: URLError.Code in [.timedOut, .networkConnectionLost] {
        server.fail(code)
        await expectError(.unreachable)
        server.fail(code)
        await #expect(throws: APIError.lost) { () -> OK in try await api.send("POST", "/api/messages/send") }
    }
    server.reply(200, "not json")
    await expectError(.badData)
    #expect(unauthorized.withLock { $0 } == 1)
}

@Test func requests() async throws {
    let server = StubServer()
    defer { server.close() }
    let session = API.makeSession()
    defer { session.invalidateAndCancel() }
    #expect(session.configuration.httpCookieStorage == nil)
    #expect(!session.configuration.httpShouldSetCookies)
    #expect(session.configuration.urlCache == nil)
    #expect(session.configuration.timeoutIntervalForRequest == 15)

    server.reply(200, #"{"token":"test-only"}"#)
    let link = try PairingLink(pairingURL(server.url.absoluteString), allowLocalHTTP: false)
    #expect(try await API.pair(link, name: "Test phone", session: server.session) == server.pairing)
    let pairRequest = try #require(server.requests.first)
    #expect(pairRequest.url?.path == "/api/app/pair")
    #expect(pairRequest.httpMethod == "POST")
    #expect(pairRequest.value(forHTTPHeaderField: "Authorization") == nil)
    #expect(pairRequest.value(forHTTPHeaderField: "Content-Type") == "application/json")
    #expect(pairRequest.timeoutInterval == 15)
    let body = try #require(try JSONSerialization.jsonObject(with: requestBody(pairRequest)) as? [String: String])
    #expect(body == ["code": "abc", "name": "Test phone"])

    server.reply(200, "raw data")
    let path = "/api/contacts/a%2Fb/avatar?rev=x%2By"
    #expect(try await server.api.data(path) == Data("raw data".utf8))
    let raw = try #require(server.requests.last)
    #expect(raw.url?.absoluteString == server.url.absoluteString + path)
    #expect(raw.value(forHTTPHeaderField: "Authorization") == "Bearer test-only")
    #expect(raw.timeoutInterval == 15)
    await #expect(throws: APIError.badData) { try await server.api.data("//other.invalid/avatar") }
    #expect(server.requests.count == 2)
    server.reply()
    let _: OK = try await server.api.send("PATCH", "/api/settings/assistant", ["enabled": false], timeout: 8)
    let patch = try #require(server.requests.last)
    #expect(patch.httpMethod == "PATCH")
    #expect(patch.timeoutInterval == 8)
    #expect(patch.value(forHTTPHeaderField: "Authorization") == "Bearer test-only")
    #expect(patch.value(forHTTPHeaderField: "Content-Type") == "application/json")
}

private func requestBody(_ request: URLRequest) throws -> Data {
    if let body = request.httpBody { return body }
    let stream = try #require(request.httpBodyStream)
    stream.open()
    defer { stream.close() }
    var data = Data()
    var buffer = [UInt8](repeating: 0, count: 512)
    while true {
        let count = stream.read(&buffer, maxLength: buffer.count)
        guard count > 0 else { return data }
        data.append(buffer, count: count)
    }
}

@MainActor @Test func cancellation() async throws {
    let server = StubServer()
    defer { server.close() }
    let writer = server.exchange()
    defer { writer.finish() }
    let pending = Task { try await server.api.data("/api/status") }
    try await waitUntil { server.requests.count == 1 }
    pending.cancel()
    await #expect(throws: CancellationError.self) { try await pending.value }
    try await waitUntil { server.stops == 1 }
}

@Test func transportClassifications() {
    let unreachable: [URLError.Code] = [.cannotFindHost, .dnsLookupFailed, .cannotConnectToHost,
        .secureConnectionFailed, .appTransportSecurityRequiresSecureConnection, .dataNotAllowed,
        .internationalRoamingOff, .callIsActive]
    for code in unreachable { #expect(APIError.transport(code, bytesSent: nil) == .unreachable) }
    #expect(APIError.transport(.notConnectedToInternet, bytesSent: 0) == .unreachable)
    #expect(APIError.transport(.notConnectedToInternet, bytesSent: 1) == .lost)
    #expect(APIError.transport(.notConnectedToInternet, bytesSent: nil) == .lost)
    for code: URLError.Code in [.timedOut, .networkConnectionLost, .badServerResponse, .unknown] {
        #expect(APIError.transport(code, bytesSent: 0) == .lost)
    }
    for code: URLError.Code in [.serverCertificateHasBadDate, .serverCertificateUntrusted,
                                .serverCertificateHasUnknownRoot, .serverCertificateNotYetValid] {
        #expect(APIError.transport(code, bytesSent: 0) == .untrusted)
    }
    #expect(operationErrorText(APIError.untrusted) == "家里的证书过期或不受信任，没有连")
    #expect(operationErrorText(APIError.rejected("未知号码 已经有规则了")) == "隐藏号码已经有规则了")
}

private func milliseconds(_ date: Date = .now) -> Int64 { Int64(date.timeIntervalSince1970 * 1000) }

@Test func everyAnswerTellsTheGatewayTime() async throws {
    let server = StubServer()
    defer { server.close() }
    let api = server.api
    let ahead: Int64 = 7 * 60_000
    func sent(ago ms: Int64 = 0) -> [String: String] { ["X-Gateway-Time": String(milliseconds() + ahead - ms)] }
    func error(sourceLocation: SourceLocation = #_sourceLocation) throws -> Int64 {
        try #require(api.gatewayTime(), sourceLocation: sourceLocation) - milliseconds() - ahead
    }

    server.reply()
    let _: OK = try await api.get("/api/status")
    #expect(api.gatewayTime() == nil) // an older gateway

    // An answer that was long on its way is replaced by the next one.
    server.reply(headers: sent(ago: 9000))
    let _: OK = try await api.get("/api/status")
    #expect(try (-12_000 ... -8990).contains(error()))
    server.reply(422, #"{"error":"不行"}"#, headers: sent())
    await #expect(throws: APIError.rejected("不行")) { () -> OK in try await api.send("POST", "/api/messages/send") }
    #expect(try (-3000...5).contains(error()))

    // A slow one does not replace a better one, nor does nonsense.
    for header in [sent(ago: 9000)["X-Gateway-Time"]!, "", "-5", "soon", String(Int64.max)] {
        server.reply(headers: ["X-Gateway-Time": header])
        let _: OK = try await api.get("/api/status")
    }
    #expect(try (-3000...5).contains(error()))
    #expect(server.api.gatewayTime() == nil) // another pairing starts anew

    let other = server.api
    server.reply(200, "", headers: sent())
    do { for try await _ in other.events() {} } catch {}
    let streamed = try #require(other.gatewayTime())
    #expect((-3000...5).contains(streamed - milliseconds() - ahead))
}

@Test func gatewayClockThatWasSetBackIsNoticed() {
    let clock = GatewayClock()
    let start = ContinuousClock.now
    clock.note("1000000", at: start)
    clock.note("700000", at: start + .seconds(100))
    #expect(clock.time(at: start + .seconds(100)) == 1_100_000)
    clock.note("1300000", at: start + .seconds(601))
    #expect(clock.time(at: start + .seconds(602)) == 1_301_000)
}
