import Foundation
import HandoffKit
import Testing

private func callFields(_ id: Int, _ status: String, direction: String = "in",
                        extra: [String: Any] = [:]) -> [String: Any] {
    let fields: [String: Any] = ["id": id, "deviceId": "sim", "number": "10086", "direction": direction,
                                 "status": status, "startedAt": "2026-12-11T06:00:00Z"]
    return fields.merging(extra) { _, new in new }
}

private func call(_ fields: [String: Any]) throws -> CallRecord {
    try API.decode(JSONSerialization.data(withJSONObject: fields))
}

@Test func redialAcrossCards() throws {
    let incoming = try call(callFields(4, "completed"))
    let recent = try call(callFields(3, "canceled", direction: "out",
                                     extra: ["deviceId": "sim2", "number": "+1 (212) 555-0100"]))
    let older = try call(callFields(2, "completed", direction: "out"))
    #expect(lastDialedNumber(in: [incoming, recent, older], fallback: "10010") == "+12125550100")
    #expect(lastDialedNumber(in: [incoming], fallback: "10010") == "10010")
    #expect(lastDialedNumber(in: [], fallback: "") == nil)
    #expect(lastDialedNumber(in: [], fallback: "+") == nil)
}

@Test func lines() throws {
    let assistant: [String: Any] = ["handledBy": "assistant", "durationSec": 15]
    for summary in [["brief": "明早送货"], ["brief": "对方说：明早送货", "error": "小结生成失败"]] {
        var fields = callFields(1, "missed", extra: assistant)
        fields["summary"] = summary
        #expect(try call(fields).line == summary["brief"])
    }
    #expect(try call(callFields(1, "unknown", extra: assistant)).line == "AI 替你接了，聊了 15 秒")
    #expect(try call(callFields(2, "missed", extra: ["endedAt": "2026-12-11T06:00:08Z"])).line == "未接，响了 8 秒")
    #expect(try call(callFields(2, "missed")).line == "未接")
    for (status, expected) in [("rejected", "已拒接"), ("canceled", "没打通"), ("ringing", "正在响铃"),
                               ("dialing", "正在呼叫"), ("active", "通话中"), ("unknown", "")] {
        #expect(try call(callFields(3, status)).line == expected)
    }
    for (direction, expected) in [("in", "接听 2 分 13 秒"), ("out", "呼出 2 分 13 秒")] {
        #expect(try call(callFields(4, "completed", direction: direction, extra: ["durationSec": 133])).line == expected)
    }
    // Under a second.
    #expect(try call(callFields(5, "completed", extra: ["handledBy": "assistant"])).line == "AI 替你接了")
    #expect(try call(callFields(5, "missed", extra: ["endedAt": "2026-12-11T06:00:00Z"])).line == "未接")
    #expect(try call(callFields(5, "completed")).line == "接听")
    #expect(try call(callFields(5, "completed", direction: "out")).line == "呼出")
}

@Test func outcomes() throws {
    let finished = "AI 替你接了，聊了 15 秒"
    let ongoing = "AI 正在替你接听"
    for (status, expected) in [("completed", finished), ("ringing", ongoing), ("active", ongoing)] {
        for brief in [nil, "  ", "明早送货"] as [String?] {
            var fields = callFields(1, status, extra: ["handledBy": "assistant", "durationSec": status == "completed" ? 15 : 0])
            if let brief { fields["summary"] = ["brief": brief] }
            let record = try call(fields)
            #expect(record.outcome == expected)
            #expect(record.line == (brief == "明早送货" ? "明早送货" : expected))
        }
    }
    let missed = try call(callFields(2, "missed", extra: ["endedAt": "2026-12-11T06:00:08Z",
                                                           "summary": ["brief": "明早送货"]]))
    #expect(missed.outcome == "未接，响了 8 秒")
    #expect(missed.line == missed.outcome)
}

@Test func whetherToCallBack() throws {
    for text in ["今天回个电话", "不急，有空再回", "不用太急，明天回也行"] {
        #expect(try call(callFields(1, "completed", extra: ["summary": ["callback": text]])).summary?.callbackText == text)
    }
    for text in ["", " ", "不需要", "不用回电。", "无需回复", "无", "小结没生成，建议看一下通话记录"] {
        #expect(try call(callFields(1, "completed", extra: ["summary": ["callback": text]])).summary?.callbackText == nil)
    }
}

@Test func whatACallsVoiceCameIn() throws {
    for (fields, expected) in [(["codec": "EVS", "rate": 32000], "EVS · 32 kHz"), (["codec": "AMR-WB", "rate": 16000], "AMR-WB · 16 kHz"),
                               (["rate": 8000], "8 kHz"), (["codec": "EVS"], "EVS"), (["codec": "", "rate": 0], nil),
                               ([:], nil)] as [([String: Any], String?)] {
        #expect(try call(callFields(1, "completed", extra: fields)).sound == expected)
        let live: [String: Any] = ["id": 1, "incoming": true, "state": "active", "number": "10086", "recordId": 1]
        let current: LiveCall = try API.decode(JSONSerialization.data(withJSONObject: live.merging(fields) { _, new in new }))
        #expect(current.sound == expected)
    }
}

@Test func durations() {
    for (seconds, expected) in [(0, "0 秒"), (8, "8 秒"), (59, "59 秒"), (120, "2 分钟"),
                                (133, "2 分 13 秒"), (3_599, "59 分 59 秒"), (3_901, "1 小时 5 分")] {
        #expect(durationText(seconds) == expected)
    }
}

@Test func kinds() throws {
    let calls = try [callFields(5, "completed", extra: ["handledBy": "assistant"]), callFields(4, "missed"),
                     callFields(3, "canceled"), callFields(2, "missed", direction: "out"),
                     callFields(1, "missed", extra: ["handledBy": "assistant"])].map(call)
    #expect(filtered(calls, .all) == calls)
    #expect(filtered(calls, .missed).map(\.id) == [4, 2, 1])
    #expect(filtered(calls, .assistant).map(\.id) == [5, 1])
}

@MainActor private func cachedCalls(_ rows: [[String: Any]], folder: TestFolder, server: StubServer) throws -> Library {
    try FileManager.default.createDirectory(at: folder.url, withIntermediateDirectories: true)
    let data = try JSONSerialization.data(withJSONObject: ["items": rows])
    try data.write(to: folder.file("calls-0-0000000000000001.json"))
    return Library(api: server.api, folder: folder.url)
}

@MainActor @Test func openingMarksSeen() async throws {
    let folder = try TestFolder()
    let server = StubServer()
    defer { server.close(); folder.remove() }
    var rows = [callFields(7, "completed", extra: ["handledBy": "assistant"]),
                callFields(6, "missed", direction: "out", extra: ["seen": true]),
                callFields(5, "completed", extra: ["seen": true])]
    let library = try cachedCalls(rows, folder: folder, server: server)
    rows[0]["seen"] = true
    let response: [String: Any] = ["items": rows, "blocks": [["id": 0, "hash": "0000000000000002"]]]
    let updated = String(decoding: try JSONSerialization.data(withJSONObject: response), as: UTF8.self)
    server.reply()
    // The manifest and callback requests run concurrently.
    for _ in 0..<3 { server.reply(200, updated) }

    try await library.callsSeen()
    #expect(server.requests.compactMap(\.httpMethod) == ["POST", "GET", "GET", "GET"])
    #expect(server.requests.first?.url?.path == "/api/calls/seen")
    #expect(Set(server.requests.dropFirst().compactMap { $0.url?.path }) ==
            ["/api/app/calls", "/api/app/calls/0", "/api/calls/callbacks"])
    #expect(library.calls.map(\.seen) == [true, true, true])
    try await library.callsSeen()
    #expect(server.requests.count == 4)
}

@MainActor @Test func deleting() async throws {
    let folder = try TestFolder()
    let server = StubServer()
    defer { server.close(); folder.remove() }
    let library = try cachedCalls([callFields(7, "completed")], folder: folder, server: server)
    #expect(library.calls.map(\.id) == [7])
    server.reply(200, #"{"affected":1}"#)
    for _ in 0..<2 { server.reply(200, #"{"blocks":[],"items":[]}"#) }

    try await library.deleteCall(7)
    let requests = server.requests
    let request = try #require(requests.first)
    #expect(request.url?.path == "/api/calls/delete")
    #expect(requests.compactMap(\.httpMethod) == ["POST", "GET", "GET"])
    let body: Any
    if let data = request.httpBody {
        body = try JSONSerialization.jsonObject(with: data)
    } else {
        let stream = try #require(request.httpBodyStream)
        stream.open()
        defer { stream.close() }
        body = try JSONSerialization.jsonObject(with: stream)
    }
    #expect(body as? [String: [Int]] == ["ids": [7]])
    #expect(Set(requests.dropFirst().compactMap { $0.url?.path }) == ["/api/app/calls", "/api/calls/callbacks"])
    #expect(library.calls.isEmpty)
}

@MainActor @Test func recordingFiles() async throws {
    let server = StubServer()
    let folder = try TestFolder()
    defer { server.close(); folder.remove() }
    let library = Library(api: server.api, folder: folder.url)
    let call = try call(callFields(7, "completed"))
    let time = DateFormatter()
    time.locale = Locale(identifier: "en_US_POSIX")
    time.dateFormat = "yyyyMMdd-HHmmss"
    let suffix = time.string(from: call.startedAt) + ".wav"

    let first = try #require(library.recordingFile(Data("一".utf8), of: call, name: "张师傅"))
    #expect(first.lastPathComponent == "通话录音-张师傅-" + suffix)
    #expect(try Data(contentsOf: first) == Data("一".utf8))
    // A name cannot lead out of the folder, and only the last file stays.
    let second = try #require(library.recordingFile(Data("二".utf8), of: call, name: "../../半/价:\n"))
    #expect(second.lastPathComponent == "通话录音-....半价-" + suffix)
    #expect(second.deletingLastPathComponent() == first.deletingLastPathComponent())
    #expect(!FileManager.default.fileExists(atPath: first.path))
    _ = Library(api: server.api, folder: folder.url) // The next launch.
    #expect(!FileManager.default.fileExists(atPath: second.path))
    library.erase()
    #expect(library.recordingFile(Data(), of: call, name: "张师傅") == nil)
}
