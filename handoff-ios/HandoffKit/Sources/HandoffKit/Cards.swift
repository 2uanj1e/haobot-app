public struct CardState: Equatable, Sendable {
    public enum Tone: Sendable { case good, warning, bad, off }
    public let tone: Tone
    public let label: String
}

extension Card {
    public var state: CardState {
        if !online { return CardState(tone: .off, label: "离线") }
        if !connected { return CardState(tone: .bad, label: "未连接") }
        if !enabled { return CardState(tone: .off, label: "已停用") }
        switch modem.sim {
        case "SIM PIN": return CardState(tone: .warning, label: "需要 PIN")
        case "SIM PUK": return CardState(tone: .bad, label: "SIM 已锁")
        case "NOT INSERTED": return CardState(tone: .bad, label: "未插卡")
        default: break
        }
        if modem.functionality == 4 { return CardState(tone: .warning, label: "飞行模式") }
        if health.level == "bad" {
            if health.suspended { return CardState(tone: .bad, label: "需要人工处理") }
            if health.pingFailures >= 2 { return CardState(tone: .bad, label: "疑似卡死") }
            return CardState(tone: .bad, label: "自检未通过")
        }
        if !smsReady { return CardState(tone: .warning, label: "准备中") }
        if !modem.registered { return CardState(tone: .warning, label: "未注册网络") }
        switch voice?.state {
        case .down: return CardState(tone: .bad, label: "接不到电话")
        case .switching: return CardState(tone: .warning, label: "切换中")
        case .starting: return CardState(tone: .warning, label: "准备中")
        default: break
        }
        if health.level == "warn" { return CardState(tone: .warning, label: "需要留意") }
        return CardState(tone: .good, label: "正常")
    }

    public var bars: Int {
        if modem.cell.valid && modem.cell.rsrp < 0 {
            switch modem.cell.rsrp {
            case (-85)...: return 4
            case (-95)...: return 3
            case (-105)...: return 2
            case (-115)...: return 1
            default: return 0
            }
        }
        switch modem.csq {
        case 99: return 0
        case 20...: return 4
        case 15...: return 3
        case 10...: return 2
        case 5...: return 1
        default: return 0
        }
    }
}

public func homeTitle(_ cards: [Card], link: Live.Link) -> String {
    if case .offline = link { return "连不上家里" }
    let issues = cards.filter { $0.state.tone != .good }
    if issues.count == 1, let card = issues.first {
        return "\(card.name.isEmpty ? "SIM 卡" : card.name)：\(card.state.label)"
    }
    if !issues.isEmpty { return "\(issues.count) 张卡有问题" }
    switch cards.count {
    case 0: return "没找到 SIM 卡"
    case 1: return "SIM 卡在线"
    case 2: return "两张卡都在线"
    default: return "\(cards.count) 张卡都在线"
    }
}

public extension Card {
    var smsLabel: String { name.isEmpty ? "SIM 卡" : name }
}
