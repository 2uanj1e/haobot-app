import Foundation

/// 「按来电先后顺序」 and the like, after 按: no key is meant.
let queueOrder = "[^0-9*#零〇一幺二两三四五六七八九星井键请按，。,.]{0,8}(?:顺序|次序)"

/// A final, unambiguous instruction the caller may confirm once. This has
/// no authority to send DTMF on its own.
public struct QueueKeyOffer: Equatable, Sendable {
    public let generation: String
    public let key: String
    let deadline: ContinuousClock.Instant

    /// Milliseconds left, to be sent as a time of the gateway's clock.
    func timeLeft(at instant: ContinuousClock.Instant = .now) -> Int64 {
        let remaining = instant.duration(to: deadline).components
        let ms = remaining.seconds * 1000 + remaining.attoseconds / 1_000_000_000_000_000
        return min(5000, max(0, ms))
    }

    public func isCurrent(for generation: String, at now: ContinuousClock.Instant = .now) -> Bool {
        generation == self.generation && now < deadline
    }
}

/// Keep a short, strictly enumerated prefix only for "to remain on hold" /
/// "press 1" split across two final transcripts. Never accept a bare key
/// after a generic greeting, replay, unrelated instruction or long pause.
///
/// The recognizer cuts at pauses: "结束等待，" followed by "请按1，继续等待，"
/// reads like a request to press 1 for waiting. So a key said soon after
/// words that are not known to be harmless is not offered either.
struct QueueKeyPrompt {
    private static let label: Duration = .seconds(3)
    private var pending: (String, ContinuousClock.Instant)?
    private var began: ContinuousClock.Instant?
    // The end of the last words that may be the label of a key said next.
    // A complete announcement after queue talk clears open, not unclear.
    private var open, unclear: ContinuousClock.Instant?
    // Whatever was said before named may be a label, but no refusal to wait.
    private var named: ContinuousClock.Instant?
    // The end of queue talk with "请不要挂机" or "请稍候" in it. A "继续等待" soon
    // after it only tells the caller to stay too.
    private var stay: ContinuousClock.Instant?
    // Nobody knows what was said before the first words. That may be a label
    // too, also when known talk up to cut has followed.
    private var midway: Bool
    private var first, cut: ContinuousClock.Instant?
    private var calmed = false // a complete announcement has followed
    // The key that the statement just before asked for.
    private var last: String?

    init(midway: Bool = false) { self.midway = midway }

    // The whitelist of the gateway's queue_prompt.go, under the same names.
    // zhDone and enDone are sentences that cannot name a key; zhOpen and
    // enOpen may hide a label. zhFor and enFor end in one and may only stand
    // before words that name the key. Fixtures/queue.json tests both.
    private static let zhNow = "(?:由于|因)?(?:目前|当前|现在)?"
    private static let zhVery = "(?:较|比较|很|过|非常|十分)"
    private static let zhNumber = "[0-9零一二两三四五六七八九十百]{1,4}"
    private static let zhAgent = "(?:(?:人工)?(?:客服|坐席|座席)(?:坐席|座席|人员|代表|专员)?|话务员|接线员|客户经理|服务人员)"
    private static let zhBusy = [
        "\(zhNow)(?:(?:所有|全部|我们)的?)?(?:\(zhAgent)|工作人员|人工服务|线路|热线(?:电话)?|话务|系统)(?:都|全|均|全部|正|正在|仍|仍然|还|\(zhVery))*(?:(?:在忙|忙碌|繁忙|忙)中?|占线|在?通话中|为其他(?:客户|用户|旅客|市民)(?:提供)?服务|(?:接听|服务|处理)其他(?:客户|用户|旅客|市民|来电|电话)(?:的?(?:来电|电话|问题))?|(?:全力|努力)接听中?)",
        "\(zhNow)(?:暂时|暂)?(?:没有|无)空闲的?\(zhAgent)"
    ].joined(separator: "|")
    private static let zhCrowd = [
        "\(zhNow)(?:高峰(?:期|时段)?)?(?:咨询|来电|进线|排队|等待|等候)(?:的?(?:人数|人员|客户|用户|电话))?\(zhVery)多",
        "\(zhNow)(?:来电|话务|咨询|进线|呼叫)量\(zhVery)?(?:大|多|高)|\(zhNow)(?:等待|等候|排队)时间\(zhVery)长",
        "\(zhNow)(?:正?是|正?处于|正值|为)?(?:(?:话务|来电|咨询|通话|业务)的?高峰(?:期|时段)?|高峰(?:期|时段))"
    ].joined(separator: "|")
    private static let zhPosition = [
        "\(zhNow)(?:您的?前(?:面|方)还?|前(?:面|方)还)有(?:\(zhNumber)|几|多|若干)[位个名人](?:用户|来电人|来电者|客户|人)?(?:正在|在)?(?:排队|等候|等待)?",
        "您\(zhNow)(?:排在|排队|是)第\(zhNumber)[位个名]|您的排队位置(?:是|为)第\(zhNumber)[位个名]|\(zhNow)(?:排队|等待|等候)人数(?:为|是)?\(zhNumber)[人位]",
        "您(?:的(?:通话|来电|电话))?\(zhNow)(?:已经?进入(?:人工|等待|等候)?(?:排队(?:队列)?|队列)|正在排队(?:中|等候|等待)?)|\(zhNow)正在排队中"
    ].joined(separator: "|")
    private static let zhEstimate = "(?:(?:您的?)?(?:(?:预计|预估)(?:还需要?|需要|您的)?(?:等待|等候|排队)(?:时间)?|(?:等待|等候|排队)时间(?:预计)?)(?:还需要?|需要|大?约|为|是)*|您已经?(?:等待|等候|排队)了?)\(zhNumber)(?:分钟|秒钟|秒)"
    private static let zhOrder = "(?:我们|您的(?:来电|电话))?(?:将|会)?(?:按(?:照)?\(queueOrder)(?:依次)?|依次)(?:为您)?(?:接听|接通|服务)(?:您的(?:来电|电话))?"
    private static let zhAsk = "(?:请您?|麻烦您)(?:继续)?"
    private static let zhAwait = "\(zhAsk)(?:耐心|在线)*(?:等候|等待|稍候|稍后|稍等)"
    private static let zhStay = "(?:(?:请您?|麻烦您)?(?:勿|不要|别)(?:挂机|挂断(?:电话)?|离开)|(?:\(zhAsk))?(?:保持(?:通话|在线)|留在队列中))(?:\(zhGoOn))?"
    private static let zhHold = "\(zhStay)|\(zhAwait)(?:片刻|一下)?"
    private static let zhFor = "\(zhAwait)(?:(?:\(zhAgent)|人工(?:服务)?)(?:为您)?(?:接听|接通|服务)?|接听|接通)"
    private static let zhThanks = "(?:感谢|谢谢)您?的?(?:耐心(?:等待|等候)?|等待|等候|来电|致电|配合|理解|支持)(?:(?:与|和)(?:配合|理解|支持))?|谢谢"
    private static let zhPolite = [
        "您好|你好|尊敬的(?:客户|用户|旅客|乘客|市民)(?:朋友)?|对不起|不好意思|(?:非常|很|十分)?抱歉|让您(?:长时间)?(?:久等|等候|等待)了?",
        "(?:由此)?(?:给|为|对)您(?:带来|造成)的?不便|敬?请您?(?:谅解|见谅|理解|知悉)|\(zhThanks)",
        "您的来电对我们(?:非常|很|十分)?重要|您的来电(?:我们)?已经?(?:收到|受理)|我们(?:非常|很|十分)?重视您的来电"
    ].joined(separator: "|")
    private static let zhSoon = "(?:(?:我们|(?:我们的?)?(?:\(zhAgent)|工作人员))(?:将|会)?|将|会)(?:尽快|很快)(?:安排\(zhAgent))?(?:为您(?:接通|接听|转接|服务)|接听您的(?:来电|电话))"
    private static let zhFact = "(?:\([zhPolite, zhBusy, zhCrowd, zhPosition, zhEstimate, zhOrder, zhSoon].joined(separator: "|")))"
    private static let zhDone = "(?:\(zhHold)|\(zhFact))"
    private static let zhTransfer = [
        "(?:(?:系统|我们|(?:您(?:的|拨打的|需要的))?(?:电话|来电|服务))?(?:正在|正|即将|马上)(?:努力)?(?:为您)?(?:(?:转接|接通|接入|分配)(?:\(zhAgent)|人工(?:服务)?)?|(?:安排|呼叫|查找|寻找|联系)(?:空闲的?)?\(zhAgent))中?",
        "(?:电话|来电|\(zhAgent)|人工(?:服务)?)?(?:转接|接通|接入|分配)中|(?:\(zhAgent)|人工(?:服务)?)正在接入中?",
        "(?:稍后|下一位)?\(zhAgent)(?:将|会|很快|即将|马上)+(?:为您(?:服务|接听)|接听您的(?:来电|电话)|就来))"
    ].joined(separator: "|")
    // Part of the name may be a label: "感谢致电中国移动，挂断电话". So no
    // welcome may come before a key that is said first.
    private static let zhWelcome = "(?:欢迎|感谢)您?(?:致电|拨打|来电)[^请按转您*#]{1,20}?(?:中心|热线|公司|集团|银行|保险|证券|移动|联通|电信|航空|速运|快递|商城|平台|客服|电话|法院|医院)"
    private static let zhNotice = "(?:" + [
        zhTransfer, "(?:您的|本次|此次?)?(?:通话|来电|电话|服务)(?:可能|将|会|全程)*被?录音|为了?(?:保证|保障|提升|提高)(?:我们的)?服务(?:质量|品质)|为了?能?(?:(?:给|向)您提供)?更(?:好|优质)[地的]?(?:为您)?服务",
        "(?:我们|客服|(?:客服|服务)?热线)(?:将|会)?(?:全天候?|(?:24|二十四)小时)(?:竭诚)?为您服务"
    ].joined(separator: "|") + ")"
    private static let zhOpen = "(?:\(zhWelcome)|\(zhNotice))"
    private static let zhGoOn = "继续(?:耐心)?(?:等待|等候|排队(?:等候|等待)?|等|保持通话|在线等待|在线等候)"
    private static let zhWait = "(?:\(zhGoOn)|保持在线|留在队列中)"
    private static let zhCase = "(?:如(?:果)?|若|如若)(?:您|你)?(?:还|仍|仍然)?(?:需(?:要)?|想(?:要)?|要|希望|愿意|选择)?"
    private static let zhIf = "(?:\(zhCase)|要)"
    private static let zhBefore = "(?:则|就)?(?:请您?)?(?:在[0-9一二三四五六七八九十]{1,2}秒内)?按"
    private static let zhPress = "\(zhBefore)(?:下)?(?:数字键?)?([0-9*#零〇一幺二两三四五六七八九星井])(?:号)?键?"
    private static let zhEnd = "(?:(?:否则|不需要)请(?:直接)?(?:挂机|挂断)|(?:否则|(?:如|若)?您?(?:在?\(zhNumber)秒(?:钟)?内)?(?:不|未)(?:按键?|操作))(?:系统|(?:本次)?通话)?(?:将|会|将会)?(?:在\(zhNumber)秒(?:钟)?后)?(?:自动|被)*(?:挂断|挂机|结束)(?:本次)?(?:通话|电话)?)?(?:\(zhThanks))?"

    private static let enNumber = "(?:[0-9]{1,3}|one|two|three|four|five|six|seven|eight|nine|ten|several)"
    private static let enAgent = "(?:agent|representative|operator|advisor|specialist)"
    private static let enSorry = "(?:(?:we (?:are|re)|i (?:am|m)) )?(?:so |very )?sorry(?: (?:for|about) (?:the|your) (?:long )?(?:delay|wait)| to keep you waiting)?"
    private static let enBusy = [
        "(?:all (?:of )?(?:our )?|our )(?:\(enAgent)s|lines) are (?:currently |still )?(?:busy(?: at the moment| right now)?|(?:busy )?(?:assisting|helping) other (?:customers|callers))",
        "we (?:are|re) (?:currently |still )*(?:assisting|helping) other (?:customers|callers)"
    ].joined(separator: "|")
    private static let enCrowd = [
        "(?:we (?:are|re) (?:currently )?experiencing|due to) (?:(?:a )?(?:unusually )?high(?:er)?(?: than (?:normal|usual|expected))? (?:call volumes?|volumes? of calls)|longer than (?:normal|usual|expected) wait(?:ing)? times)",
        "(?:your |the )?(?:(?:wait|hold) times?|wait) (?:is|are|may be) longer than (?:normal|usual|expected)"
    ].joined(separator: "|")
    private static let enPosition = "you (?:are|re) (?:currently )?(?:caller )?number \(enNumber)(?: in (?:the )?(?:queue|line))?|you (?:are|re) (?:next|still) in (?:the )?(?:queue|line)|(?:you (?:are|re)|your call is) (?:now |currently )?in (?:the|a) queue|you have been placed in (?:a|the) queue|you (?:are|re) now in line|you have been placed on hold|there (?:are|is) \(enNumber) (?:callers?|customers?|people) ahead of you"
    private static let enEstimate = "(?:your|the) (?:estimated|expected|approximate|average|current) (?:wait|waiting|hold) time is (?:about |approximately |less than )?\(enNumber)(?: to \(enNumber))? (?:minutes?|seconds?)"
    private static let enOrder = "(?:and )?(?:your call|calls) (?:will be|are) answered (?:in the order (?:in which )?(?:it was |they (?:are|were) )?received|by the next available \(enAgent)|shortly|soon|as soon as possible)"
    private static let enAsk = "please (?:continue to )?(?:hold(?: the line)?|wait|be patient|(?:do not|don t) hang up|(?:stay|remain) (?:on (?:the )?line|on hold))"
    private static let enTo = "(?: to (?:an?|the|our)(?: next)?(?: available)? \(enAgent))?"
    private static let enHold = "\(enAsk)(?: while (?:we (?:connect|transfer) (?:you|your call)\(enTo)|your call is (?:being )?(?:connected|transferred)\(enTo)|we find an available \(enAgent)))?|\(enWait)"
    private static let enFor = "\(enAsk) for the next available \(enAgent)"
    private static let enThanks = "(?:thank you|thanks)(?: for (?:your (?:continued )?(?:patience|call)|waiting|holding|calling|continuing to hold))?"
    private static let enPolite = "(?:hello|hi)(?: there)?|(?:and )?\(enThanks)|we (?:appreciate|value) your (?:patience|call)|your call is (?:very )?important to us|\(enSorry)|we apologi[sz]e for (?:the|any) (?:long )?(?:delay|wait|inconvenience)"
    private static let enSoon = "(?:and )?(?:we|someone|an? \(enAgent)|(?:the|our) next available \(enAgent)) (?:will|ll) (?:be (?:right )?with you|answer your call|assist you)(?: shortly| soon| as soon as (?:possible|we can))?"
    private static let enDone = "(?:\([enPolite, enBusy, enCrowd, enPosition, enEstimate, enOrder, enHold, enSoon].joined(separator: "|")))"
    private static let enWelcome = "(?:welcome to|thank you for calling)(?: (?!(?:to|if|for|press)\\b)[a-z0-9]+){1,6}?"
    private static let enQuality = "for (?:quality (?:assurance|and training)|training and quality)(?: purposes)?"
    private static let enNotice = "(?:" + [
        "\(enQuality)|(?:(?:this|your) call|calls) (?:may|will) be (?:monitored|recorded)(?: (?:or|and) (?:monitored|recorded))?(?: (?:\(enQuality)|for quality(?: purposes)?))?",
        "(?:(?:we (?:are|re) )?(?:now )?(?:connecting|transferring) (?:you|your call)|your call is being (?:connected|transferred))\(enTo)"
    ].joined(separator: "|") + ")"
    private static let enOpen = "(?:\(enWelcome)|\(enNotice))"
    private static let enWait = "(?:continue (?:to wait|to hold|waiting|holding|on hold)|keep (?:waiting|holding)|(?:remain|stay) (?:on (?:the )?line|on hold|in (?:the )?(?:queue|line)))"
    private static let enCase = "if you (?:would like|d like|wish|want) to "
    private static let enIf = "(?:\(enCase)|to )"
    private static let enPress = "(?:please )?press (?:the )?([0-9*#]|zero|one|two|three|four|five|six|seven|eight|nine|star|asterisk|pound|hash)(?: key| button)?"
    private static let enEnd = "(?: now)?(?: (?:or|otherwise) (?:your|the) call will be disconnected)?(?: \(enThanks))?"

    // One sentence, taken in the first way that lets another one follow, and
    // for good. Trying every way to divide up a line takes exponential time.
    private static func zhStep(_ sentence: String) -> String {
        "(?>\(sentence)(?=\(zhDone)|\(zhOpen)|\(zhIf)?\(zhWait)|\(zhBefore)|$))"
    }
    private static func enStep(_ sentence: String) -> String {
        "(?>\(sentence)(?: (?=(?:\(enDone)|\(enOpen)|\(enIf)\(enWait)|(?:please )?press)\\b)|$))"
    }
    private static let zhTalk = zhStep("(?:\(zhDone)|\(zhOpen))")
    private static let enTalk = enStep("(?:\(enDone)|\(enOpen))")
    private static let zhCalm = "\(zhTalk)*\(zhStep(zhDone))"
    private static let enCalm = "\(enTalk)*\(enStep(enDone))"
    private static let calm = regex("\(zhCalm)|\(enCalm)")
    private static let calmStart = regex("(?:\(zhOpen){0,3}\(zhDone)|\(zhCase)\(zhWait)|(?:(?:\(enOpen) ){0,3}\(enDone)|\(enCase)\(enWait))(?: |$)).*")
    private static let music = regex("(?:背景)?音乐|(?:hold )?music|silence")
    private static let openTalk = regex("\(zhTalk)+|\(enTalk)+")
    private static let toldToStay = regex(".*(?:\(zhHold)).*")
    private static let zhNameless = zhStep("(?:\(zhDone)|\(zhNotice))")
    private static let enNameless = enStep("(?:\(enDone)|\(enNotice))")
    private static let nameless = regex("\(zhNameless)+|\(enNameless)+")
    private static let zhKnown = zhStep("(?:\(zhFor)|\(zhDone)|\(zhOpen))")
    private static let enKnown = enStep("(?:\(enFor)|\(enDone)|\(enOpen))")
    private static let knownTalk = regex("\(zhKnown)+|\(enKnown)+")

    // "保持在线" is no condition without zhIf, nor is zhBare after a "请不要挂机".
    private static let zhBare = "(?:\(zhStep("(?:\(zhFact)|\(zhOpen))"))*\(zhStep(zhFact)))?\(zhGoOn)"
    private static let bareWait = regex("\(zhBare).*")
    // "请不要挂机，谢谢，继续等待，请按0" only tells the caller to stay: the key is
    // another choice's.
    private static let stayThenKey = regex(".*(?:\(zhFor)|\(zhHold))\(zhBare)\(zhPress).*")
    private static let zhLead = "(?:\(zhKnown)*\(zhStep("(?:\(zhFor)|\(zhDone))")))?(?:\(zhGoOn)|\(zhIf)\(zhWait))"
    private static let enLead = "(?:\(enKnown)*\(enStep("(?:\(enFor)|\(enDone))")))?\(enIf)\(enWait)"
    private static let prefix = regex("\(zhLead)(?:请您?)?|\(enLead)(?: please)?")
    // More harmless sentences may follow a key that comes last. After
    // "请按1，继续等待，" they may belong to a second choice.
    private static let keyLast = regex("\(zhLead)\(zhPress)\(zhEnd)\(zhStep(zhDone))*|\(enLead) \(enPress)\(enEnd)(?: \(enStep(enDone))+)?")
    private static let keyFirst = regex("(?:\(zhNameless)*\(zhStep(zhDone)))?\(zhPress)(?:以|即可|可以|来)?\(zhGoOn)(?:人工(?:客服|服务|坐席|座席)?|接听|接通)?\(zhEnd)|(?:\(enNameless)*\(enStep(enDone)))?\(enPress)(?: now)? to \(enWait)\(enEnd)")
    private static let keys = [
        "零":"0","〇":"0","一":"1","幺":"1","二":"2","两":"2","三":"3","四":"4","五":"5","六":"6","七":"7","八":"8","九":"9","井":"#","星":"*",
        "zero":"0","one":"1","two":"2","three":"3","four":"4","five":"5","six":"6","seven":"7","eight":"8","nine":"9",
        "star":"*","asterisk":"*","pound":"#","hash":"#"
    ]

    private static func regex(_ body: String) -> NSRegularExpression {
        try! NSRegularExpression(pattern: "^(?:" + body + ")$")
    }

    private static func matches(_ pattern: NSRegularExpression, _ line: String) -> Bool {
        pattern.firstMatch(in: line, range: NSRange(line.startIndex..., in: line)) != nil
    }

    /// Spaces matter between Latin words only, also in a Chinese statement.
    private static func joined(_ words: [Substring]) -> String {
        words.reduce(into: "") { line, word in
            if let last = line.last, let first = word.first, !isHan(last), !isHan(first), !(last.isNumber && first.isNumber) { line += " " }
            line += word
        }
    }

    private static func isHan(_ character: Character) -> Bool {
        character.unicodeScalars.contains { $0.properties.isIdeographic }
    }

    /// Something is being said that the next final text will contain.
    mutating func hear(at time: ContinuousClock.Instant = .now) {
        if began == nil { began = time }
    }

    mutating func consume(_ text: String, at time: ContinuousClock.Instant = .now) -> String? {
        let before = pending
        pending = nil
        let heard = began ?? time
        began = nil
        guard !text.isEmpty else { return nil }
        let asked = last
        last = nil
        if midway {
            // "如果您不想" may have been said just before "继续等待，请按1".
            midway = false
            first = heard
            cut = heard
        }
        guard text.count <= 240 else {
            unclear = time
            return nil
        }
        // Quotation and question marks stay and match nothing. The apostrophe
        // of "we're" is not one of them.
        let folded = text.folding(options: [.widthInsensitive, .caseInsensitive], locale: Locale(identifier: "en-US"))
            .replacingOccurrences(of: "(?<=[a-z])['’](?=[a-z])", with: " ", options: .regularExpression)
        let chinese = folded.contains(where: Self.isHan)
        var part = Self.joined(folded.split { $0.isWhitespace || $0.isPunctuation && !"*#?\"'“”‘’「」『』《》".contains($0) })
        // The first sign of a statement comes late, or not at all: allow for
        // the time it takes to say it.
        let start = min(heard, time - .milliseconds(text.count * (chinese ? 200 : 60)))
        func soon(after end: ContinuousClock.Instant?) -> Bool { end.map { start < $0 + Self.label } ?? false }
        // Then "继续等待，" is no condition either, unless the same choice is
        // announced again: "继续等待请按1，请不要挂机。"
        if soon(after: stay), Self.matches(Self.bareWait, part), asked == nil || Self.key(in: part, Self.keyLast) != asked {
            part = "请不要挂机" + part
        }
        let known = Self.matches(Self.knownTalk, part)
        if Self.matches(Self.toldToStay, part) || known && soon(after: stay) { stay = time }
        if Self.matches(Self.calmStart, part) { (open, calmed) = (nil, true) }
        let named = soon(after: open) || soon(after: unclear) || soon(after: self.named)
        let doubt = soon(after: open) || soon(after: unclear) || !calmed && soon(after: first)
        // "按1继续等待" in one breath is a choice of its own.
        let breath = folded.range(of: "(?:按|press)[^,，.。;；、:：!！]*(?:继续| to )", options: .regularExpression) != nil
        let labelled = named || soon(after: cut) && (soon(after: first) || !breath)
        if !doubt {
            if Self.matches(Self.prefix, part) {
                pending = (part, time + .seconds(2))
                return nil
            }
            var line = part
            if let (lead, expiry) = before, start < expiry { line = Self.joined([lead[...], part[...]]) }
            last = Self.key(in: line, Self.keyLast)
            if let last { return last }
            // A label comes before the key, even with "请稍候" in between.
            if !labelled { last = Self.key(in: line, Self.keyFirst) }
            if let last { return last }
        }
        if known {
            if Self.matches(Self.openTalk, part), !Self.matches(Self.calm, part) { open = time }
            // "请稍候" or "坐席全忙" does not part a label from its key.
            if named || !Self.matches(Self.nameless, part) { self.named = time }
            if soon(after: cut) { cut = time }
        } else if doubt || !Self.matches(Self.music, part) {
            unclear = time
        }
        return nil
    }

    private static func key(in line: String, _ command: NSRegularExpression) -> String? {
        guard let match = command.firstMatch(in: line, range: NSRange(line.startIndex..., in: line)), !matches(stayThenKey, line) else { return nil }
        for i in 1..<match.numberOfRanges {
            if let range = Range(match.range(at: i), in: line) {
                let token = String(line[range])
                return keys[token] ?? token
            }
        }
        return nil
    }
}

/// Apple's classifier produces windows of audio. Require consecutive,
/// distinct music windows, without a competing voice or telephone tone.
struct HoldMusicEvidence: Sendable {
    private var start: Double?
    private var last: Double?
    private var miss = false
    mutating func observe(music: Double, speech: Double, ring: Double, end: Double) -> Bool {
        guard end.isFinite, ring < 0.35 else { self = Self(); return false }
        if let last, end <= last || end - last > 2.5 { self = Self() }
        last = end
        guard music >= 0.70, speech < 0.30 else {
            if miss || music < 0.45 || speech >= 0.8 { start = nil }
            miss = true
            return false
        }
        miss = false
        if start == nil { start = end }
        return end - (start ?? end) >= 8
    }
}
