import Foundation
import HandoffKit
import Testing

private func card(_ fields: [String: Any] = [:], modem: [String: Any] = [:], health: [String: Any] = [:]) throws -> Card {
    var row: [String: Any] = ["id": "sim", "name": "副号", "online": true, "connected": true,
                              "enabled": true, "smsReady": true, "health": health,
                              "modem": ["registered": true].merging(modem) { _, value in value }]
    row.merge(fields) { _, value in value }
    return try API.decode(JSONSerialization.data(withJSONObject: row))
}

@Test func homeTitles() throws {
    let good = try card()
    let warning = try card(modem: ["registered": false])
    #expect(homeTitle([good], link: .online) == "SIM 卡在线")
    #expect(homeTitle([good, good], link: .online) == "两张卡都在线")
    #expect(homeTitle([good, good, good], link: .online) == "3 张卡都在线")
    #expect(homeTitle([good, warning], link: .online) == "副号：未注册网络")
    #expect(homeTitle([warning, good, warning], link: .online) == "2 张卡有问题")
    #expect(homeTitle([], link: .online) == "没找到 SIM 卡")
    #expect(homeTitle([good], link: .offline(since: .distantPast)) == "连不上家里")
}

@Test func cardStates() throws {
    func check(_ card: Card, _ tone: CardState.Tone, _ label: String,
               sourceLocation: SourceLocation = #_sourceLocation) {
        #expect(card.state.tone == tone, sourceLocation: sourceLocation)
        #expect(card.state.label == label, sourceLocation: sourceLocation)
    }
    try check(card(["online": false, "connected": false]), .off, "离线")
    try check(card(["connected": false, "enabled": false]), .bad, "未连接")
    try check(card(["enabled": false], modem: ["sim": "SIM PIN"]), .off, "已停用")
    try check(card(modem: ["sim": "SIM PIN", "functionality": 4]), .warning, "需要 PIN")
    try check(card(modem: ["sim": "SIM PUK"]), .bad, "SIM 已锁")
    try check(card(modem: ["sim": "NOT INSERTED"]), .bad, "未插卡")
    try check(card(modem: ["functionality": 4], health: ["level": "bad"]), .warning, "飞行模式")
    try check(card(health: ["level": "bad", "suspended": true, "pingFailures": 2]), .bad, "需要人工处理")
    try check(card(health: ["level": "bad", "pingFailures": 2]), .bad, "疑似卡死")
    try check(card(["smsReady": false], health: ["level": "bad"]), .bad, "自检未通过")
    try check(card(["smsReady": false], modem: ["registered": false]), .warning, "准备中")
    try check(card(modem: ["registered": false], health: ["level": "warn"]), .warning, "未注册网络")
    try check(card(health: ["level": "warn"]), .warning, "需要留意")
    try check(card(), .good, "正常")
    func voice(_ state: String, using: String = "host") -> [String: Any] {
        ["voice": ["line": "host", "using": using, "state": state, "detail": "主机没登记上"]]
    }
    try check(card(voice("ok")), .good, "正常")
    try check(card(voice("ok", using: "module")), .good, "正常") // calls work, so it may dial
    try check(card(voice("down"), health: ["level": "warn"]), .bad, "接不到电话")
    try check(card(voice("switching")), .warning, "切换中")
    try check(card(voice("starting")), .warning, "准备中")
    try check(card(voice("down"), modem: ["registered": false]), .warning, "未注册网络")
    try check(card(voice("something new")), .good, "正常")
}

@Test func cardVoice() throws {
    func voice(_ fields: [String: Any]) throws -> CardVoice { try #require(try card(["voice": fields]).voice) }
    #expect(try card().voice == nil)
    let down = try voice(["line": "host", "using": "host", "state": "down", "detail": "网络拒绝", "since": "2026-12-23T09:41:00+08:00", "retry": true])
    #expect(down.line == .host && down.state == .down && down.label == "接不到电话" && down.canRetry && down.blocked.isEmpty)
    #expect(down.since == ISO8601DateFormatter().date(from: "2026-12-23T01:41:00Z"))
    let fallback = try voice(["line": "host", "using": "module", "state": "ok", "detail": "数据口打不开", "since": NSNull(), "retry": true])
    #expect(fallback.label == "暂走模组" && fallback.canRetry && fallback.since == nil)
    let module = try voice(["line": "module", "using": "module", "state": "ok", "detail": ""])
    #expect(module.label == "正常" && !module.canRetry)
    let unknown = try voice(["line": "", "using": "", "state": "down", "detail": "模组没连上", "retry": true, "blocked": "连上后才能切换"])
    #expect(unknown.line == nil && unknown.using == nil && !unknown.canRetry && unknown.blocked == "连上后才能切换")
    #expect(try voice(["line": "module", "state": "ok", "detail": "VoLTE 还没就绪"]).label == "留意")
}

@Test func signalBars() throws {
    for (rsrp, bars) in [(-85, 4), (-86, 3), (-95, 3), (-105, 2), (-115, 1), (-116, 0)] {
        #expect(try card(modem: ["cell": ["valid": true, "rsrp": rsrp], "csq": 99]).bars == bars)
    }
    for (csq, bars) in [(99, 0), (-1, 0), (20, 4), (15, 3), (10, 2), (5, 1), (4, 0)] {
        #expect(try card(modem: ["cell": ["valid": false, "rsrp": -80], "csq": csq]).bars == bars)
    }
    #expect(try card(modem: ["cell": ["valid": true, "rsrp": 0], "csq": 15]).bars == 3)
}

@Test func longestNamedCardHomeTitle() throws {
    let name = String(repeating: "家庭短信备用号码", count: 3)
    #expect(name.unicodeScalars.count == 24)
    let suspended = try card(["name": name], health: ["level": "bad", "suspended": true])
    #expect(homeTitle([try card(), suspended], link: .online) == name + "：需要人工处理")
}
