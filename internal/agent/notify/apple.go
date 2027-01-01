package notify

import (
	"bytes"
	"cmp"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"log/slog"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/f0rmatting/haobot/internal/agent/apns"
	"github.com/f0rmatting/haobot/internal/agent/classify"
	"github.com/f0rmatting/haobot/internal/agent/service"
)

// KindApple sends to the 号码托管 app on each paired phone, through Apple's
// push service. Apple sees only fixed text; what a note says is sealed with
// the phone's own key (apns.Seal) and opened on the phone.
const KindApple Kind = "apple"

// AppleConfig says whether an Apple push key has been uploaded. The key and
// the phones are read when sending.
type AppleConfig struct {
	Configured bool `json:"configured"`
}

// Ready reports whether Apple pushes can go out.
func (c AppleConfig) Ready() bool { return c.Configured }

const (
	// ringLimit is how long an unanswered call rings before the network
	// gives up on it.
	ringLimit = 90 * time.Second
	// ringMargin: a call the assistant picks up sooner than this is not
	// worth waking the phone for.
	ringMargin = 3 * time.Second
	// ringTries bounds the attempts at one incoming-call push.
	ringTries = 4
	alertLife = 24 * time.Hour
	// ringTextLen is how many characters of SMS a ringing call carries.
	ringTextLen = 200
	// maxAlertPayload is Apple's limit for a notification.
	maxAlertPayload = 4096
	// What Apple and the lock screen show when the phone cannot open a note.
	appleTitle = "号码托管"
	appleBody  = "有一条新通知"
)

// ErrAppleNotSet means no Apple push key has been uploaded.
var ErrAppleNotSet = errors.New("还没设置苹果推送密钥")

type apnsSender interface {
	Send(ctx context.Context, cred apns.Credentials, p apns.Push) error
}

// Apple sends notes and ringing calls to the registered phones.
type Apple struct {
	Client      apnsSender
	Credentials func(context.Context) (apns.Credentials, bool, error)
	Phones      func(context.Context) ([]ApplePhone, error)
	// Forget drops a token Apple no longer accepts.
	Forget func(ctx context.Context, phoneID int64, voip bool, token string)
	// Failed records how the last push to a phone went; nil means it worked.
	Failed func(ctx context.Context, phoneID int64, err error)
	// Cards counts the SIM cards; with one, notes leave out its name.
	Cards func() int
	// Sounds gives the owner's ringtone and message sound.
	Sounds func(context.Context) (call, sms string)
	Now    func() time.Time
	// Log gets one debug line per push, without the contents.
	Log *slog.Logger
}

// Ring is an incoming call, as the phone's call screen shows it.
type Ring struct {
	CardID, CardName string
	RecordID         int64
	Number, Name     string
	StartedAt, Until time.Time
	Text             string // class 0 SMS that came just before the call, or ""
}

// AppleResult is what became of a push to one phone.
type AppleResult struct {
	Phone ApplePhone
	Err   error
}

// appleError is a note no phone received; retry says whether trying again
// may help.
type appleError struct {
	text  string
	retry bool
	wait  time.Duration
	cause error
}

func (e *appleError) Error() string { return e.text }
func (e *appleError) Unwrap() error { return e.cause }

// ringFor describes a ringing event. The phone rings until the assistant
// picks up, or for as long as the network lets a call ring.
func ringFor(e service.CallEvent, name string) Ring {
	r := e.Record
	until := e.AnswerAt
	if until.IsZero() {
		until = r.StartedAt.Add(ringLimit)
	}
	return Ring{CardID: r.DeviceID, CardName: e.DeviceName, RecordID: r.ID, Number: r.Number, Name: name,
		StartedAt: r.StartedAt, Until: until, Text: ringText(e.Flash)}
}

// ringText is what the call screen says of the class 0 SMS that came with a
// call. It shows on a locked phone, so never with a code in it. It is kept
// short: the push may hold 5 KB, and a call must not fail to ring over its text.
func ringText(flash []service.FlashText) string {
	var texts []string
	for _, f := range flash {
		text := f.Text
		if code := classify.MessageCode(text, ""); code != "" {
			text = strings.ReplaceAll(text, code, strings.Repeat("•", len([]rune(code))))
		}
		texts = append(texts, text)
	}
	text := []rune(strings.Join(texts, "\n"))
	if len(text) > ringTextLen {
		return string(text[:ringTextLen]) + "…"
	}
	return string(text)
}

// ring sends a ringing call to the phones' call screen at once, outside the
// queues: their retries wait minutes, and the call is over by then.
func (n *Notifier) ring(cfg Config, e service.CallEvent) {
	if n.Apple == nil || !cfg.Apple.Ready() {
		return
	}
	r := ringFor(e, n.name(e.Record.Peer))
	if r.Until.Sub(n.Apple.now()) <= ringMargin {
		return
	}
	go func() {
		ctx, cancel := context.WithDeadline(context.Background(), r.Until)
		defer cancel()
		if err := n.Apple.Ring(ctx, r); err != nil {
			n.note(context.Background(), "warn", "锁屏来电没有推送到手机："+err.Error())
		}
	}()
}

// Ring wakes every phone registered for incoming calls. It retries until
// ctx's deadline, which should be r.Until, and returns nil when one phone
// got the call.
func (a *Apple) Ring(ctx context.Context, r Ring) error {
	cred, phones, err := a.setup(ctx)
	if err != nil {
		return err
	}
	call, _ := a.sounds(ctx)
	fields := map[string]any{
		"v": 1, "t": "ring", "card": r.CardID, "cardName": r.CardName, "record": r.RecordID,
		"number": r.Number, "name": r.Name, "sound": cmp.Or(call, DefaultBarkCallSound),
		"startedAt": r.StartedAt.Format(time.RFC3339), "until": r.Until.Format(time.RFC3339),
	}
	if r.Text != "" {
		fields["text"] = r.Text
	}
	plain, err := marshal(fields)
	if err != nil {
		return err
	}
	phones = slices.DeleteFunc(phones, func(p ApplePhone) bool { return p.VoIPToken == "" })
	return outcome(a.each(ctx, cred, phones, true, func(p ApplePhone) (apns.Push, error) {
		h, err := apns.Seal(p.Key, plain)
		if err != nil {
			return apns.Push{}, err
		}
		payload, err := json.Marshal(map[string]string{"h": h})
		return apns.Push{Token: p.VoIPToken, Env: p.Env, Topic: p.Topic + ".voip", VoIP: true, Priority: 10,
			Expiration: r.Until, Payload: payload}, err
	}))
}

// Send delivers a note to every phone registered for notifications. It
// returns nil when one phone got it.
func (a *Apple) Send(ctx context.Context, n Note) error {
	results, err := a.Deliver(ctx, n)
	if err != nil {
		return err
	}
	return outcome(results)
}

// Deliver sends a note to every phone registered for notifications and
// reports how each went.
func (a *Apple) Deliver(ctx context.Context, n Note) ([]AppleResult, error) {
	cred, phones, err := a.setup(ctx)
	if err != nil {
		return nil, err
	}
	plain, level, ok := a.alert(ctx, n)
	if !ok {
		return nil, nil
	}
	sound := ""
	if level != "passive" {
		sound = "default"
		if _, sms := a.sounds(ctx); n.Event == EventSMS && sms != "" {
			sound = sms + ".caf"
		}
	}
	body, err := fitAlert(plain, level, sound)
	if err != nil {
		return nil, err
	}
	priority := 10
	if level == "passive" {
		priority = 5
	}
	expires := a.now().Add(alertLife)
	phones = slices.DeleteFunc(phones, func(p ApplePhone) bool { return p.AlertToken == "" })
	return a.each(ctx, cred, phones, false, func(p ApplePhone) (apns.Push, error) {
		h, err := apns.Seal(p.Key, body)
		if err != nil {
			return apns.Push{}, err
		}
		payload, err := alertPayload(level, sound, h)
		return apns.Push{Token: p.AlertToken, Env: p.Env, Topic: p.Topic, Priority: priority,
			Expiration: expires, CollapseID: n.Ref, Payload: payload}, err
	}), nil
}

// setup reads the key and the phones. A missing or unreadable key is not
// worth retrying.
func (a *Apple) setup(ctx context.Context) (apns.Credentials, []ApplePhone, error) {
	cred, ok, err := a.Credentials(ctx)
	switch {
	case err != nil:
		return cred, nil, &appleError{text: err.Error(), cause: err}
	case !ok:
		return cred, nil, &appleError{text: ErrAppleNotSet.Error(), cause: ErrAppleNotSet}
	}
	phones, err := a.Phones(ctx)
	return cred, phones, err
}

// each pushes to every phone at once; build makes each phone's push.
func (a *Apple) each(ctx context.Context, cred apns.Credentials, phones []ApplePhone, again bool, build func(ApplePhone) (apns.Push, error)) []AppleResult {
	results := make([]AppleResult, len(phones))
	var wg sync.WaitGroup
	for i, phone := range phones {
		wg.Go(func() {
			push, err := build(phone)
			if err == nil {
				err = a.send(ctx, cred, push, again)
			}
			results[i] = AppleResult{Phone: phone, Err: err}
			a.settle(context.WithoutCancel(ctx), phone, push, err)
		})
	}
	wg.Wait()
	return results
}

// send pushes once or, when again is set and ctx has a deadline, retries
// what may succeed later.
func (a *Apple) send(ctx context.Context, cred apns.Credentials, p apns.Push, again bool) error {
	a.debug(p)
	_, deadline := ctx.Deadline()
	wait := time.Second
	for try := 1; ; try++ {
		err := a.Client.Send(ctx, cred, p)
		if err == nil || !again || !deadline || try == ringTries || !temporary(err) {
			return err
		}
		select {
		case <-ctx.Done():
			return err
		case <-time.After(wait):
		}
		wait *= 2
	}
}

func (a *Apple) settle(ctx context.Context, phone ApplePhone, p apns.Push, err error) {
	if errors.Is(err, apns.ErrTokenGone) && a.Forget != nil {
		a.Forget(ctx, phone.ID, p.VoIP, p.Token)
	}
	if a.Failed != nil {
		a.Failed(ctx, phone.ID, err)
	}
	if err != nil && a.Log != nil {
		a.Log.Warn("apple push failed", "phone", phone.ID, "token", tail(p.Token), "voip", p.VoIP, "error", err)
	}
}

// outcome is nil when a phone got the push. Otherwise it names each phone's
// failure, and may be retried when one of them may succeed later.
func outcome(results []AppleResult) error {
	if len(results) == 0 {
		return nil
	}
	e := &appleError{}
	var failed []string
	for _, r := range results {
		if r.Err == nil {
			return nil
		}
		failed = append(failed, cmp.Or(r.Phone.Name, "手机")+"："+r.Err.Error())
		if temporary(r.Err) {
			e.retry = true
		}
		var refused *apns.Error
		if errors.As(r.Err, &refused) {
			e.wait = max(e.wait, refused.RetryAfter)
		}
	}
	e.text = strings.Join(failed, "；")
	return e
}

// temporary reports whether the same push may go through later. Network
// failures may; a push Apple refused for good, or ran out of time, will not.
func temporary(err error) bool {
	var refused *apns.Error
	if errors.As(err, &refused) {
		return refused.Retryable()
	}
	var final *appleError
	if errors.As(err, &final) {
		return final.retry
	}
	return !errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded)
}

// alertContents is what the phone shows, sealed (see the plan's push
// format). Empty fields are left out.
type alertContents struct {
	V        int    `json:"v"`
	T        string `json:"t"`
	Title    string `json:"title"`
	Subtitle string `json:"subtitle,omitempty"`
	Body     string `json:"body,omitempty"`
	Code     string `json:"code,omitempty"`
	Card     string `json:"card,omitempty"`
	Peer     string `json:"peer,omitempty"`
	Open     string `json:"open,omitempty"`
	Thread   string `json:"thread,omitempty"`
}

// alert turns a note into the phone's notification and its interruption
// level. A ringing call goes out by Ring instead, unless it is quiet.
func (a *Apple) alert(ctx context.Context, n Note) (alertContents, string, bool) {
	c := alertContents{V: 1, Title: n.Who, Thread: "calls", Open: "phonehandoff://calls"}
	if n.CallID != 0 {
		c.Open += "?record=" + strconv.FormatInt(n.CallID, 10)
	}
	if a.cards() > 1 {
		c.Subtitle = n.CardName
	}
	level := "active"
	switch {
	case n.Event == EventSMS:
		c.T, c.Body, c.Code, c.Card, c.Peer = "sms", n.Body, n.Code, n.CardID, n.Peer
		if n.Code != "" {
			c.Title += " 验证码 " + n.Code
		}
		if n.Footnote != "" {
			c.Body = strings.TrimSpace(c.Body + "\n" + n.Footnote)
		}
		q := url.Values{}
		if n.CardID != "" {
			q.Set("card", n.CardID)
		}
		if n.Peer != "" {
			q.Set("peer", n.Peer)
		}
		c.Open = "phonehandoff://messages"
		if len(q) > 0 {
			c.Open += "?" + q.Encode()
		}
		c.Thread = "sms:" + n.CardID + ":" + n.Peer
	case n.Event == EventMissed:
		c.T, c.Body = "missed", "未接来电"
		if n.Quiet {
			level = "passive"
		}
	case n.Event == EventSummary:
		c.T, c.Body = "summary", "AI 接完了，没有小结"
		if n.Headline != "" {
			c.Body = "AI 接完了：" + n.Headline
		}
		if n.Urgent {
			c.Title, level = n.Who+" · 待回电", "time-sensitive"
		} else if n.Quiet {
			level = "passive"
		}
	case n.Event == EventAssistant:
		c.T, c.Body, c.Open, level = "assistant", "AI 正在替你接。点开可以旁听，或者接过来", "phonehandoff://assistant", "time-sensitive"
	case n.Event == EventRinging && n.Quiet:
		c.T, c.Body, level = "quiet", "来电，免打扰中没有响铃", "passive"
	case n.Event == EventOutage: // handoff: see outage_note.go
		c = alertContents{V: 1, T: "outage", Title: n.CardName + " " + n.Title, Body: n.Body, Card: n.CardID,
			Open: "phonehandoff://cards?" + url.Values{"card": {n.CardID}}.Encode(), Thread: "outage"}
		if n.Quiet {
			level = "passive"
		}
	case n.Event == EventTest:
		c = alertContents{V: 1, T: "test", Title: appleTitle, Body: "推送正常", Open: "phonehandoff://home"}
	default:
		return c, "", false
	}
	return c, level, true
}

// fitAlert shortens the body until the sealed note fits Apple's limit.
func fitAlert(c alertContents, level, sound string) ([]byte, error) {
	empty, err := alertPayload(level, sound, "")
	if err != nil {
		return nil, err
	}
	for body := []rune(c.Body); ; {
		plain, err := marshal(c)
		if err != nil {
			return nil, err
		}
		const sealing = 12 + 16 // nonce and tag
		if len(empty)+base64.StdEncoding.EncodedLen(len(plain)+sealing) <= maxAlertPayload || len(body) == 0 {
			return plain, nil
		}
		body = body[:len(body)*3/4]
		c.Body = string(body) + "…"
	}
}

// alertPayload is what Apple sees of a notification: fixed text, the
// interruption level, the sound and the sealed note. Never a badge.
func alertPayload(level, sound, h string) ([]byte, error) {
	type alert struct {
		Title string `json:"title"`
		Body  string `json:"body"`
	}
	type aps struct {
		Alert   alert  `json:"alert"`
		Mutable int    `json:"mutable-content"`
		Level   string `json:"interruption-level"`
		Sound   string `json:"sound,omitempty"`
	}
	return json.Marshal(struct {
		APS aps    `json:"aps"`
		H   string `json:"h"`
	}{aps{alert{appleTitle, appleBody}, 1, level, sound}, h})
}

func marshal(v any) ([]byte, error) {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(b.Bytes(), []byte{'\n'}), nil
}

// debug logs what Apple sees of a push, with the sealed part cut short, and
// the end of the token.
func (a *Apple) debug(p apns.Push) {
	if a.Log == nil || !a.Log.Enabled(context.Background(), slog.LevelDebug) {
		return
	}
	var outer map[string]any
	if json.Unmarshal(p.Payload, &outer) == nil {
		if h, ok := outer["h"].(string); ok && len(h) > 16 {
			outer["h"] = h[:16] + "…"
		}
	}
	shown, _ := json.Marshal(outer)
	a.Log.Debug("apple push", "token", tail(p.Token), "voip", p.VoIP, "priority", p.Priority, "payload", string(shown))
}

func tail(token string) string {
	if len(token) <= 6 {
		return token
	}
	return "…" + token[len(token)-6:]
}

func (a *Apple) now() time.Time {
	if a.Now != nil {
		return a.Now()
	}
	return time.Now()
}

func (a *Apple) cards() int {
	if a.Cards == nil {
		return 1
	}
	return a.Cards()
}

func (a *Apple) sounds(ctx context.Context) (call, sms string) {
	if a.Sounds == nil {
		return "", ""
	}
	return a.Sounds(ctx)
}
