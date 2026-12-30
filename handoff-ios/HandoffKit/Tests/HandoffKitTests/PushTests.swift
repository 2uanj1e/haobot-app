import CryptoKit
import Foundation
import Testing
@testable import HandoffKit

private func hex(_ s: String) -> Data {
    Data(stride(from: 0, to: s.count, by: 2).map { i in
        UInt8(s[s.index(s.startIndex, offsetBy: i)...].prefix(2), radix: 16)!
    })
}

private let pushKey = SymmetricKey(data: Data(repeating: 7, count: 32))

private func seal(_ json: String, key: SymmetricKey = pushKey) throws -> String {
    try #require(AES.GCM.seal(Data(json.utf8), using: key).combined).base64EncodedString()
}

private let ringJSON = """
{"v":1,"t":"ring","card":"866000000001001","cardName":"主号","record":42,"number":"13800001001","name":"张师傅",\
"startedAt":"2026-12-20T10:00:00+08:00","until":"2026-12-20T10:00:20+08:00","sound":"multiwayinvitation"}
"""

// Same values as internal/agent/apns/testdata/seal-vector.json on the server side.
@Test func sealVector() throws {
    let key = SymmetricKey(data: hex("000102030405060708090a0b0c0d0e0f101112131415161718191a1b1c1d1e1f"))
    let sealed = "AAECAwQFBgcICQoLPCCgOf/U7jn5Y62pxYwLGaH6pUCZDzMZGl3HYJLe5xKA9idkSG+zugl7g3tx/ejY6KlSqMx8vnzO"
    let plain = try openSealed(sealed, key: key)
    #expect(String(decoding: plain, as: UTF8.self) == #"{"v":1,"t":"test","title":"号码托管"}"#)
    #expect(try #require(Data(base64Encoded: sealed)).prefix(12) == hex("000102030405060708090a0b"))
}

@Test func ringPayload() throws {
    let payload: [AnyHashable: Any] = ["h": try seal(ringJSON)]
    guard case .call(let call) = pushedCall(from: payload, key: pushKey) else {
        Issue.record("not a call")
        return
    }
    #expect(call.cardID == "866000000001001")
    #expect(call.cardName == "主号")
    #expect(call.recordID == 42)
    #expect(call.number == "13800001001")
    #expect(call.name == "张师傅")
    #expect(call.sound == "multiwayinvitation")
    // 10:00 at +08:00 is 02:00 UTC.
    #expect(call.startedAt == Date(timeIntervalSince1970: 1_797_732_000))
    #expect(call.until.timeIntervalSince(call.startedAt) == 20)
    #expect(call.text == nil)
}

/// The text that came with a call is extra: the call rings whatever is there.
@Test func ringText() throws {
    for (value, want) in [(#""快递到楼下了""#, "快递到楼下了"), ("null", nil), ("42", nil)] as [(String, String?)] {
        let json = ringJSON.replacingOccurrences(of: #""v":1"#, with: #""v":1,"text":\#(value)"#)
        guard case .call(let call) = pushedCall(from: ["h": try seal(json)], key: pushKey) else {
            Issue.record("not a call with text \(value)")
            continue
        }
        #expect(call.text == want)
    }
}

@Test func unreadable() throws {
    let otherKey = SymmetricKey(data: Data(repeating: 9, count: 32))
    let missing = ringJSON.replacingOccurrences(of: #""number":"13800001001","#, with: "")
    let payloads: [(String, [AnyHashable: Any], SymmetricKey?)] = [
        ("no h", [:], pushKey),
        ("h not text", ["h": 42], pushKey),
        ("wrong key", ["h": try seal(ringJSON, key: otherKey)], pushKey),
        ("garbage", ["h": "not base64 at all"], pushKey),
        ("too short", ["h": Data(repeating: 1, count: 20).base64EncodedString()], pushKey),
        ("no key", ["h": try seal(ringJSON)], nil),
        ("missing field", ["h": try seal(missing)], pushKey),
        ("other version", ["h": try seal(ringJSON.replacingOccurrences(of: #""v":1"#, with: #""v":2"#))], pushKey),
        ("not a ring", ["h": try seal(ringJSON.replacingOccurrences(of: #""t":"ring""#, with: #""t":"sms""#))], pushKey),
        ("bad time", ["h": try seal(ringJSON.replacingOccurrences(of: "2026-12-20T10:00:20+08:00", with: "soon"))], pushKey),
        ("not json", ["h": try seal("hello")], pushKey),
    ]
    for (name, payload, key) in payloads {
        #expect(pushedCall(from: payload, key: key) == .unreadable, "\(name)")
    }
}

@Test func notePayload() throws {
    let json = """
    {"v":1,"t":"sms","title":"某银行 验证码 384921","subtitle":"主号","body":"您正在登录","code":"384921",\
    "card":"866000000001001","peer":"95588","open":"phonehandoff://messages?card=866000000001001&peer=95588",\
    "thread":"sms:866000000001001:95588"}
    """
    let userInfo: [AnyHashable: Any] = ["aps": ["alert": ["title": "号码托管"]], "h": try seal(json)]
    let note = try notePush(from: userInfo, key: pushKey)
    #expect(note == NotePush(kind: "sms", title: "某银行 验证码 384921", subtitle: "主号", body: "您正在登录",
                             code: "384921", cardID: "866000000001001", peer: "95588",
                             open: URL(string: "phonehandoff://messages?card=866000000001001&peer=95588"),
                             thread: "sms:866000000001001:95588"))

    // Empty fields are left out by the server.
    let test = try notePush(from: ["h": try seal(#"{"v":1,"t":"test","title":"号码托管","body":"推送正常","open":"phonehandoff://home"}"#)],
                            key: pushKey)
    #expect(test == NotePush(kind: "test", title: "号码托管", subtitle: "", body: "推送正常", code: nil, cardID: nil,
                             peer: nil, open: URL(string: "phonehandoff://home"), thread: nil))

    let otherKey = SymmetricKey(data: Data(repeating: 9, count: 32))
    #expect(throws: (any Error).self) { try notePush(from: userInfo, key: otherKey) }
    #expect(throws: (any Error).self) { try notePush(from: userInfo, key: nil) }
    #expect(throws: (any Error).self) { try notePush(from: ["aps": [:]], key: pushKey) }
    #expect(throws: (any Error).self) {
        try notePush(from: ["h": try seal(#"{"v":2,"t":"test","title":"号码托管"}"#)], key: pushKey)
    }
}

@Test func registrationJSON() throws {
    let r = PushRegistration(alertToken: "ab01", voipToken: "cd02", topic: "app.phonehandoff.ios",
                             environment: .development, key: "AAAA")
    let object = try #require(JSONSerialization.jsonObject(with: JSONEncoder().encode(r)) as? [String: String])
    #expect(object == ["alertToken": "ab01", "voipToken": "cd02", "topic": "app.phonehandoff.ios",
                       "environment": "development", "key": "AAAA"])
}

@Test func environment() {
    func profile(_ env: String) -> Data {
        // A real profile is a signed envelope with the property list in the middle.
        Data([0x30, 0x82, 0x3a, 0x00, 0x06, 0x09]) + Data("""
        <?xml version="1.0" encoding="UTF-8"?>
        <!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
        <plist version="1.0">
        <dict>
            <key>Name</key><string>号码托管</string>
            <key>Entitlements</key>
            <dict>
                <key>application-identifier</key><string>ABCDE12345.app.phonehandoff.ios</string>
                <key>aps-environment</key><string>\(env)</string>
            </dict>
        </dict>
        </plist>
        """.utf8) + Data([0xa0, 0x82, 0x0f, 0xff, 0x00])
    }
    #expect(PushEnvironment.from(provisioningProfile: profile("development")) == .development)
    #expect(PushEnvironment.from(provisioningProfile: profile("production")) == .production)
    #expect(PushEnvironment.from(provisioningProfile: nil) == .production)
    #expect(PushEnvironment.from(provisioningProfile: Data("not a profile".utf8)) == .production)
}

@Test func ringtoneFiles() {
    #expect(Ringtone.callFile("system") == nil)
    #expect(Ringtone.callFile("") == "multiwayinvitation.caf")
    #expect(Ringtone.callFile("bell") == "bell.caf")
    #expect(Ringtone.callFile("../evil") == "multiwayinvitation.caf")
    #expect(Ringtone.smsFile("") == nil)
    #expect(Ringtone.smsFile("bell") == "bell.caf")
    #expect(Ringtone.smsFile("system") == nil)
    #expect(Ringtone.smsFile("a/b") == nil)
}

@Test func hexTokens() {
    #expect(hexToken(Data([0xAB, 0x01])) == "ab01")
    #expect(hexToken(Data()) == "")
}

@Test func pushAPI() async throws {
    let server = StubServer()
    defer { server.close() }
    server.reply(200, #"{"configured":true,"registered":true,"lastError":"","lastErrorAt":null}"#)
    #expect(try await server.api.pushStatus() == PushStatus(configured: true, registered: true, lastError: nil, lastErrorAt: nil))

    server.reply(200, #"{"configured":true,"registered":true,"lastError":"推送登记已失效","lastErrorAt":"2026-12-20T10:00:00.123456+08:00"}"#)
    let failing = try await server.api.pushStatus()
    #expect(failing.lastError == "推送登记已失效")
    #expect(failing.lastErrorAt != nil)

    server.reply(200, "{}")
    try await server.api.registerPush(PushRegistration(alertToken: "ab01", voipToken: "cd02", topic: "app.phonehandoff.ios",
                                                       environment: .production, key: "AAAA"))
    let request = try #require(server.requests.last)
    #expect(request.httpMethod == "PUT")
    #expect(request.url?.path(percentEncoded: true) == "/api/app/push")
    var body = request.httpBody ?? Data()
    if body.isEmpty, let stream = request.httpBodyStream {
        stream.open()
        defer { stream.close() }
        var buffer = [UInt8](repeating: 0, count: 512)
        while case let count = stream.read(&buffer, maxLength: buffer.count), count > 0 { body.append(buffer, count: count) }
    }
    let sent = try #require(JSONSerialization.jsonObject(with: body) as? [String: String])
    #expect(sent["environment"] == "production")
    #expect(sent["voipToken"] == "cd02")
}

@Test func pushStateMostPressingFirst() {
    let at = Date(timeIntervalSince1970: 1_800_000_000)
    func status(_ configured: Bool, _ registered: Bool, _ error: String? = nil) -> PushStatus {
        PushStatus(configured: configured, registered: registered, lastError: error, lastErrorAt: error.map { _ in at })
    }
    #expect(PushState(status(true, true), notificationsOff: false) == .working)
    #expect(PushState(status(false, false, "x"), notificationsOff: true) == .notificationsOff)
    #expect(PushState(status(false, true, "x"), notificationsOff: false) == .noKey)
    #expect(PushState(status(true, true, "设备令牌已失效"), notificationsOff: false) == .failed("设备令牌已失效", at: at))
    #expect(PushState(status(true, false, "x"), notificationsOff: false) == .failed("x", at: at))
    #expect(PushState(status(true, false), notificationsOff: false) == .notRegistered)
}
