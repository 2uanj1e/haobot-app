import CryptoKit
import Foundation
import Testing
@testable import HandoffKit

private func sentBody(_ request: URLRequest) throws -> [String: String] {
    var body = request.httpBody ?? Data()
    if body.isEmpty, let stream = request.httpBodyStream {
        stream.open()
        defer { stream.close() }
        var buffer = [UInt8](repeating: 0, count: 1024)
        while case let count = stream.read(&buffer, maxLength: buffer.count), count > 0 { body.append(buffer, count: count) }
    }
    return try #require(JSONSerialization.jsonObject(with: body) as? [String: String])
}

private func base64(_ key: SymmetricKey) -> String { key.withUnsafeBytes { Data($0) }.base64EncodedString() }

@MainActor @Test func pushRegistration() async throws {
    let server = StubServer()
    defer { server.close() }
    var keys = [SymmetricKey(size: .bits256)]
    func registrar() -> PushRegistrar {
        PushRegistrar(topic: "app.phonehandoff.ios.dev", environment: .development,
                      key: { keys.last! }, newKey: {
                          keys.append(SymmetricKey(size: .bits256))
                          return keys.last!
                      })
    }
    let voip = Data(repeating: 0xab, count: 32), alert = Data(repeating: 0xcd, count: 32)
    let first = registrar()

    // Nothing to send without a token, nor without a pairing.
    first.use(server.api)
    await first.settled()
    first.use(nil)
    first.voipToken = voip
    await first.settled()
    #expect(server.requests.isEmpty)

    server.reply()
    first.use(server.api)
    await first.settled()
    #expect(server.requests.count == 1)
    let request = try #require(server.requests.last)
    #expect(request.httpMethod == "PUT")
    #expect(request.url?.path() == "/api/app/push")
    #expect(try sentBody(request) == ["alertToken": "", "voipToken": String(repeating: "ab", count: 32),
                                      "topic": "app.phonehandoff.ios.dev", "environment": "development",
                                      "key": base64(keys[0])])

    // The same again sends nothing.
    first.voipToken = voip
    first.update()
    await first.settled()
    #expect(server.requests.count == 1)

    // A failed send is tried again on the next update.
    server.reply(503)
    first.alertToken = alert
    await first.settled()
    #expect(server.requests.count == 2)
    server.reply()
    first.update()
    await first.settled()
    #expect(server.requests.count == 3)
    #expect(try sentBody(server.requests[2])["alertToken"] == String(repeating: "cd", count: 32))
    first.update()
    await first.settled()
    #expect(server.requests.count == 3)

    // A token that changes while a send is under way goes out after it.
    let slow = server.exchange()
    first.voipToken = Data(repeating: 0xef, count: 32)
    try await waitUntil { server.requests.count == 4 }
    server.reply()
    first.voipToken = Data(repeating: 0x12, count: 32)
    slow.yield(.headers(200))
    slow.yield(.bytes(Data("{}".utf8)))
    slow.yield(.end)
    slow.finish()
    await first.settled()
    #expect(server.requests.count == 5)
    #expect(try sentBody(server.requests[4])["voipToken"] == String(repeating: "12", count: 32))

    // A new pairing gets a new key.
    server.reply()
    first.use(server.api, newPairing: true)
    await first.settled()
    #expect(keys.count == 2)
    #expect(server.requests.count == 6)
    #expect(try sentBody(server.requests[5])["key"] == base64(keys[1]))

    // The next launch sends once, though nothing changed.
    let next = registrar()
    next.voipToken = Data(repeating: 0x12, count: 32)
    next.alertToken = alert
    server.reply()
    next.use(server.api)
    await next.settled()
    #expect(server.requests.count == 7)
    #expect(try sentBody(server.requests[6]) == sentBody(server.requests[5]))
}
