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
    #expect(homeTitle([good, warning], link: .online) == "副号：无服务")
    #expect(homeTitle([warning, good, warning], link: .online) == "2 张卡有问题")
    #expect(homeTitle([], link: .online) == "没找到 SIM 卡")
    #expect(homeTitle([good], link: .offline(since: .distantPast)) == "首页")
}

@Test func homeTitleLeavesOutCardsTurnedOff() throws {
    let good = try card()
    let off = try card(["enabled": false])
    let warning = try card(modem: ["registered": false])
    let long = try card(["name": "家庭短信备用号码的"])
    #expect(homeTitle([off], link: .online) == "SIM 卡停用了")
    #expect(homeTitle([off, off], link: .online) == "SIM 卡都停用了")
    #expect(homeTitle([good, off], link: .online) == "副号在线")
    #expect(homeTitle([long, off], link: .online) == "1 张卡在线")
    #expect(homeTitle([good, off, good], link: .online) == "2 张卡在线")
    #expect(homeTitle([warning, off], link: .online) == "副号：无服务")
}

@Test func cardStates() throws {
    func check(_ card: Card, _ tone: CardState.Tone, _ label: String,
               sourceLocation: SourceLocation = #_sourceLocation) {
        #expect(card.state.tone == tone, sourceLocation: sourceLocation)
        #expect(card.state.label == label, sourceLocation: sourceLocation)
    }
    try check(card(["online": false, "connected": false]), .off, "没找到模组")
    try check(card(["connected": false, "enabled": false]), .bad, "模组断开了")
    try check(card(["enabled": false], modem: ["sim": "SIM PIN"]), .off, "已停用")
    try check(card(modem: ["sim": "SIM PIN", "functionality": 4]), .bad, "需要 PIN")
    try check(card(modem: ["sim": "SIM PUK"]), .bad, "需要 PUK")
    try check(card(modem: ["sim": "NOT INSERTED"]), .bad, "未插卡")
    try check(card(modem: ["functionality": 4], health: ["level": "bad"]), .bad, "飞行模式")
    try check(card(health: ["level": "bad", "suspended": true, "pingFailures": 2]), .bad, "自动修不好")
    try check(card(health: ["level": "bad", "pingFailures": 2]), .bad, "模组没反应")
    try check(card(["smsReady": false], health: ["level": "bad"]), .bad, "短信收发不正常")
    try check(card(["smsReady": false], modem: ["registered": false]), .warning, "准备中")
    try check(card(modem: ["registered": false], health: ["level": "warn"]), .bad, "无服务")
    try check(card(health: ["level": "warn"]), .good, "正常") // it works, so it may dial
    try check(card(), .good, "正常")
    func voice(_ state: String, using: String = "host") -> [String: Any] {
        ["voice": ["line": "host", "using": using, "state": state, "detail": "主机没登记上"]]
    }
    try check(card(voice("ok")), .good, "正常")
    try check(card(voice("ok", using: "module")), .good, "正常") // calls work, so it may dial
    try check(card(voice("down"), health: ["level": "warn"]), .bad, "接不到电话")
    try check(card(voice("switching")), .warning, "切换中")
    // The switch restarts the module, which is no fault.
    for away in [["online": false], ["connected": false], ["smsReady": false]] {
        try check(card(voice("switching").merging(away) { _, value in value }), .warning, "切换中")
    }
    try check(card(voice("switching"), modem: ["registered": false]), .warning, "切换中")
    try check(card(voice("switching"), modem: ["sim": "SIM PIN"]), .bad, "需要 PIN")
    try check(card(voice("starting")), .warning, "准备中")
    try check(card(voice("down"), modem: ["registered": false]), .bad, "无服务")
    try check(card(voice("something new")), .good, "正常")
}

@Test func cardStatesTellWhatHelps() throws {
    #expect(try card(["enabled": false]).state.remedy == "在网页的「SIM 卡」里启用")
    #expect(try card(modem: ["sim": "SIM PIN"]).state.remedy == "在网页的「SIM 卡」里输入 PIN")
    #expect(try card(modem: ["sim": "SIM PUK"]).state.remedy == "在网页的「SIM 卡」里用 PUK 码解锁")
    #expect(try card(modem: ["functionality": 4]).state.remedy == "在网页的「SIM 卡」里关闭飞行模式")
    #expect(try card().state.remedy == nil)
    let reason = "多次自动重启仍未恢复，已暂停自动处理"
    let suspended = try card(health: ["level": "bad", "suspended": true, "summary": reason]).state
    #expect(suspended.detail == reason)
    #expect(suspended.remedy == "检查是不是欠费、天线和供电")
    #expect(try card(health: ["level": "warn", "summary": "模组响应偏慢"]).state.detail == nil)
}

@Test func whyACardCannotCall() throws {
    #expect(try card().callIssue(named: true) == nil)
    #expect(try card(health: ["level": "warn"]).callIssue(named: true) == nil)
    let warning = try card(modem: ["registered": false])
    #expect(warning.callIssue(named: true) == "副号打不了电话：无服务")
    #expect(warning.callIssue(named: false) == "打不了电话：无服务")
    let down = try card(["voice": ["line": "host", "using": "host", "state": "down"]])
    #expect(down.callIssue(named: true) == "副号打不了电话")
    #expect(down.callIssue(named: false) == "打不了电话")
    let untested = try card(health: ["level": "bad"])
    #expect(untested.callIssue(named: true) == nil && untested.state.label == "短信收发不正常")
    #expect(try card(health: ["level": "bad", "pingFailures": 2]).callIssue(named: false) == "打不了电话：模组没反应")
}

@Test func whyACardCannotSend() throws {
    func issue(_ fields: [String: Any] = [:], modem: [String: Any] = [:], named: Bool = false) throws -> String? {
        try card(fields, modem: ["sim": "READY"].merging(modem) { _, value in value }).smsIssue(named: named)
    }
    #expect(try issue() == nil)
    #expect(try issue(["voice": ["line": "host", "using": "host", "state": "down"]]) == "现在发不了：主机还没登记上")
    #expect(try issue(["voice": ["line": "host", "using": "host", "state": "down"]], modem: ["sim": "SIM PIN"]) == "现在发不了：需要 PIN")
    #expect(try issue(["voice": ["line": "host", "using": "host", "state": "down"]], modem: ["registered": false]) == "现在发不了：无服务")
    #expect(try issue(["voice": ["line": "host", "using": "host", "state": "switching"]]) == "现在发不了：切换中")
    #expect(try issue(["voice": ["line": "module", "using": "module", "state": "down"]]) == "现在发不了：模组自带的 VoLTE 关着")
    #expect(try issue(["voice": ["line": "host", "using": "module", "state": "ok"]]) == nil)
    #expect(try issue(["enabled": false], named: true) == "副号现在发不了：已停用")
    #expect(try issue(["enabled": false]) == "现在发不了：已停用")
    #expect(try issue(["online": false, "connected": false]) == "现在发不了：没找到模组")
    #expect(try issue(modem: ["sim": "SIM PIN"]) == "现在发不了：需要 PIN")
    #expect(try issue(modem: ["functionality": 4]) == "现在发不了：飞行模式")
    #expect(try issue(["smsReady": false]) == "现在发不了：准备中")
    #expect(try issue(modem: ["sim": "SIM BUSY"]) == "现在发不了：没准备好")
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
    #expect(try voice(["line": "module", "state": "ok", "detail": "VoLTE 还没就绪"]).label == "可能接不到电话")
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
    #expect(homeTitle([try card(), suspended], link: .online) == "1 张卡有问题")
    #expect(homeTitle([suspended], link: .online) == "SIM 卡有问题")
}
