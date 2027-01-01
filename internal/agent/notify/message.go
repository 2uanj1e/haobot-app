package notify

import (
	"cmp"
	"encoding/json"
	"fmt"
	"html"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/f0rmatting/haobot/internal/agent/classify"
	"github.com/f0rmatting/haobot/internal/agent/service"
	"github.com/f0rmatting/haobot/internal/agent/store"
)

// Span is a piece of a Note's meta line; Code marks a number or code that
// is set apart so it can be copied.
type Span struct {
	Text string
	Code bool
}

// Event identifies what prompted a notification.
type Event string

const (
	// EventSMS marks a newly received message.
	EventSMS Event = "sms"
	// EventRinging marks the start of an incoming call.
	EventRinging Event = "ringing"
	// EventMissed marks a call that ended unanswered.
	EventMissed Event = "missed"
	// EventSummary marks the assistant's summary of a call.
	EventSummary Event = "summary"
	// EventTest marks a channel test from settings.
	EventTest Event = "test"
)

// Note is one push message, independent of the channel that renders it.
type Note struct {
	// Event identifies the notification's source.
	Event Event
	// Ref identifies the call shared by related notifications, when known.
	Ref string
	// Quiet keeps a ringing notification passive, including on retries, and
	// a missed call or a summary in quiet mode too, unless the summary is
	// urgent.
	Quiet bool
	// Urgent reports whether the assistant rated the call's urgency high.
	Urgent   bool
	Icon     string // a warning sign when calls cannot come in, else empty
	Title    string
	Tags     []string // shown after the title: category, device
	Meta     []Span   // sender or caller, time
	Headline string   // a one-line gist, shown bold
	Body     string   // the SMS text
	Fields   [][2]string
	Footnote string
	Code     string // a verification code to copy
	Color    string // card colour where supported: blue, green, orange, red, grey

	// For the 号码托管 app (apple.go): the SIM card, the other party's
	// normalised number, who they are (the phone book's name, or the number),
	// and the call record.
	CardID, CardName, Peer, Who string
	CallID                      int64

	botKeyword string // what ends a group-bot message, if not BotKeyword
}

// heading is the plain title line used where a separate title is needed.
func (n Note) heading() string {
	return strings.TrimSpace(n.Icon + " " + strings.Join(append([]string{n.Title}, n.Tags...), " · "))
}

func number(n string) string {
	if n == "" {
		return "未知号码"
	}
	return n
}

// who is a sender or caller: the phone book's name, if any, before the number.
func who(num, name string) []Span {
	if name == "" {
		return []Span{{Text: number(num), Code: true}}
	}
	return []Span{{Text: name + " "}, {Text: number(num), Code: true}}
}

// MessageNote describes an SMS from someone the phone book calls name (or
// ""); a verification code is set apart so it can be copied with one tap,
// or hidden when maskCodes is set.
func MessageNote(m store.Message, name, device string, maskCodes bool) Note {
	n := Note{Event: EventSMS, Title: "短信", Color: "blue",
		CardID: m.DeviceID, CardName: device, Peer: m.Peer, Who: cmp.Or(name, number(m.Sender))}
	if m.Kind == store.KindMMS {
		n.Title = "彩信"
	}
	if m.Category != "" {
		n.Tags = append(n.Tags, m.Category)
	}
	if device != "" {
		n.Tags = append(n.Tags, device)
	}
	n.Meta = append(append([]Span{{Text: "来自 "}}, who(m.Sender, name)...), Span{Text: " · " + m.ReceivedAt.Format("01-02 15:04")})
	body := m.Body
	code := classify.MessageCode(body, m.Category)
	if maskCodes && code != "" {
		body = strings.ReplaceAll(body, code, strings.Repeat("•", len([]rune(code))))
	}
	if m.Kind == store.KindMMS {
		body = "主题：" + cmp.Or(body, "（无主题）")
	}
	n.Body = body
	if !m.Complete {
		n.Footnote = "（这条短信没收全）"
	}
	if code != "" && !maskCodes {
		n.Code = code
		n.Color = "green"
	}
	return n
}

// summary mirrors the assistant's note (package assistant).
type summary struct {
	Caller, Purpose, Urgency, Callback, Category, Brief, Error string
}

// CallNote describes a call event; name is the phone book's name for the
// number, or "".
func CallNote(e service.CallEvent, name string) Note {
	r := e.Record
	var ref string
	if r.ID != 0 {
		ref = fmt.Sprintf("call-%d", r.ID)
	}
	var tags []string
	if e.DeviceName != "" {
		tags = []string{e.DeviceName}
	}
	at := " · " + r.StartedAt.Format("01-02 15:04")
	n := callNote(e, name)
	switch e.Kind {
	case service.CallEventRinging:
		n.Event, n.Ref, n.Quiet, n.Title, n.Tags, n.Color = EventRinging, ref, e.Quiet, "来电", tags, "orange"
		n.Meta = append(who(r.Number, name), Span{Text: " 正在打来" + at})
		return n
	case service.CallEventMissed:
		n.Event, n.Ref, n.Quiet, n.Title, n.Tags, n.Color = EventMissed, ref, e.Quiet, "未接来电", tags, "red"
		n.Meta = append(who(r.Number, name), Span{Text: at})
		return n
	}
	var s summary
	json.Unmarshal([]byte(r.Summary), &s)
	n.Event, n.Ref, n.Quiet, n.Title, n.Tags, n.Color = EventSummary, ref, e.Quiet, "AI 代接", tags, "blue"
	n.Headline, n.Footnote = s.Brief, s.Error
	n.Meta = append(who(r.Number, name), Span{Text: at})
	if !r.AnsweredAt.IsZero() && !r.EndedAt.IsZero() {
		n.Meta = append(n.Meta, Span{Text: " · 通话 " + talkTime(r.EndedAt.Sub(r.AnsweredAt))})
	}
	var urgency string
	if s.Urgency == "高" {
		n.Urgent = true
		n.Color = "red"
		urgency = "急"
	}
	if s.Caller == "未说明" {
		s.Caller = ""
	}
	if s.Error != "" || noCallback.MatchString(s.Callback) {
		s.Callback = ""
	}
	if !spamCall.MatchString(s.Category) {
		s.Category = ""
	}
	for _, row := range [][2]string{{"对方", s.Caller}, {"来意", s.Purpose}, {"急不急", urgency}, {"回电", s.Callback}, {"类别", s.Category}} {
		if row[1] != "" {
			n.Fields = append(n.Fields, row)
		}
	}
	return n
}

// What a summary says that is not worth a line, and the categories that are:
// the same rules as callBackText and spamCall in ui/src/pages/Calls.tsx.
var (
	noCallback = regexp.MustCompile(`^(不需要|不用|无需|不必)[^急，,。；;、\s]{0,6}[。.！!]?$|^(无|否|没有)[。.！!]?$`)
	spamCall   = regexp.MustCompile(`推销|骚扰|诈骗`)
)

// talkTime is the length of a call, worded as in the app and on the web page.
func talkTime(d time.Duration) string {
	s := max(0, int(d.Seconds()))
	m := s / 60
	switch {
	case m == 0:
		return fmt.Sprintf("%d 秒", s)
	case m < 60 && s%60 == 0:
		return fmt.Sprintf("%d 分钟", m)
	case m < 60:
		return fmt.Sprintf("%d 分 %d 秒", m, s%60)
	case m%60 == 0:
		return fmt.Sprintf("%d 小时", m/60)
	}
	return fmt.Sprintf("%d 小时 %d 分", m/60, m%60)
}

// callNote fills in what the 号码托管 app needs about a call.
func callNote(e service.CallEvent, name string) Note {
	r := e.Record
	return Note{CardID: r.DeviceID, CardName: e.DeviceName, Peer: r.Peer, Who: cmp.Or(name, number(r.Number)), CallID: r.ID}
}

// TestNote is sent by the settings page's test button.
func TestNote() Note {
	return Note{Event: EventTest, Title: "号码托管测试消息", Color: "green", Body: "推送正常"}
}

// ---- Telegram HTML ----

var esc = html.EscapeString

// HTML renders a note for Telegram's HTML parse mode, within its length
// limit. The body is shortened before escaping: cutting the escaped text
// could split an entity or a tag, and Telegram rejects such a message.
func (n Note) HTML() string {
	out := n.html()
	for body := []rune(n.Body); utf8.RuneCountInString(out) > maxMessage && len(body) > 0; {
		body = body[:len(body)*3/4]
		n.Body = string(body) + "…"
		out = n.html()
	}
	return out
}

func (n Note) html() string {
	var b strings.Builder
	if n.Icon != "" {
		b.WriteString(n.Icon + " ")
	}
	b.WriteString("<b>" + esc(n.Title) + "</b>")
	for _, t := range n.Tags {
		b.WriteString(" · " + esc(t))
	}
	if len(n.Meta) > 0 {
		b.WriteString("\n")
		for _, s := range n.Meta {
			if s.Code {
				b.WriteString("<code>" + esc(s.Text) + "</code>")
			} else {
				b.WriteString(esc(s.Text))
			}
		}
	}
	if n.Headline != "" {
		b.WriteString("\n\n<b>" + esc(n.Headline) + "</b>")
	}
	if n.Body != "" {
		b.WriteString("\n\n" + esc(n.Body))
	}
	for i, f := range n.Fields {
		if i == 0 && n.Headline == "" && n.Body == "" {
			b.WriteString("\n")
		}
		b.WriteString("\n" + f[0] + "：" + esc(f[1]))
	}
	if n.Footnote != "" {
		b.WriteString("\n<i>" + esc(n.Footnote) + "</i>")
	}
	if n.Code != "" {
		b.WriteString("\n\n验证码 <code>" + esc(n.Code) + "</code>")
	}
	return b.String()
}

// ---- Markdown (飞书, 钉钉, 企业微信) ----

// BotKeyword ends every group-bot message, so it can be the bot's custom
// keyword. Bots set up before the product was renamed have oldBotKeyword.
const (
	BotKeyword    = "号码托管"
	oldBotKeyword = "号小助"
)

// mdSafe keeps message text from being read as markup by swapping the
// characters these dialects use for full-width look-alikes.
var mdSafe = strings.NewReplacer(
	"*", "＊", "`", "ˋ", "_", "＿", "[", "［", "]", "］",
	"<", "＜", ">", "＞", "#", "＃", "~", "～", "|", "｜",
)

// markdown renders a note body for the markdown dialects; newline is the
// line break the dialect needs, and code formats a span set apart.
func (n Note) markdown(newline string, code func(string) string) string {
	var lines []string
	if len(n.Meta) > 0 {
		var b strings.Builder
		for _, s := range n.Meta {
			if s.Code {
				b.WriteString(code(mdSafe.Replace(s.Text)))
			} else {
				b.WriteString(mdSafe.Replace(s.Text))
			}
		}
		lines = append(lines, b.String())
	}
	if n.Headline != "" {
		lines = append(lines, "", "**"+mdSafe.Replace(n.Headline)+"**")
	}
	if n.Body != "" {
		lines = append(lines, "")
		for _, l := range strings.Split(n.Body, "\n") {
			lines = append(lines, mdSafe.Replace(l))
		}
	}
	if len(n.Fields) > 0 {
		lines = append(lines, "")
		for _, f := range n.Fields {
			lines = append(lines, f[0]+"："+mdSafe.Replace(f[1]))
		}
	}
	if n.Footnote != "" {
		lines = append(lines, mdSafe.Replace(n.Footnote))
	}
	if n.Code != "" {
		lines = append(lines, "", "验证码 "+code(n.Code))
	}
	// Bots set up with a custom keyword only take messages that contain it;
	// the setup guide suggests this one.
	lines = append(lines, "", "— "+cmp.Or(n.botKeyword, BotKeyword))
	return strings.Join(lines, newline)
}
