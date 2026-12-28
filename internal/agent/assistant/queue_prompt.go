package assistant

import (
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

// An item can be redelivered long after later turns. Never infer a duplicate
// from timing or identical wording: the IVR may be asking again after a miss.
type queuePrompts struct {
	seen       map[string]bool
	lastKey    string // only for an explicitly announced restatement
	repeatNext bool   // "I repeat" was split off from the phrase that follows
}

// finish marks an item as decided and reports whether it already was.
func (q *queuePrompts) finish(id string) bool {
	if strings.TrimSpace(id) == "" {
		return false
	}
	if q.seen[id] {
		return true
	}
	if q.seen == nil {
		q.seen = make(map[string]bool)
	}
	q.seen[id] = true
	return false
}

func (q *queuePrompts) final(id, text string) (kind, key string) {
	if q.finish(id) {
		return "", ""
	}
	kind, key = q.classify(text)
	if kind == "press" && strings.TrimSpace(id) == "" {
		q.lastKey, q.repeatNext = "", false
		return "attention", ""
	}
	return kind, key
}

// Commands must match a whole announcement, including any preamble.
// A substring such as "继续等待请按1" could be preceded by "如果不想" or a
// request for consent. Never infer actions from an earlier or partial item.
//
// The preamble is known word by word. zhDone and enDone are complete sentences
// that cannot name a key. zhOpen and enOpen are queue talk too, but may hide a
// label, so one of the former has to follow. zhFor and enFor end in what is a
// label in "请等待，人工服务请按0": only before words that name the key. The app's
// QueueKeyPrompt has the same list, and Fixtures/queue.json there tests both.
const (
	zhNow    = "(?:由于|因)?(?:目前|当前|现在)?"
	zhVery   = "(?:较|比较|很|过|非常|十分)"
	zhNumber = "[0-9零一二两三四五六七八九十百]{1,4}"
	zhAgent  = "(?:(?:人工)?(?:客服|坐席|座席)(?:坐席|座席|人员|代表|专员)?|话务员|接线员|客户经理|服务人员)"
	zhLine   = "(?:" + zhAgent + "|人工服务|线路|热线|话务)"
	zhIsBusy = "(?:都|全|均|全部|正|正在|仍|仍然|还|" + zhVery + ")*(?:(?:在忙|忙碌|繁忙|忙)中?|占线|在?通话中|" +
		"为其他(?:客户|用户|旅客|市民)(?:提供)?服务|(?:接听|服务|处理)其他(?:客户|用户|旅客|市民|来电|电话)(?:的?(?:来电|电话|问题))?|(?:全力|努力)接听中?)"
	zhNoneFree = "(?:没有|无)空闲的?" + zhAgent
	zhBusy     = "(?:" + zhNow + "(?:(?:所有|全部|我们)的?)?(?:" + zhLine + "|工作人员|热线电话|系统)" + zhIsBusy + "|" + zhNow + "(?:暂时|暂)?" + zhNoneFree + ")"
	// People say these too: "让您久等了，现在来电比较多".
	zhCrowd = "(?:" + zhNow + "(?:高峰(?:期|时段)?)?(?:咨询|来电|进线|排队|等待|等候)(?:的?(?:人数|人员|客户|用户|电话))?" + zhVery + "多|" +
		zhNow + "(?:来电|话务|咨询|进线|呼叫)量" + zhVery + "?(?:大|多|高)|" + zhNow + "(?:等待|等候|排队)时间" + zhVery + "长|" +
		zhNow + "(?:正?是|正?处于|正值|为)?(?:(?:话务|来电|咨询|通话|业务)的?高峰(?:期|时段)?|高峰(?:期|时段)))"
	zhAhead    = "(?:您的?前(?:面|方)还?|前(?:面|方)还)有(?:" + zhNumber + "|几|多|若干)[位个名人]"
	zhCount    = "(?:排队|等待|等候)人数(?:为|是)?" + zhNumber + "[人位]"
	zhYours    = "您(?:的(?:通话|来电|电话))?"
	zhPosition = "(?:" + zhNow + zhAhead + "(?:用户|来电人|来电者|客户|人)?(?:正在|在)?(?:排队|等候|等待)?|" +
		"您" + zhNow + "(?:排在|排队|是)第" + zhNumber + "[位个名]|您的排队位置(?:是|为)第" + zhNumber + "[位个名]|" + zhNow + zhCount + "|" +
		zhYours + zhNow + "(?:已经?进入(?:人工|等待|等候)?(?:排队(?:队列)?|队列)|正在排队(?:中|等候|等待)?)|" + zhNow + "正在排队中)"
	zhEstimate = "(?:(?:您的?)?(?:(?:预计|预估)(?:还需要?|需要|您的)?(?:等待|等候|排队)(?:时间)?|(?:等待|等候|排队)时间(?:预计)?)(?:还需要?|需要|大?约|为|是)*|" +
		"您已经?(?:等待|等候|排队)了?)" + zhNumber + "(?:分钟|秒钟|秒)"
	zhOrdinal = "[^0-9*#零〇一幺二两三四五六七八九星井键请按]{0,8}(?:顺序|次序)"
	zhInOrder = "按(?:照)?" + zhOrdinal + "(?:依次)?"
	zhServe   = "(?:为您)?(?:接听|接通|服务)"
	zhOrder   = "(?:我们|您的(?:来电|电话))?(?:将|会)?(?:" + zhInOrder + "|依次)" + zhServe + "(?:您的(?:来电|电话))?"
	zhAsk     = "(?:请您?|麻烦您)(?:继续)?"
	zhAwait   = zhAsk + "(?:耐心|在线)*(?:等候|等待|稍候|稍后|稍等)"
	zhStay    = "(?:(?:(?:请您?|麻烦您)?(?:勿|不要|别)(?:挂机|挂断(?:电话)?|离开)|(?:" + zhAsk + ")?(?:保持(?:通话|在线)|留在队列中))(?:" + zhGoOn + ")?)"
	zhHold    = "(?:" + zhStay + "|" + zhAwait + "(?:片刻|一下)?)"
	zhFor     = zhAwait + "(?:(?:" + zhAgent + "|人工(?:服务)?)(?:为您)?(?:接听|接通|服务)?|接听|接通)"
	zhPatient = zhCrowd + "(?:请您?)?(?:耐心|在线|勿|不要)"
	zhState   = "(?:" + zhBusy + "|" + zhPosition + "|" + zhEstimate + "|" + zhOrder + "|" + zhPatient + ")"
	// The part of zhState that a person hardly says before other words.
	zhQueued = "(?:" + zhLine + zhIsBusy + "|" + zhNoneFree + "|" + zhAhead + "|您" + zhNow + "(?:排在|是)第" + zhNumber + "[位个名]|" + zhCount + "|" +
		zhYours + zhNow + "(?:已经?进入(?:人工|等待|等候)?|正在)排队|^" + zhNow + "正在排队中|" + zhEstimate + "|" + zhInOrder + zhServe + "|" + zhPatient + ")"
	zhLate   = "让您(?:长时间)?(?:久等|等候|等待)了?"
	zhThanks = "(?:感谢|谢谢)您?的?(?:耐心(?:等待|等候)?|等待|等候|来电|致电|配合|理解|支持)(?:(?:与|和)(?:配合|理解|支持))?|谢谢"
	zhPolite = "您好|你好|尊敬的(?:客户|用户|旅客|乘客|市民)(?:朋友)?|对不起|不好意思|(?:非常|很|十分)?抱歉|" + zhLate + "|" +
		"(?:由此)?(?:给|为|对)您(?:带来|造成)的?不便|敬?请您?(?:谅解|见谅|理解|知悉)|" + zhThanks + "|" +
		"您的来电对我们(?:非常|很|十分)?重要|您的来电(?:我们)?已经?(?:收到|受理)|我们(?:非常|很|十分)?重视您的来电"
	zhSoon     = "(?:(?:我们|(?:我们的?)?(?:" + zhAgent + "|工作人员))(?:将|会)?|将|会)(?:尽快|很快)(?:安排" + zhAgent + ")?(?:为您(?:接通|接听|转接|服务)|接听您的(?:来电|电话))"
	zhFact     = "(?:" + zhPolite + "|" + zhBusy + "|" + zhCrowd + "|" + zhPosition + "|" + zhEstimate + "|" + zhOrder + "|" + zhSoon + ")"
	zhDone     = "(?:" + zhHold + "|" + zhFact + ")"
	zhTransfer = "(?:(?:系统|我们|(?:您(?:的|拨打的|需要的))?(?:电话|来电|服务))?(?:正在|正|即将|马上)(?:努力)?(?:为您)?" +
		"(?:(?:转接|接通|接入|分配)(?:" + zhAgent + "|人工(?:服务)?)?|(?:安排|呼叫|查找|寻找|联系)(?:空闲的?)?" + zhAgent + ")中?|" +
		"(?:电话|来电|" + zhAgent + "|人工(?:服务)?)?(?:转接|接通|接入|分配)中|(?:" + zhAgent + "|人工(?:服务)?)正在接入中?|" +
		"(?:稍后|下一位)?" + zhAgent + "(?:将|会|很快|即将|马上)+(?:为您(?:服务|接听)|接听您的(?:来电|电话)|就来))"
	// Part of the name may be a label: "感谢致电中国移动，挂断电话". So zhIntro,
	// which comes before a key, has no welcome.
	zhWelcome = "(?:欢迎|感谢)您?(?:致电|拨打|来电)[^请按转您*#]{1,20}(?:中心|热线|公司|集团|银行|保险|证券|移动|联通|电信|航空|速运|快递|商城|平台|客服|电话|法院|医院)"
	zhNotice  = "(?:" + zhTransfer + "|" +
		"(?:您的|本次|此次?)?(?:通话|来电|电话|服务)(?:可能|将|会|全程)*被?录音|为了?(?:保证|保障|提升|提高)(?:我们的)?服务(?:质量|品质)|为了?能?(?:(?:给|向)您提供)?更(?:好|优质)[地的]?(?:为您)?服务|" +
		"(?:我们|客服|(?:客服|服务)?热线)(?:将|会)?(?:全天候?|(?:24|二十四)小时)(?:竭诚)?为您服务)"
	zhOpen  = "(?:" + zhWelcome + "|" + zhNotice + ")"
	zhCalm  = "(?:" + zhOpen + "|" + zhDone + ")*" + zhDone
	zhIntro = "(?:(?:" + zhNotice + "|" + zhDone + ")*" + zhDone + ")?"
	zhGoOn  = "继续(?:耐心)?(?:等待|等候|排队(?:等候|等待)?|等|保持通话|在线等待|在线等候)"
	zhWait  = "(?:" + zhGoOn + "|保持在线|留在队列中)"
	zhCase  = "(?:如(?:果)?|若|如若)(?:您|你)?(?:还|仍|仍然)?(?:需(?:要)?|想(?:要)?|要|希望|愿意|选择)?"
	zhIf    = "(?:" + zhCase + "|要)"
	zhKnown = "(?:" + zhFor + "|" + zhOpen + "|" + zhDone + ")"
	// "保持在线" is no condition without zhIf, nor is zhBare after a "请不要挂机".
	zhBare  = "(?:(?:" + zhOpen + "|" + zhFact + ")*" + zhFact + ")?" + zhGoOn
	zhLead  = "(?:" + zhKnown + "*(?:" + zhFor + "|" + zhDone + "))?(?:" + zhGoOn + "|" + zhIf + zhWait + ")"
	zhPress = "(?:则|就)?(?:请您?)?(?:在[0-9一二三四五六七八九十]{1,2}秒内)?按(?:下)?(?:数字键?)?([0-9*#零〇一幺二两三四五六七八九星井](?:号)?)键?"
	zhEnd   = "(?:(?:否则|不需要)请(?:直接)?(?:挂机|挂断)|(?:否则|(?:如|若)?您?(?:在?" + zhNumber + "秒(?:钟)?内)?(?:不|未)(?:按键?|操作))(?:系统|(?:本次)?通话)?(?:将|会|将会)?(?:在" + zhNumber + "秒(?:钟)?后)?(?:自动|被)*(?:挂断|挂机|结束)(?:本次)?(?:通话|电话)?)?" +
		"(?:" + zhThanks + ")?"
	enNumber  = "(?:[0-9]{1,3}|one|two|three|four|five|six|seven|eight|nine|ten|several)"
	enAgent   = "(?:agent|representative|operator|advisor|specialist)"
	enSorry   = "(?:(?:we (?:are|re)|i (?:am|m)) )?(?:so |very )?sorry(?: (?:for|about) (?:the|your) (?:long )?(?:delay|wait)| to keep you waiting)?"
	enIsBusy  = "(?:" + enAgent + "s|lines) are (?:currently |still )?(?:busy(?: at the moment| right now)?|(?:busy )?(?:assisting|helping) other (?:customers|callers))"
	enAllBusy = "(?:all (?:of )?(?:our )?" + enIsBusy + "|we (?:are|re) (?:currently |still )*(?:assisting|helping) other (?:customers|callers))"
	enBusy    = "(?:" + enAllBusy + "|our " + enIsBusy + ")"
	enCrowd   = "(?:(?:we (?:are|re) (?:currently )?experiencing|due to) (?:(?:a )?(?:unusually )?high(?:er)?(?: than (?:normal|usual|expected))? (?:call volumes?|volumes? of calls)|longer than (?:normal|usual|expected) wait(?:ing)? times)|" +
		"(?:your |the )?(?:(?:wait|hold) times?|wait) (?:is|are|may be) longer than (?:normal|usual|expected))"
	enPlace = "(?:you (?:are|re) (?:currently )?(?:caller )?number " + enNumber + "(?: in (?:the )?(?:queue|line))?|you (?:are|re) (?:next|still) in (?:the )?(?:queue|line)|" +
		"(?:you (?:are|re)|your call is) (?:now |currently )?in (?:the|a) queue|you have been placed in (?:a|the) queue)"
	enPosition = "(?:" + enPlace + "|you (?:are|re) now in line|you have been placed on hold|there (?:are|is) " + enNumber + " (?:callers?|customers?|people) ahead of you)"
	enEstimate = "(?:your|the) (?:estimated|expected|approximate|average|current) (?:wait|waiting|hold) time is (?:about |approximately |less than )?" + enNumber + "(?: to " + enNumber + ")? (?:minutes?|seconds?)"
	enOrder    = "(?:and )?(?:your call|calls) (?:will be|are) answered (?:in the order (?:in which )?(?:it was |they (?:are|were) )?received|by the next available " + enAgent + "|shortly|soon|as soon as possible)"
	enState    = "(?:" + enBusy + "|" + enPosition + "|" + enEstimate + "|" + enOrder + ")"
	enQueued   = "(?:" + enAllBusy + "|" + enPlace + ")"
	enAsk      = "please (?:continue to )?(?:hold(?: the line)?|wait|be patient|(?:do not|don t) hang up|(?:stay|remain) (?:on (?:the )?line|on hold))"
	enTo       = "(?: to (?:an?|the|our)(?: next)?(?: available)? " + enAgent + ")?"
	enHold     = "(?:" + enAsk + "(?: while (?:we (?:connect|transfer) (?:you|your call)" + enTo + "|your call is (?:being )?(?:connected|transferred)" + enTo + "|we find an available " + enAgent + "))?|" + enWait + ")"
	enFor      = enAsk + " for the next available " + enAgent
	enThanks   = "(?:thank you|thanks)(?: for (?:your (?:continued )?(?:patience|call)|waiting|holding|calling|continuing to hold))?"
	enPolite   = "(?:hello|hi)(?: there)?|(?:and )?" + enThanks + "|we (?:appreciate|value) your (?:patience|call)|your call is (?:very )?important to us|" + enSorry + "|we apologi[sz]e for (?:the|any) (?:long )?(?:delay|wait|inconvenience)"
	enSoon     = "(?:and )?(?:we|someone|an? " + enAgent + "|(?:the|our) next available " + enAgent + ") (?:will|ll) (?:be (?:right )?with you|answer your call|assist you)(?: shortly| soon| as soon as (?:possible|we can))?"
	enDone     = "(?:" + enPolite + "|" + enBusy + "|" + enCrowd + "|" + enPosition + "|" + enEstimate + "|" + enOrder + "|" + enHold + "|" + enSoon + ")"
	// Any word of a name but to, if, for and press, which begin a label.
	enName = "(?: (?:[a-z0-9]|[a-hj-su-z0-9][a-z0-9]|i[a-eg-z0-9]|t[a-np-z0-9]|[a-eg-z0-9][a-z0-9]{2}|f[a-np-z0-9][a-z0-9]|fo[a-qs-z0-9]|[a-z0-9]{4}|[a-z0-9]{6,}|" +
		"[a-oq-z0-9][a-z0-9]{4}|p[a-qs-z0-9][a-z0-9]{3}|pr[a-df-z0-9][a-z0-9]{2}|pre[a-rt-z0-9][a-z0-9]|pres[a-rt-z0-9])){1,6}"
	enWelcome = "(?:welcome to|thank you for calling)" + enName
	enQuality = "for (?:quality (?:assurance|and training)|training and quality)(?: purposes)?"
	enNotice  = "(?:" + enQuality + "|(?:(?:this|your) call|calls) (?:may|will) be (?:monitored|recorded)(?: (?:or|and) (?:monitored|recorded))?(?: (?:" + enQuality + "|for quality(?: purposes)?))?|" +
		"(?:(?:we (?:are|re) )?(?:now )?(?:connecting|transferring) (?:you|your call)|your call is being (?:connected|transferred))" + enTo + ")"
	enOpen  = "(?:" + enWelcome + "|" + enNotice + ")"
	enCalm  = "(?:(?:" + enOpen + "|" + enDone + ") )*" + enDone
	enIntro = "(?:(?:(?:" + enNotice + "|" + enDone + ") )*" + enDone + " )?"
	enWait  = "(?:continue (?:to wait|to hold|waiting|holding|on hold)|keep (?:waiting|holding)|(?:remain|stay) (?:on (?:the )?line|on hold|in (?:the )?(?:queue|line)))"
	enCase  = "if you (?:would like|d like|wish|want) to "
	enLead  = "(?:(?:(?:" + enFor + "|" + enOpen + "|" + enDone + ") )*(?:" + enFor + "|" + enDone + ") )?(?:" + enCase + "|to )" + enWait
	enPress = "(?:please )?press (?:the )?([0-9*#]|zero|one|two|three|four|five|six|seven|eight|nine|star|asterisk|pound|hash)(?: key| button)?"
	enLeft  = "(?:or|otherwise) (?:your|the) call will be disconnected"
	enEnd   = "(?: now)?(?: " + enLeft + ")?(?: " + enThanks + ")?"
)

var (
	// Only these tightly constrained incomplete announcements are eligible
	// for joining with the next *final* result. A negation, menu, arbitrary
	// preceding fragment or an ambiguous key can never authorize an action.
	waitLead    = regexp.MustCompile("^(?:" + zhLead + "(?:请您?)?|" + enLead + "(?: please)?)$")
	keyLead     = regexp.MustCompile("^(?:" + zhLead + "(?:请您?)?按(?:下)?(?:数字键?)?|" + enLead + " (?:please )?press(?: the)?)$")
	keyOnly     = regexp.MustCompile("^(?:" + zhPress + zhEnd + "|" + enPress + enEnd + ")$")
	timeoutTail = regexp.MustCompile("^(?:" + zhEnd + "|" + enLeft + "(?: " + enThanks + ")?|" + enThanks + ")$")
	timeoutLead = regexp.MustCompile("^(?:否则|(?:如|若)?您?(?:在?" + zhNumber + "秒(?:钟)?内)?(?:不|未)|(?:or|otherwise)\\b)")
	oneBreath   = regexp.MustCompile("(?:按|(?i:press))[^,，.。;；、:：!！]*(?:继续|(?i: to ))")
	// More harmless sentences may follow a key that came last. After "请按1，
	// 继续等待，" they may belong to a second choice.
	zhKeyLast = zhLead + zhPress + zhEnd + zhDone + "*"
	enKeyLast = enLead + " " + enPress + enEnd + "(?: " + enDone + ")*"
	keyLast   = regexp.MustCompile("^(?:" + zhKeyLast + "|" + enKeyLast + ")$")
	zhCommand = regexp.MustCompile("^(?:" + zhKeyLast + "|" + zhIntro + zhPress + "(?:以|即可|可以|来)?" + zhGoOn + "(?:人工(?:客服|服务|坐席|座席)?|接听|接通)?" + zhEnd + ")$")
	enCommand = regexp.MustCompile("^(?:" + enKeyLast + "|" + enIntro + enPress + "(?: now)? to " + enWait + enEnd + ")$")
	repeatCue = regexp.MustCompile(`(?:我|为您)?(?:再|再次)?(?:重复|再说|重申)(?:一遍|一次)|\b(?:i repeat|let me repeat|once again|to repeat|again)\b`)
	// A short "press 1" may confirm an explicit restatement but never
	// authorize a key press by itself.
	shortKey = regexp.MustCompile("^(?:" + zhPress + "|" + enPress + ")$")
	// Other interactive or sensitive prompts always need the owner.
	interactive = regexp.MustCompile("按|(?:拨打?|点击|摁|(?:^|请您?)点)(?:数字键?)?[0-9*#零〇一幺二两三四五六七八九星井](?:[^0-9零〇一幺二两三四五六七八九十百]|$)|输入|选择|验证码|密码|证件|身份证|银行卡|账号|帐号|回拨|退订|付费|收费|扣费|同意|授权|确认|留言|转账|支付|开通|取消|办理|请说出|" +
		`\b(?:hit|push|tap|touch) (?:the )?(?:button )?(?:[0-9*#]|(?:zero|one|two|three|four|five|six|seven|eight|nine|star|pound|hash)\b)|\b(?:press|dial|enter|select|choose|confirm|accept|agree|authorize|pay|payment|charge|cancel|subscribe|code|password|pin|account|callback|call back|leave a message|voicemail)\b`)
	humanVoice = regexp.MustCompile("^喂|^(?:在吗|hello hello)$|工号|请问|贵姓|怎么称呼|哪位|麻烦您|很高兴为您服务|有什么.{0,6}帮|请(?:讲|说(?:[^出]|$))|" +
		"(?:我|这边)(?:这边|去|来|马上|现在|先|再|就|会|将|能|可以|需要)*(?:(?:帮|给|为|替)[您你]|查|看|问|核实|核对)|" +
		"(?:马上|正在|现在|立即|立刻|这就|先)(?:帮|给|为|替)[您你](?:查|看|问|核实|核对|处理|登记|记录|解决|反馈|联系)|(?:查|看|问|核实|核对|处理|了解|登记|记录)一下|" +
		"听得[到见]|(?:^|[^就快将上轮])轮?到您了(?:[^会将时后自]|$)|不用(?:再?排队|再?等[待候]?)(?:了|现在|我(?:[^们]|$))|我是|我姓|我叫|您说|您刚才|您还在(?:线)?吗|我这边是|您需要什么|您找谁|您是(?:要|想|需要)|(?:^|[^请])[您你](?:先|再)?稍[等候]|(?:^|[^稍])等一(?:下|会)|" +
		`\b(?:this is|speaking|(?:how|what) (?:can|may|could) (?:i|we)|(?:may|can|could) i (?:have|ask|know|get)|what do you need|can you hear me|are you (?:still )?there|go ahead|my name is|i (?:can|will|ll) help|` +
		`(?:i|let me)(?: (?:ll|will|can|am|m|going to|need to|just|quickly))* (?:check|look|see|pull|find|get|bring|take|open|verify)|i (?:have|ve|had|understand))\b`)
	// Offers of help are a person's, unless they are about later or elsewhere.
	humanOffer = regexp.MustCompile("有什么(?:需要|事|.{0,6}(?:服务|效劳|问题))|需要什么|(?:^|[^如果若])您需要咨询|您的问题是|为您服务")
	notAnOffer = regexp.MustCompile("有什么(?:需要|问题)您?(?:可以?|请)(?:登录|关注|访问|拨打|查看|下载|搜索|添加|使用|通过)|(?:将|会|尽快|很快|稍后|即将|安排|顺序|次序|继续|竭诚|小时|全天|更好|更优质).{0,8}为您服务|为您服务的?时间")
	// Recordings say these, though parts of them read like the above.
	recordedHelp = regexp.MustCompile(zhTransfer + "|" + zhAwait + zhAgent + "为您服务|" + zhHold)
	// Whoever picks up apologizes in the words of the recordings.
	apology = regexp.MustCompile("(?:^|[^免])让您.{0,3}(?:久等|等候|等待|排队)|久等了|您排队.{0,3}久|" +
		`\bsorry (?:(?:for|about) (?:the|your|this|that) (?:long )?(?:wait|delay|hold|queue)|(?:to (?:keep|have kept)|for (?:keeping|leaving)) you (?:waiting|on hold)|you (?:were|had to|have been|ve been) (?:waiting|wait|on hold))\b`)
	toldToStay = regexp.MustCompile(zhHold)
	bareWait   = regexp.MustCompile("^" + zhBare)
	// "请不要挂机，谢谢，继续等待，请按0" only tells the caller to stay: the key is
	// another choice's.
	stayThenKey = regexp.MustCompile("(?:" + zhFor + "|" + zhHold + ")" + zhBare + zhPress)
	// Known word by word, whoever says it.
	knownTalk = regexp.MustCompile("^(?:(?:" + zhFor + "|" + zhOpen + "|" + zhDone + ")+|(?:(?:" + enFor + "|" + enOpen + "|" + enDone + ")(?: |$))+)$")
	// In such talk these are the words of whoever picks up, unless the rest
	// holds something said only while the queue goes on.
	personal = regexp.MustCompile(`您好|你好|让您|久等|对不起|不好意思|抱歉|麻烦您|稍等|[午上]好|\b(?:hello|hi|hey|sorry|apologies|good (?:morning|afternoon|evening))\b`)
	// Recordings say this too, just after the rest.
	pleaseWait = regexp.MustCompile("^麻烦您(?:继续|耐心|在线)*(?:稍[候后]|等[候待])(?:片刻)?$")
	// Even among other words these are not a person's.
	queueState = regexp.MustCompile(zhQueued + "|" + enQueued)
	// Unless the caller is to answer.
	asksCaller = regexp.MustCompile("报一下|报给我|告诉我|留[个下]|(?:要|是|办)什么|吗$|\\b(?:(?:tell|give) me|what (?:s|is)|(?:do|can|could|would) you (?:want|like|need|have|give|tell))\\b")
	queueFact  = regexp.MustCompile(zhState + "|" + enState + "|" + zhOpen + "|" + zhFor + "|" + zhSoon + "|" +
		"^[^久]*" + zhCrowd + "请您?稍[候后]|继续(?:耐心|在线)*(?:等候|等待|排队|保持)(?:[^片一]|$)|尊敬的|不便|敬请|来电(?:对|我们|已)|重视您|" +
		enOpen + "|" + enFor + "|" + enSoon + `|\b(?:we (?:are|re) (?:so |very )?sorry|we (?:apologi[sz]e|appreciate|value)|important|continue to)\b`)
	haltVoice    = regexp.MustCompile("稍后(?:再[拨试打]|(?:重新)?(?:拨打|致电))|改日再拨|重新拨打|暂时无法接通|请您?挂机|(?:即将|将)(?:会|在.{1,4}(?:秒钟?|分钟)后|自动|被|为您)*(?:挂断|挂机|断开|结束)|已超时|已经?下班|再见|已经接通|已为您接通|已被接通|无人接听|停止等候|退出排队|不需要继续|不必继续|\\b(?:call (?:us )?(?:again|back) later|unable to take|hang up now|no longer|(?:will|ll) (?:now )?be disconnected|will now end|try (?:your call )?(?:again )?later|good ?bye)\\b")
	machineVoice = regexp.MustCompile("系统|欢迎致电|感谢致电|正在为您转接|请勿挂机|请不要挂机|\\b(?:automated|welcome to|your call is important|thank you for calling)\\b")
	// One of these among other words is still a recording. A person too says
	// "请稍等", "请不要挂机" or "please hold" and gives thanks for the waiting.
	queueVoice = regexp.MustCompile(zhQueued + "|" + enQueued + "|" + enCrowd + "|正在为您(?:转接|接通|接入)|(?:咨询|来电|进线|排队)人数|来电顺序|呼入顺序|排队顺序|先后顺序|等待|等候|排队|繁忙|都在忙|全忙|为其他客户服务|欢迎致电|来电对我们|通话.{0,8}录音|^音乐$|^背景音乐$|" +
		"^ 如果?您(?:不想|不愿意?)$|" +
		`\b(?:on hold|in (?:the |a )?(?:queue|line)|your call is|you are caller number|if you (?:stay|remain|hang up)|currently (?:busy|assisting)|next available|call may be recorded|hold music|music|silence)\b`)
	waitThanks = regexp.MustCompile("(?:感谢|谢谢)您?的?(?:耐心|一直)?(?:排队)?(?:等待|等候|排队)|" + zhLate + `|\b(?:thank you|thanks)(?: (?:so|very) much)? for (?:waiting|holding|being|staying) (?:on hold|in (?:the )?(?:queue|line))\b`)
	casual     = regexp.MustCompile("我(?:[^们行司局院中公]|$)|先生|女士|刚才|刚刚|今天|明天|的人(?:[^数员]|$)|师傅|审核|久了|辛苦|排队(?:处理|取号)|联系您|给您回复|[啊哦呢嘛呀嗯哎唉诶]|[哈吧]$|\\b(?:i|my|sir|madam|okay)\\b")
	// What was said before a key: harmless as a whole, only at its beginning,
	// or queue talk in which a label may still hide. A condition of its own
	// also makes a beginning. Music is harmless only if nothing else is said:
	// "收听音乐，请按1".
	calm      = regexp.MustCompile("^(?:" + zhCalm + "|" + enCalm + ")$")
	calmStart = regexp.MustCompile("^(?:" + zhCalm + "|" + zhCase + zhWait + "|(?:" + enCalm + "|" + enCase + enWait + ")(?: |$))")
	music     = regexp.MustCompile("^(?:(?:背景)?音乐|(?:hold )?music|silence)$")
	openTalk  = regexp.MustCompile("^(?:(?:" + zhOpen + "|" + zhDone + ")+|(?:(?:" + enOpen + "|" + enDone + ")(?: |$))+)$")
	nameless  = regexp.MustCompile("^(?:(?:" + zhNotice + "|" + zhDone + ")+|(?:(?:" + enNotice + "|" + enDone + ")(?: |$))+)$")
	keyWords  = map[string]string{
		"零": "0", "〇": "0", "一": "1", "幺": "1", "二": "2", "两": "2", "三": "3", "四": "4", "五": "5",
		"六": "6", "七": "7", "八": "8", "九": "9", "星": "*", "井": "#",
		"zero": "0", "one": "1", "two": "2", "three": "3", "four": "4", "five": "5", "six": "6", "seven": "7",
		"eight": "8", "nine": "9", "star": "*", "asterisk": "*", "pound": "#", "hash": "#",
	}
)

func queuePrompt(text string) (kind, key string) {
	return new(queuePrompts).classify(text)
}

func commandKey(s string, restatement bool) string {
	for _, re := range []*regexp.Regexp{zhCommand, enCommand, shortKey} {
		if re == shortKey && !restatement {
			break
		}
		if match := re.FindStringSubmatch(s); match != nil && !stayThenKey.MatchString(s) {
			k := strings.TrimSuffix(match[1]+match[2], "号")
			if v := keyWords[k]; v != "" {
				return v
			}
			return k
		}
	}
	return ""
}

func normalPrompt(text string) string {
	// ASR may use full-width digits, Chinese punctuation and spaces between
	// English words and numbers. Keep the two non-digit DTMF keys intact.
	s := strings.Map(func(r rune) rune {
		if r >= '！' && r <= '～' {
			r -= '！' - '!'
		}
		if r != '*' && r != '#' && unicode.IsPunct(r) {
			return ' '
		}
		return unicode.ToLower(r)
	}, text)
	// Spaces matter between Latin words only, also in a Chinese statement.
	var b strings.Builder
	last := '一'
	for _, word := range strings.Fields(s) {
		first, _ := utf8.DecodeRuneInString(word)
		if !unicode.Is(unicode.Han, last) && !unicode.Is(unicode.Han, first) && !(unicode.IsDigit(last) && unicode.IsDigit(first)) {
			b.WriteByte(' ')
		}
		b.WriteString(word)
		last, _ = utf8.DecodeLastRuneInString(word)
	}
	return b.String()
}

var (
	// "按照来电顺序" describes the queue and is not a DTMF instruction, nor is
	// "keep in touch 24 hours a day".
	ordinalWords = regexp.MustCompile("按照|按" + zhOrdinal + `|\bin touch\b|\bone of\b`)
	// Whoever may go on waiting is still in the queue.
	orLater = regexp.MustCompile("(继续(?:耐心|在线)*(?:等待|等候|排队|保持在线|保持通话)(?:您?也可以?|或者?))(?:您?也?可以?|选择|请您?)*稍后(?:再拨|(?:重新)?(?:拨打|致电))|" +
		`\b((?:please|continue to) (?:continue to )?(?:hold|wait|stay on the line) or )(?:please )?(?:call (?:us )?again later|try (?:your call )?(?:again )?later)\b`)
)

func interactivePrompt(s string) bool {
	return interactive.MatchString(ordinalWords.ReplaceAllString(s, ""))
}

func queueEnds(s string) bool {
	return haltVoice.MatchString(orLater.ReplaceAllString(s, "$1$2"))
}

// ownWords reports whether s has words that recordings do not use.
func ownWords(s string) bool {
	if !humanVoice.MatchString(s) && !humanOffer.MatchString(s) {
		return false
	}
	s = recordedHelp.ReplaceAllString(s, " ")
	return humanVoice.MatchString(s) || humanOffer.MatchString(notAnOffer.ReplaceAllString(s, ""))
}

func soundsHuman(s string) bool {
	switch {
	case ownWords(s):
		return true
	case !personal.MatchString(s):
		return false
	case knownTalk.MatchString(s):
		return !queueFact.MatchString(s)
	default:
		return apology.MatchString(s) && !waitLead.MatchString(s)
	}
}

// soundsQueued reports whether s can only be a recording: known word by word,
// or with something in it that people do not say when they pick up. After
// "您好" or "sorry" a word like 等待 is not enough, nor "客服很忙，单号报一下".
func soundsQueued(s string) bool {
	return knownTalk.MatchString(s) || queueWords(s) && (!personal.MatchString(s) || queueState.MatchString(s) && !asksCaller.MatchString(s))
}

func queueWords(s string) bool {
	return queueVoice.MatchString(waitThanks.ReplaceAllString(s, " ")) && !casual.MatchString(s)
}

func question(text string) bool { return strings.ContainsAny(text, "？?") }

// The apostrophe of "we're" is not a quotation mark.
var contraction = regexp.MustCompile(`([A-Za-z])['’]([A-Za-z])`)

func quotedOrQuestion(text string) bool {
	return question(text) || strings.ContainsAny(contraction.ReplaceAllString(text, "$1$2"), "“”「」『』《》‘’'\"")
}

func (q *queuePrompts) classify(text string) (kind, key string) {
	s := normalPrompt(text)
	if s == "" {
		return "", ""
	}
	// Do not strip questions or quotations and then press a key on them.
	if quotedOrQuestion(text) && interactivePrompt(s) {
		return "attention", ""
	}
	// A complete request opens a new turn. Only an explicit repetition
	// cue can link a follow-up item to the previous one. The turn collector
	// has already validated any narrowly permitted split commands.
	previous, echo := q.lastKey, q.repeatNext
	q.lastKey, q.repeatNext = "", false
	if cue := repeatCue.FindStringIndex(s); cue != nil {
		first, rest := strings.TrimSpace(s[:cue[0]]), strings.TrimSpace(s[cue[1]:])
		if first != "" {
			k := commandKey(first, false)
			if echo || k == "" || (rest == "" && s[cue[0]:cue[1]] == "again") ||
				(rest != "" && commandKey(rest, true) != k) {
				return "attention", ""
			}
			q.lastKey, q.repeatNext = k, rest == ""
			return "press", k
		}
		if previous == "" {
			return "attention", ""
		}
		if rest == "" {
			q.lastKey, q.repeatNext = previous, true
			return "", ""
		}
		s, echo = rest, true
	}
	if echo {
		if previous != "" && commandKey(s, true) == previous {
			q.lastKey = previous
			return "", ""
		}
		return "attention", ""
	}
	if k := commandKey(s, false); k != "" {
		q.lastKey = k
		return "press", k
	}
	switch {
	case interactivePrompt(s), queueEnds(s):
		return "attention", ""
	case strings.Contains(s, "this is an automated") && queueVoice.MatchString(s) && !question(text):
		return "waiting", ""
	case soundsHuman(s):
		// An apology in an unfamiliar recording: let the model or the owner
		// decide, unless other words are a person's.
		if !knownTalk.MatchString(s) && apology.MatchString(s) {
			if rest := apology.ReplaceAllString(s, " "); queueWords(rest) && !soundsHuman(rest) {
				return "attention", ""
			}
		}
		return "human", ""
	case soundsQueued(s) && !question(text):
		return "waiting", ""
	default:
		// Anything unfamiliar could already be a person.
		return "attention", ""
	}
}
