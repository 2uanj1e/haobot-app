import Foundation
import Testing
@testable import HandoffKit

/// The start of a WAV file as the gateway writes it: 8 kHz, mono, 16-bit.
private func wavHead(bytes: UInt32, perSecond: UInt32 = 16000) -> Data {
    func little(_ value: UInt32) -> [UInt8] { (0..<4).map { UInt8(truncatingIfNeeded: value >> ($0 * 8)) } }
    var head = Data("RIFF".utf8) + little(36 + bytes) + Data("WAVEfmt ".utf8) + little(16)
    head += [1, 0, 1, 0] + little(8000) + little(perSecond) + [2, 0, 16, 0]
    return head + Data("data".utf8) + little(bytes)
}

private extension StubServer {
    func reply(_ status: Int, data: Data) {
        let writer = exchange()
        writer.yield(.headers(status))
        writer.yield(.bytes(data))
        writer.yield(.end)
        writer.finish()
    }
}

@Test func recordingLength() async throws {
    let server = StubServer()
    defer { server.close() }
    server.reply(206, data: wavHead(bytes: 96_000))
    #expect(try await server.api.recordingLength(call: 7) == 6)
    let request = try #require(server.requests.last)
    #expect(request.httpMethod == "GET")
    #expect(request.url?.path == "/api/calls/7/recording")
    #expect(request.value(forHTTPHeaderField: "Range") == "bytes=0-43")
    #expect(request.value(forHTTPHeaderField: "Authorization") == "Bearer test-only")

    // A server that ignores Range sends the whole file.
    server.reply(200, data: wavHead(bytes: 1_234_000) + Data(count: 5000))
    #expect(try await server.api.recordingLength(call: 7) == 77.125)
}

@Test func recordingLengthUnknown() async throws {
    let server = StubServer()
    defer { server.close() }
    let head = wavHead(bytes: 96_000)
    var otherChunk = head
    otherChunk.replaceSubrange(36..<40, with: Data("LIST".utf8))
    for data in [Data(), head.prefix(43), Data(count: 44), otherChunk, wavHead(bytes: 96_000, perSecond: 0)] {
        server.reply(206, data: data)
        await #expect(throws: APIError.badData) { try await server.api.recordingLength(call: 7) }
    }
    server.reply(404, data: Data(#"{"error":"录音文件不存在"}"#.utf8))
    await #expect(throws: APIError.rejected("录音文件不存在")) { try await server.api.recordingLength(call: 7) }
}
