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
