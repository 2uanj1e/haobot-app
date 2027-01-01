public struct CardState: Equatable, Sendable {
    public enum Tone: Sendable { case good, warning, bad, off }
    public let tone: Tone
    public let label: String
    /// What home says about it, when the label cannot tell enough.
    public var detail: String? = nil
    /// Where the owner can set it right: not in this app.
    public var remedy: String? = nil
}

extension Card {
    public var state: CardState { state(forCalls: false) }

    private func state(forCalls: Bool) -> CardState {
        // The owner's own change of line restarts the module; that is no fault.
        let switching = CardState(tone: .warning, label: "切换中")
        if voice?.state == .switching && !(online && connected) { return switching }
        if !online { return CardState(tone: .off, label: "没找到模组") }
        if !connected { return CardState(tone: .bad, label: "模组断开了") }
        if !enabled { return CardState(tone: .off, label: "已停用", remedy: "在网页的「SIM 卡」里启用") }
        switch modem.sim {
        case "SIM PIN": return CardState(tone: .bad, label: "需要 PIN", remedy: "在网页的「SIM 卡」里输入 PIN")
        case "SIM PUK": return CardState(tone: .bad, label: "需要 PUK", remedy: "在网页的「SIM 卡」里用 PUK 码解锁")
        case "NOT INSERTED": return CardState(tone: .bad, label: "未插卡")
        default: break
        }
        if modem.functionality == 4 {
            return CardState(tone: .bad, label: "飞行模式", remedy: "在网页的「SIM 卡」里关闭飞行模式")
        }
        // A failed SMS self-test says nothing about calls.
        if health.level == "bad", !forCalls || health.suspended || health.pingFailures >= 2 {
            if health.suspended {
                return CardState(tone: .bad, label: "自动修不好", detail: health.summary, remedy: "检查是不是欠费、天线和供电")
            }
            if health.pingFailures >= 2 { return CardState(tone: .bad, label: "模组没反应") }
            return CardState(tone: .bad, label: "短信收发不正常")
        }
        if voice?.state == .switching { return switching }
        if !smsReady { return CardState(tone: .warning, label: "准备中") }
        if !modem.registered { return CardState(tone: .bad, label: "无服务") }
        switch voice?.state {
        case .down: return CardState(tone: .bad, label: Self.unreachable)
        case .starting: return CardState(tone: .warning, label: "准备中")
        default: break
        }
        return CardState(tone: .good, label: "正常")
    }

    private static let unreachable = "接不到电话"

    /// Why no call can be made with this card, nil when one can. Names the card if it isn't the only one.
    public func callIssue(named: Bool) -> String? {
        let now = state(forCalls: true)
        guard now.tone != .good else { return nil }
        let text = (named ? smsLabel : "") + "打不了电话"
        // That none can come in would only puzzle someone about to make one.
        return now.label == Self.unreachable ? text : text + "：" + now.label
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

/// Short enough for a large title: the rows below say the rest. A card the
/// owner turned off is no problem and only shows there.
public func homeTitle(_ cards: [Card], link: Live.Link) -> String {
    // The banner says that home can't be reached.
    if case .offline = link { return "首页" }
    if cards.isEmpty { return "没找到 SIM 卡" }
    let used = cards.filter(\.enabled)
    let issues = used.filter { $0.state.tone != .good }
    if issues.count == 1, let card = issues.first {
        let title = "\(card.smsLabel)：\(card.state.label)"
        if title.count <= 10 { return title }
        return cards.count == 1 ? "SIM 卡有问题" : "1 张卡有问题"
    }
    if !issues.isEmpty { return "\(issues.count) 张卡有问题" }
    if used.isEmpty { return cards.count == 1 ? "SIM 卡停用了" : "SIM 卡都停用了" }
    if used.count < cards.count {
        guard used.count == 1, let card = used.first, card.smsLabel.count <= 8 else { return "\(used.count) 张卡在线" }
        return "\(card.smsLabel)在线"
    }
    switch cards.count {
    case 1: return "SIM 卡在线"
    case 2: return "两张卡都在线"
    default: return "\(cards.count) 张卡都在线"
    }
}

public extension Card {
    var smsLabel: String { name.isEmpty ? "SIM 卡" : name }
}
