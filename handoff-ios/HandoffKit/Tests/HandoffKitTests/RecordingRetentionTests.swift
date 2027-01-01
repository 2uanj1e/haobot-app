import Foundation
import HandoffKit
import Testing

@Test func recordingPeriods() throws {
    for (value, expected) in [(0, 90), (7, 7), (120, 120), (-1, -1)] {
        let settings: AssistantSettings = try API.decode(Data(#"{"keepDays":\#(value)}"#.utf8))
        #expect(settings.keepDays == expected)
    }
    #expect(RecordingRetention.choices == [7, 30, 90, 180, 365, -1])
    #expect(RecordingRetention.options(current: 45) == [7, 30, 45, 90, 180, 365, -1])
    for days in [90, -1] { #expect(RecordingRetention.options(current: days) == RecordingRetention.choices) }
    #expect(RecordingRetention.label(-1) == "永久保留")
    #expect(RecordingRetention.label(120) == "120 天")
    #expect(RecordingRetention.shortens(from: -1, to: 365))
    #expect(RecordingRetention.shortens(from: 90, to: 30))
    #expect(!RecordingRetention.shortens(from: 90, to: 90))
    #expect(!RecordingRetention.shortens(from: 90, to: -1))
    #expect(!RecordingRetention.shortens(from: 7, to: 30))
}

@Test func recordingUsageText() throws {
    let empty: RecordingUsage = try API.decode(Data(#"{"count":0,"bytes":0}"#.utf8))
    #expect(empty.label == "还没有录音")
    let small: RecordingUsage = try API.decode(Data(#"{"count":2,"bytes":192000}"#.utf8))
    #expect(small.label == "录音共 2 个，占用 192 KB")
    let usage: RecordingUsage = try API.decode(Data(#"{"count":132,"bytes":1200000000}"#.utf8))
    #expect(usage.label == "录音共 132 个，占用 1.2 GB")
    let preview: RecordingPreview = try API.decode(Data(#"{"keepDays":30,"count":12,"bytes":1200000000,"confirmation":"fixture"}"#.utf8))
    #expect(preview.message == "将删除 30 天前的 12 个录音（共 1.2 GB），删除后找不回来。通话文字记录会保留。")
    #expect(preview.deletes)
    let nothing: RecordingPreview = try API.decode(Data(#"{"keepDays":30,"count":0,"bytes":0,"confirmation":"fixture"}"#.utf8))
    #expect(!nothing.deletes)
}

@MainActor @Test func recordingPreviewAndConfirmation() async throws {
    let server = StubServer()
    defer { server.close() }
    let store = SettingsStore(api: server.api)
    let responses = (0..<3).map { _ in server.exchange() }
    let load = Task { await store.load() }
    try await waitUntil { server.requests.count == 3 }
    for (request, reply) in zip(server.requests, responses) {
        finishReply(reply, request.url?.path == "/api/events" ? "[]" : #"{"keepDays":-1,"rules":{}}"#)
    }
    await load.value
    server.reply(200, #"{"count":3,"bytes":7800}"#)
    await store.loadRecordingUsage()
    server.fail(.notConnectedToInternet)
    await store.loadRecordingUsage()
    #expect(store.recordingUsage?.count == 3)
    #expect(store.notice == nil)
    server.reply(200, #"{"keepDays":7,"count":2,"bytes":7500,"confirmation":"fixture"}"#)
    let preview = try await store.recordingPreview(days: 7)
    #expect(server.requests.last?.url?.path == "/api/settings/recordings")
    #expect(server.requests.last?.url?.query == "keepDays=7")
    #expect(server.requests.allSatisfy { $0.httpMethod == "GET" })
    #expect(store.assistant?.keepDays == -1)
    #expect(await !store.saveRetention(7))
    #expect(await !store.saveRetention(30, confirming: preview))
    #expect(server.requests.count == 6)
    server.reply(200, #"{"keepDays":7}"#)
    server.reply(200, #"{"count":1,"bytes":300}"#)
    #expect(await store.saveRetention(7, confirming: preview))
    let patch = server.requests[6]
    #expect(patch.httpMethod == "PATCH")
    #expect(try callRequestBody(patch) == ["keepDays": 7, "recordingConfirmation": "fixture"])
    #expect(store.assistant?.keepDays == 7)
    #expect(store.recordingUsage?.bytes == 300)
    #expect(await !store.saveRetention(7, confirming: preview))
    #expect(server.requests.count == 8)
    for days in [90, -1] {
        server.reply(200, #"{"keepDays":\#(days)}"#)
        #expect(await store.saveRetention(days))
        #expect(try callRequestBody(#require(server.requests.last)) == ["keepDays": days])
    }
}

@MainActor @Test func recordingPreviewRejectsMismatchedOrIncompleteResponse() async throws {
    let server = StubServer()
    defer { server.close() }
    let store = SettingsStore(api: server.api)
    for response in [
        #"{"keepDays":90,"count":1,"bytes":42,"confirmation":"fixture"}"#,
        #"{"keepDays":7,"count":1,"bytes":42,"confirmation":""}"#,
        #"{"keepDays":7,"count":1,"bytes":-1,"confirmation":"fixture"}"#
    ] {
        server.reply(200, response)
        await #expect(throws: APIError.badData) { try await store.recordingPreview(days: 7) }
    }
    #expect(server.requests.allSatisfy { $0.httpMethod == "GET" })
}
