import Foundation
import Testing
import HandoffKit

@Test func goTimes() throws {
    #expect(goTime("2026-12-11T06:50:15Z") == Date(timeIntervalSince1970: 1_796_971_815))
    let fine = try #require(goTime("2026-12-11T14:50:15.123456789+08:00"))
    #expect(abs(fine.timeIntervalSince1970 - 1_796_971_815.123) < 0.01)
    #expect(goTime("0001-01-01T00:00:00Z") == nil)
    #expect(goTime("invalid") == nil)
    #expect(goTime("2026-12-11T06:50:15Zextra") == nil)
}

private func fixture(_ name: String) throws -> Data {
    let url = try #require(Bundle.module.url(forResource: name, withExtension: "json", subdirectory: "Fixtures"))
    return try Data(contentsOf: url)
}

private func object(_ data: Data) throws -> [String: Any] {
    try #require(JSONSerialization.jsonObject(with: data) as? [String: Any])
}

@Test func realResponses() throws {
    func items<T>(_ type: T.Type, _ file: String) throws -> [T] where T: Decodable & Sendable {
        let data = try fixture(file)
        let raw = try #require(try object(data)["items"] as? [[String: Any]])
        let result: Items<T> = try API.decode(data)
        #expect(result.items.count == raw.count)
        return result.items
    }
    let messages = try items(Message.self, "messages")
    #expect(messages.contains { $0.avatar != nil })
    let calls = try items(CallRecord.self, "calls")
    let rawCalls = try #require(try object(fixture("calls"))["items"] as? [[String: Any]])
    for (call, row) in zip(calls, rawCalls) {
        #expect(call.transcript?.count == (row["transcript"] as? [Any])?.count)
    }
    let callbacks = try items(Callback.self, "callbacks")
    #expect(callbacks.contains { !$0.reason.isEmpty })
    #expect(callbacks.map(\.displayReason) == ["未接，响了 8 秒", "明天十点送冰箱，问家里有没有人", "已拒接"])
    _ = try items(Forwarding.self, "forwarding")

    let statusData = try fixture("status")
    let status: Status = try API.decode(statusData)
    let devices = try #require(try object(statusData)["devices"] as? [[String: Any]])
    #expect(status.devices.count == devices.count)
    #expect(status.devices.first?.identity.number == (devices.first?["identity"] as? [String: Any])?["number"] as? String)
    let eventData = try fixture("events")
    let events: [LogEvent] = try API.decode(eventData)
    #expect(events.count == (try JSONSerialization.jsonObject(with: eventData) as? [Any])?.count)

    let assistantData = try fixture("assistant")
    let assistant: AssistantSettings = try API.decode(assistantData)
    #expect(assistant.greeting == (try object(assistantData)["greeting"] as? String))

    let rawBark = try #require(try object(fixture("notify"))["bark"] as? [String: Any])
    let bark: BarkSettings = try API.decode(JSONSerialization.data(withJSONObject: rawBark))
    #expect(bark.callSound == "multiwayinvitation")
    #expect(bark.smsSound == "")
    #expect(bark.sounds.count == 32)
    #expect(bark.sounds == rawBark["sounds"] as? [String])

    let legacy: BarkSettings = try API.decode(Data(#"{"hasKey":true}"#.utf8))
    #expect(legacy.callSound == bark.callSound)
    #expect(legacy.smsSound == "")
    #expect(legacy.sounds.isEmpty)
}

@Test func statusOmitsConnectingPorts() throws {
    let status: Status = try API.decode(Data(#"""
        {"devices":[{"id":"primary","name":"主号","enabled":true,"online":false},
                    {"id":"","name":"正在连接…","enabled":true}]}
        """#.utf8))
    #expect(status.devices.map(\.id) == ["primary"])
    #expect(homeTitle(status.devices, link: .online) == "主号：没找到模组")

    let renamed: Status = try API.decode(Data(#"""
        {"devices":[{"id":"","name":"另一个端口"},{"id":"known","name":"正在连接…"}]}
        """#.utf8))
    #expect(renamed.devices.map(\.id) == ["known"])
}

@Test func oneBadItem() throws {
    let raw = try #require(try object(fixture("messages"))["items"] as? [[String: Any]])
    var noID = raw[0]
    noID["id"] = nil
    var malformed = raw[0]
    malformed["sentAt"] = "invalid"
    let mixed: [Any] = [noID, NSNull(), raw[0], malformed, [], raw[1]]
    let page: Items<Message> = try API.decode(JSONSerialization.data(withJSONObject: ["items": mixed]))
    #expect(page.items.map(\.id) == raw.prefix(2).compactMap { $0["id"] as? Int })

    let status: Status = try API.decode(Data(#"{"devices":[{"id":"one"},{},{"id":"two","modem":null}]}"#.utf8))
    #expect(status.devices.map(\.id) == ["one", "two"])
    #expect(status.devices.allSatisfy { !$0.enabled && $0.name.isEmpty })
    let call: CallRecord = try API.decode(Data(#"""
        {"id":3,"deviceId":"sim","peer":"1","number":"1","direction":"in","startedAt":"2026-12-11T06:50:15Z",
         "endedAt":"0001-01-01T00:00:00Z","seen":null,"transcript":[
         {"at":"no","role":"caller","text":"bad"},{"at":"2026-12-11T06:50:15Z","role":"caller","text":"ok"}]}
        """#.utf8))
    #expect(call.transcript?.map(\.text) == ["ok"])
    #expect(call.endedAt == nil)
    #expect(!call.seen)
    #expect(call.name == nil)

    let sparse: Items<CallRecord> = try API.decode(Data(#"""
        {"items":[{"id":1,"deviceId":"sim","number":"1","direction":"in","startedAt":"2026-12-11T06:50:15Z"}]}
        """#.utf8))
    #expect(sparse.items.map(\.id) == [1])
    let events: [LogEvent] = try API.decode(Data(#"""
        [{"id":1,"at":"2026-12-11T06:50:15Z"},{"id":2,"at":"invalid"},{"id":3,"at":"2026-12-11T06:50:15Z"}]
        """#.utf8))
    #expect(events.map(\.id) == [1, 3])
}

@Test func settingsCopyOnPhone() throws {
    func settings(_ problem: String) throws -> AssistantSettings {
        try API.decode(JSONEncoder().encode(["problem": problem]))
    }
    #expect(try settings("请先在“短信分类”里填写百炼的 Base URL（OpenAI 兼容接口），或在这里填写实时接口地址").setupProblem == "AI 代接还缺少服务地址")
    #expect(try settings("还没有 API Key：在这里填写，或在“短信分类”里配置").setupProblem == "AI 代接还缺少服务密钥")
    #expect(try settings("还没有 API Key：在这里填写，或在“智能分类”里配置").setupProblem == "AI 代接还缺少服务密钥")
    #expect(try settings("服务未响应").setupProblem == "服务未响应")
    #expect(try settings("").setupProblem.isEmpty)
}

@Test func connectionRecordOnPhone() throws {
    func display(_ text: String) throws -> String {
        let data = try JSONSerialization.data(withJSONObject: ["id": 1, "at": "2026-12-11T06:50:15Z", "level": "info", "text": text])
        let event: LogEvent = try API.decode(data)
        return event.displayText
    }
    #expect(try display("【主号】已连接模组（sim sim0），短信功能就绪，存储位置 ME") == "【主号】卡已连接，可以收短信")
    #expect(try display("已连接模组（USB）") == "卡已连接")
    #expect(try display("号码托管已启动") == "号码托管已启动")
}
