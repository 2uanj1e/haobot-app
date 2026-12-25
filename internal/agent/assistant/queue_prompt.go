package assistant

import (
	"regexp"
	"strings"
	"unicode"
)

// An item can be redelivered long after later turns. Never infer a duplicate
// from timing or identical wording: the IVR may be asking again after a miss.
type queuePrompts struct {
	seen       map[string]bool
	lastKey    string // only for an explicitly announced restatement
	repeatNext bool   // "I repeat" was split off from the phrase that follows
}

func (q *queuePrompts) final(id, text string) (kind, key string) {
	if strings.TrimSpace(id) != "" {
		if q.seen[id] {
			return "", ""
		}
		if q.seen == nil {
			q.seen = make(map[string]bool)
		}
		q.seen[id] = true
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
const (
	zhBusy = "(?:目前|当前|现在)?(?:所有(?:的)?)?(?:客服人员|客服代表|客服|坐席|座席|话务员|人工坐席|人工座席|线路)" +
		"(?:都|全|全都|均|正|正在|仍然)?(?:在忙|忙碌|繁忙|忙|为其他客户服务|在通话中)"
	zhPosition = "您(?:的)?前面(?:还)?有[0-9零一二两三四五六七八九十百]{1,4}位(?:用户|来电人|客户)?(?:正在|在)?(?:排队|等候|等待)"
	zhNumber   = "[0-9零一二两三四五六七八九十百]{1,4}"
	zhEstimate = "(?:预计|预估)(?:还需|需要|您的)?(?:等待|等候|排队)(?:时间)?(?:为|是|约为|约)?" + zhNumber + "(?:分钟|秒钟|秒)"
	zhHold     = "(?:请您?(?:勿|不要|别)(?:挂机|挂断(?:电话)?)|请您?(?:继续)?(?:耐心)?(?:等候|等待|稍候)|请保持通话)"
	zhIntro    = "(?:您好|你好|对不起|很抱歉|抱歉|感谢您的耐心等待|感谢您的等待|" +
		zhBusy + "|" + zhPosition + "|" + zhEstimate + "|" + zhHold + ")*"
	zhWait  = "(?:继续(?:耐心)?(?:等待|等候|排队(?:等候|等待)?|等|保持通话|在线等待|在线等候)|保持在线|留在队列中|(?:为(?:了)?)?(?:保持|保留)(?:(?:您|你)的?)?排队位置)"
	zhIf    = "(?:(?:如(?:果)?|若|如若)(?:您|你)?(?:还|仍|仍然)?(?:需(?:要)?|想(?:要)?|要|希望|愿意|选择)?|请您?|要)?"
	zhPress = "(?:则|就)?(?:请您?)?(?:在[0-9一二三四五六七八九十]{1,2}秒内)?按(?:下)?(?:数字键?)?([0-9*#零〇一幺二两三四五六七八九星井](?:号)?)键?"
	zhEnd   = "(?:(?:否则|(?:如|若)?您?(?:不|未)(?:按键?|操作))(?:系统)?(?:将|会|将会)?(?:在" + zhNumber + "秒(?:钟)?后)?(?:自动)?(?:挂断|挂机|结束)(?:本次)?(?:通话|电话)?)?"
	enBusy  = "all (?:of )?(?:our )?(?:agents|representatives|operators) are (?:currently )?(?:busy|assisting other (?:customers|callers))"
	enIntro = "(?:(?:thank you for (?:your patience|waiting|holding)|your call is (?:very )?important to us|" + enBusy + ") )*"
	enWait  = "(?:continue (?:to wait|to hold|waiting|holding|on hold)|keep (?:waiting|holding)|(?:remain|stay) (?:on (?:the )?line|on hold|in (?:the )?queue)|(?:keep|hold) your place in (?:the )?(?:queue|line))"
	enIf    = "(?:if you (?:would like|wish|want) to |to )?"
	enPress = "(?:please )?press (?:the )?([0-9*#]|zero|one|two|three|four|five|six|seven|eight|nine|star|asterisk|pound|hash)(?: key| button)?"
	enEnd   = "(?: now)?(?: (?:or|otherwise) (?:your|the) call will be disconnected)?"
)

var (
	// Only these tightly constrained incomplete announcements are eligible
	// for joining with the next *final* result. A negation, menu, arbitrary
	// preceding fragment or an ambiguous key can never authorize an action.
	waitLead    = regexp.MustCompile("^(?:" + zhIntro + zhIf + zhWait + "(?:请您?)?|" + enIntro + enIf + enWait + "(?: please)?)$")
	keyLead     = regexp.MustCompile("^(?:" + zhIntro + zhIf + zhWait + "(?:请您?)?按(?:下)?(?:数字键?)?|" + enIntro + enIf + enWait + " (?:please )?press(?: the)?)$")
	keyOnly     = regexp.MustCompile("^(?:" + zhPress + zhEnd + "|" + enPress + enEnd + ")$")
	timeoutTail = regexp.MustCompile("^(?:" + zhEnd + ")$")
	zhCommand   = regexp.MustCompile("^" + zhIntro + "(?:" + zhIf + zhWait + zhPress + "|" + zhPress + "(?:以|即可|可以|来)?" + zhWait + ")" + zhEnd + "$")
	enCommand   = regexp.MustCompile("^" + enIntro + "(?:" + enIf + enWait + " " + enPress + "|" + enPress + "(?: now)? to " + enWait + ")" + enEnd + "$")
	repeatCue   = regexp.MustCompile(`(?:我|为您)?(?:再|再次)?(?:重复|再说|重申)(?:一遍|一次)|\b(?:i repeat|let me repeat|once again|to repeat|again)\b`)
	// A short "press 1" may confirm an explicit restatement but never
	// authorize a key press by itself.
	shortKey = regexp.MustCompile("^(?:" + zhPress + "|" + enPress + ")$")
	// Other interactive or sensitive prompts always need the owner.
	interactive = regexp.MustCompile("按|输入|选择|验证码|密码|证件|身份证|银行卡|账号|帐号|回拨|退订|付费|收费|扣费|同意|授权|确认|留言|转账|支付|开通|取消|办理|请说出|" +
		`\b(?:press|dial|enter|select|choose|confirm|accept|agree|authorize|pay|payment|charge|cancel|subscribe|code|password|pin|account|callback|call back|leave a message|voicemail)\b`)
	greetingOnly = regexp.MustCompile("^(?:喂|你好|您好|hello|hi)$")
	humanVoice   = regexp.MustCompile("^喂|^(?:在吗|请讲|请说|hello hello)$|工号|请问|很高兴为您服务|有什么.{0,6}帮|您(?:好)?请(?:讲|说)|我(?:这边)?(?:来)?(?:帮|给|为)您|听得[到见]|我是|我姓|您说|您刚才|您还在吗|让您久等|您需要什么|您找谁|" +
		`\b(?:this is|speaking|how (?:can|may|could) i|can you hear me|are you (?:still )?there|my name is|let me (?:check|look)|i (?:can|will) help|hello thank you for waiting)\b`)
	haltVoice    = regexp.MustCompile("稍后再拨|稍后再试|重新拨打|暂时无法接通|请挂机|已经接通|已为您接通|已被接通|无人接听|停止等候|退出排队|不想继续|不需要继续|不必继续|如不继续|\\b(?:call (?:us )?(?:again|back) later|unable to take|hang up now|no longer|do not wish|do not want)\\b")
	machineVoice = regexp.MustCompile("系统|欢迎致电|感谢致电|正在为您转接|请勿挂机|请不要挂机|\\b(?:automated|welcome to|your call is important|thank you for calling)\\b")
	queueVoice   = regexp.MustCompile(zhBusy + "|" + enBusy + "|来电顺序|呼入顺序|排队顺序|等待|等候|排队|稍候|稍等|繁忙|都在忙|全忙|不要挂机|不要挂断|请勿挂机|请勿挂断|请保持|为其他客户服务|正在为您转接|欢迎致电|来电对我们|通话.{0,8}录音|^音乐$|^背景音乐$|" +
		`\b(?:please (?:hold|wait|stay|remain)|on hold|in (?:the )?(?:queue|line)|your call is|you are caller number|currently (?:busy|assisting)|next available|thank you for (?:your patience|waiting|holding)|call may be recorded|hold music|music|silence)\b`)
	keyWords = map[string]string{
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
		if match := re.FindStringSubmatch(s); match != nil {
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
	s = strings.Join(strings.Fields(s), " ")
	if strings.ContainsFunc(s, func(r rune) bool { return unicode.Is(unicode.Han, r) }) {
		s = strings.ReplaceAll(s, " ", "")
	}
	return s
}

// "按照来电顺序" describes the queue and is not a DTMF instruction.
var ordinalWords = strings.NewReplacer("按照", "", "按顺序", "", "按来电顺序", "", "按呼入顺序", "")

func interactivePrompt(s string) bool {
	return interactive.MatchString(ordinalWords.Replace(s))
}

func quotedOrQuestion(text string) bool {
	return strings.ContainsAny(text, "？?“”「」『』《》‘’'\"")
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
	case interactivePrompt(s), haltVoice.MatchString(s):
		return "attention", ""
	case strings.Contains(s, "this is an automated") && queueVoice.MatchString(s):
		return "waiting", ""
	case greetingOnly.MatchString(s), humanVoice.MatchString(s):
		return "human", ""
	case queueVoice.MatchString(s):
		return "waiting", ""
	default:
		// Anything unfamiliar could already be a person.
		return "attention", ""
	}
}
