package assistant

import (
	"context"
	"errors"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/f0rmatting/haobot/internal/agent/service"
)

const queueFinalEvent = "conversation.item.input_audio_transcription.completed"

func TestQueueHandoffDecisions(t *testing.T) {
	for _, tc := range []struct {
		words     string
		want      string
		confident bool
	}{
		{"我们将按照来电顺序接听您的电话，请耐心等待。", "waiting", false},
		{"您的来电将按照接入顺序接听，请不要挂机。", "waiting", false},
		{"您前面还有三位正在排队，预计等待时间两分钟，如需继续等待请按1。", "press1", false},
		{"所有座席均忙，请不要挂机，如需继续等待请按1。", "press1", false},
		{"如需继续等候请按下数字1，否则系统将在十秒后自动挂断。", "press1", false},
		{"继续等待，请按 1？", "attention", false},
		{"“继续等待，请按1。”", "attention", false},
		{"如需继续等待请按1，按1视为同意开通付费服务。", "attention", false},
		{"您好，当前所有坐席均忙，请稍后再拨。", "attention", false},
		{"喂，您好，请稍等一下，我帮您查询。", "human", false},
		{"喂，您好，您刚才排队等了多久啊？", "human", false},
		{"感谢您的等待，我姓陈，您说。", "human", true},
		{"Hello, my name is Anna. How may I help you?", "human", true},
		{"您好，这里是人工客服，我是工号三五七，请问有什么可以帮您？", "human", true},
		{"您好，这里是智能客服，请问需要什么帮助？", "human", false},
		{"您好，我是客服，请问您的身份证号码？", "attention", false},
		{"您好，我是客服，请问您要继续排队吗？", "human", false},
	} {
		var got []service.QueueEvent
		run := queueTurns{ctx: t.Context(), emit: func(e service.QueueEvent) { got = append(got, e) }}
		start := time.Now()
		run.event(serverEvent{Type: queueFinalEvent, ItemID: "item", Transcript: tc.words}, start)
		if !run.done {
			run.tick(start.Add(queueTail))
		}
		if len(got) != 1 || got[0].Kind+got[0].Key != tc.want || got[0].Confident != tc.confident {
			t.Errorf("input %q got %+v want %s confident=%v", tc.words, got, tc.want, tc.confident)
		}
	}
}

func TestQueueJoinedAndProtectiveTurns(t *testing.T) {
	for _, tc := range []struct {
		parts []string
		want  string
	}{
		{[]string{"如需继续等待。", "请按一。"}, "press1"},
		{[]string{"如果您希望继续等待，", "请按数字键二。"}, "press2"},
		{[]string{"如需继续等候请按", "井号键。"}, "press#"},
		{[]string{"To stay in the queue,", "press one."}, "press1"},
		{[]string{"To keep your place in the queue,", "press one."}, "waiting attention"},
		{[]string{"To continue holding,", "stay on the line. Press 0"}, "attention"},
		{[]string{"如需继续等待，", "继续等待，请按0，"}, "attention"}, // 转人工
		{[]string{"Please press two", "to continue waiting"}, "press2"},
		{[]string{"如果您不想继续等待，", "请按1。"}, "waiting attention"},
		{[]string{"如果您要取消，", "请按1继续等待。"}, "attention"},
		{[]string{"如需继续等待，", "请按1。", "按1视为同意开通付费服务。"}, "attention"},
		{[]string{"继续等待请按1。", "如需留言请按2。"}, "attention"},
		{[]string{"继续等待请按1。", "如需取消请按2。"}, "attention"},
		{[]string{"继续等待请按1。", "按1视为同意授权。"}, "attention"},
		{[]string{"继续等待请按1。", "否则系统将在十秒后自动挂断。"}, "press1"},
		{[]string{"请按1继续等待。", "否则系统将在十秒后自动挂断。"}, "press1"},
		{[]string{"继续等待请按1。", "请不要挂机，谢谢。"}, "press1"},
		{[]string{"请按1，继续等待，", "请不要挂机。"}, "attention"},
		{[]string{"继续等待请按1。", "您好，让您久等了。"}, "human"},
		{[]string{"继续等待请按1。", "重复一遍，按1。"}, "press1"},
		{[]string{"继续等待请按1。", "重复一遍，按2。"}, "attention"},
		{[]string{"继续等待请按1。", "我再重复一次。", "按一。"}, "press1"},
		{[]string{"请按1。", "继续等待请按2。"}, "attention"},
		{[]string{"如需继续等待，", "“请按1”"}, "attention"},
		{[]string{"您好。", "当前所有坐席均忙，请您耐心等待。"}, "waiting"},
		{[]string{"您好。", "我是人工客服，请问要查询什么？"}, "human"},
		{[]string{"让您久等了，", "请您稍候。"}, "human"},
		{[]string{"让您久等了，", "目前坐席全忙，请您稍候。"}, "waiting"},
		{[]string{"喂。"}, "human"},
		{[]string{"请按1。"}, "attention"},
	} {
		var decisions []string
		run := queueTurns{ctx: t.Context(), emit: func(e service.QueueEvent) {
			if e.Kind != "speech" {
				decisions = append(decisions, e.Kind+e.Key)
			}
		}}
		now := time.Now()
		for i, word := range tc.parts {
			if run.done {
				break
			}
			if err := run.event(serverEvent{Type: queueFinalEvent, ItemID: strconv.Itoa(i), Transcript: word}, now); err != nil {
				t.Fatal(err)
			}
			now = now.Add(100 * time.Millisecond)
		}
		if !run.done {
			run.tick(now.Add(queueTail))
		}
		if !run.done {
			run.tick(now.Add(queueFragment))
		}
		if strings.Join(decisions, " ") != tc.want {
			t.Errorf("%q: got %v, want %s", tc.parts, decisions, tc.want)
		}
	}
}

func TestQueueStaleAndIndependentDeadlines(t *testing.T) {
	start := time.Now()
	var events []service.QueueEvent
	run := queueTurns{ctx: t.Context(), emit: func(e service.QueueEvent) { events = append(events, e) }}
	run.event(serverEvent{Type: "input_audio_buffer.committed", ItemID: "A"}, start)
	run.event(serverEvent{Type: "input_audio_buffer.committed", ItemID: "B"}, start.Add(6*time.Second))
	run.event(serverEvent{Type: queueFinalEvent, ItemID: "A", Transcript: "请稍候"}, start.Add(7*time.Second))
	if err := run.tick(start.Add(9 * time.Second)); err != nil || run.done {
		t.Fatal("second result inherited first deadline")
	}
	if err := run.tick(start.Add(14 * time.Second)); !errors.Is(err, errQueueStream) {
		t.Fatal("expired result accepted", err)
	}
	for i := range 3 {
		events = nil
		run = queueTurns{ctx: t.Context(), emit: func(e service.QueueEvent) { events = append(events, e) }}
		now := start
		switch i {
		case 0:
			run.event(serverEvent{Type: "input_audio_buffer.committed", ItemID: "P"}, start)
			now = now.Add(4 * time.Second)
		case 1:
			run.event(serverEvent{Type: "input_audio_buffer.speech_stopped", ItemID: "P", AudioEndMS: 200}, start)
			run.sentMS = 4000
		}
		run.event(serverEvent{Type: queueFinalEvent, ItemID: "P", Transcript: "继续等待请按1"}, now)
		if i == 2 {
			run.event(serverEvent{Type: "input_audio_buffer.speech_started", ItemID: "another"}, now)
			run.tick(now.Add(time.Second))
			if len(events) != 0 {
				t.Error("pressed over a follow-up")
			}
			run.tick(now.Add(4 * time.Second))
		}
		if len(events) != 1 || events[0].Kind != "attention" {
			t.Errorf("stale case %d: %+v", i, events)
		}
	}
}

func TestQueueNoFinalOrIncompleteSpeech(t *testing.T) {
	start := time.Now()
	var events []service.QueueEvent
	run := queueTurns{ctx: t.Context(), emit: func(e service.QueueEvent) { events = append(events, e) }}
	run.event(serverEvent{Type: "input_audio_buffer.speech_started", ItemID: "P"}, start)
	run.event(serverEvent{Type: "conversation.item.input_audio_transcription.text", ItemID: "P", Text: "如需继续等待", Stash: "请按1"}, start)
	if len(events) != 0 {
		t.Fatal("acted on partial text")
	}
	run.tick(start.Add(7 * time.Second))
	if len(events) != 1 || events[0].Kind != "speech" || !events[0].Early {
		t.Fatalf("no early downlink: %+v", events)
	}
	run.tick(start.Add(12 * time.Second))
	if len(events) != 2 || events[1].Kind != "attention" {
		t.Fatal("left silent on uncommitted speech")
	}
	for _, s := range []string{"请说出您的验证码六二八五二一", "卡号 123456789", "请输入您的密码", "Your phone number is 1234567", "你好，邮箱 x@example.com"} {
		if queueExcerpt(s) != "" || reviewLine(s) != "" {
			t.Errorf("leaked sensitive text %q", s)
		}
	}
}

func TestQueueReviewerFallbackAndCache(t *testing.T) {
	for _, bad := range []string{"ws://dashscope.aliyuncs.com/api-ws/v1/realtime", "wss://other.example/api-ws/v1/realtime", "wss://dashscope.aliyuncs.com.example.com/api-ws/v1/realtime", "wss://dashscope.aliyuncs.com:444/api-ws/v1/realtime", "wss://dashscope.aliyuncs.com/custom"} {
		if queueReviewer(bad, "test") != nil {
			t.Fatal("text service enabled for unrelated provider")
		}
	}
	if queueReviewer("wss://ws-abc.cn-beijing.maas.aliyuncs.com/api-ws/v1/realtime?model=asr", "test") == nil {
		t.Fatal("workspace unavailable")
	}
	const unknown = "您的来电正在妥善处理中。"
	for _, reply := range []string{"waiting", "human", "press", ""} {
		var events []service.QueueEvent
		run := queueTurns{ctx: t.Context(), emit: func(e service.QueueEvent) { events = append(events, e) }}
		run.reviewer = func(ctx context.Context, lines []string) string {
			if len(lines) != 2 || !strings.Contains(lines[0], "接听") || lines[1] != unknown {
				t.Error("missing audio context", lines)
			}
			return reply
		}
		now := time.Now()
		run.final("1", "我们将按照来电顺序接听。", now, queueFresh)
		run.final("2", unknown, now, queueFresh)
		if run.review == nil {
			t.Fatalf("no review for %q %+v", unknown, events)
		}
		run.reviewed(<-run.review)
		want := reply
		if want != "waiting" && want != "human" {
			want = "attention"
		}
		if events[len(events)-1].Kind != want || events[len(events)-1].Confident {
			t.Errorf("review granted an action: %+v", events)
		}
		if reply == "waiting" {
			run.final("3", unknown, now, queueFresh)
			if run.review != nil || run.done {
				t.Fatal("repeated IVR billed again")
			}
		}
	}
}

// Recordings come round again, with the greeting or without it.
func TestQueueReviewIsRememberedWithoutTheGreeting(t *testing.T) {
	const unknown = "您的来电正在妥善处理中。"
	var last service.QueueEvent
	asked := 0
	run := queueTurns{ctx: t.Context(), emit: func(e service.QueueEvent) { last = e }}
	run.reviewer = func(context.Context, []string) string { asked++; return "waiting" }
	now := time.Now()
	for _, text := range []string{"您好，", unknown, unknown, "您好，", unknown, unknown} {
		run.final(text+string(rune('a'+asked))+last.Kind, text, now, queueFresh)
		if run.review != nil {
			run.reviewed(<-run.review)
		}
	}
	if asked != 1 || run.done || last.Kind != "waiting" {
		t.Errorf("asked %d times, %+v", asked, last)
	}
}

// The greeting may be the only sign of a person.
func TestQueueReviewerReadsTheGreeting(t *testing.T) {
	const whole = "您好， 您的来电正在妥善处理中。"
	for _, reviewed := range []bool{true, false} {
		var last service.QueueEvent
		var asked []string
		run := queueTurns{ctx: t.Context(), emit: func(e service.QueueEvent) { last = e }}
		if reviewed {
			run.reviewer = func(_ context.Context, lines []string) string { asked = lines; return "attention" }
		}
		now := time.Now()
		run.final("1", "您好，", now, queueFresh)
		run.final("2", "您的来电正在妥善处理中。", now, queueFresh)
		if reviewed {
			if run.review == nil {
				t.Fatal("the model was not asked")
			}
			run.reviewed(<-run.review)
			if !slices.Equal(asked, []string{whole}) {
				t.Errorf("the model read %q", asked)
			}
		}
		if last.Kind != "attention" || last.Text != whole {
			t.Errorf("reviewed %v: %+v", reviewed, last)
		}
	}
}

type queueTransport func(*http.Request) (*http.Response, error)

func (f queueTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestQueueReviewSameWorkspaceAndStrictOutput(t *testing.T) {
	for _, tc := range []struct {
		status        int
		content, want string
	}{
		{200, "WAIT", "waiting"}, {200, "HUMAN", "human"}, {200, "UNSURE", "attention"},
		{200, "press 1", "attention"}, {200, "WAIT and press any key", "attention"},
		{500, "WAIT", "attention"}, {302, "WAIT", "attention"},
	} {
		count := 0
		review := queueReviewerWithTransport("wss://ws-unit.cn-beijing.maas.aliyuncs.com/api-ws/v1/realtime?model=asr", "fixture", queueTransport(func(req *http.Request) (*http.Response, error) {
			count++
			if count != 1 || req.URL.String() != "https://ws-unit.cn-beijing.maas.aliyuncs.com/compatible-mode/v1/chat/completions" ||
				req.Header.Get("Authorization") != "Bearer fixture" {
				t.Error("request escaped workspace")
			}
			data, _ := io.ReadAll(req.Body)
			if !strings.Contains(string(data), "qwen-flash") || !strings.Contains(string(data), "您的来电正在妥善处理中") {
				t.Fatal("incorrect review payload")
			}
			body := "{\"choices\":[{\"message\":{\"content\":\"" + tc.content + "\"}}]}"
			h := http.Header{}
			if tc.status == 302 {
				h.Set("Location", "https://elsewhere.invalid")
			}
			return &http.Response{StatusCode: tc.status, Header: h, Body: io.NopCloser(strings.NewReader(body)), Request: req}, nil
		}))
		if got := review(t.Context(), []string{"您的来电正在妥善处理中。"}); got != tc.want || count != 1 {
			t.Errorf("review %+v got %q attempts=%d", tc, got, count)
		}
	}
}

func TestQueueFirstHalfExpiryAndDeliveryDeadline(t *testing.T) {
	start := time.Now()
	for _, tc := range []struct {
		delay         time.Duration
		first, second time.Duration
		want          string
		expires       time.Duration
	}{
		{2600 * time.Millisecond, queueFresh, queueFresh, "attention", 0}, // not enough time left for the safety tail
		{time.Second, 2 * time.Second, queueFresh, "press", 2 * time.Second},
		{time.Second, queueFresh, 900 * time.Millisecond, "press", 1900 * time.Millisecond},
	} {
		var events []service.QueueEvent
		run := queueTurns{ctx: t.Context(), emit: func(e service.QueueEvent) { events = append(events, e) }}
		run.final("one", "继续等待", start, tc.first)
		run.final("two", "请按 1", start.Add(tc.delay), tc.second)
		if !run.done {
			run.tick(start.Add(tc.delay + queueTail))
		}
		if len(events) != 1 || events[0].Kind != tc.want {
			t.Errorf("expiry %+v: %+v", tc, events)
			continue
		}
		if tc.want == "press" && !events[0].Expires.Equal(start.Add(tc.expires)) {
			t.Errorf("extended the key deadline: %+v", events)
		}
	}
}

func TestQueueEarlySpeechRetracted(t *testing.T) {
	for _, second := range []bool{false, true} {
		var events []service.QueueEvent
		run := queueTurns{ctx: t.Context(), emit: func(e service.QueueEvent) { events = append(events, e) }}
		start := time.Now()
		run.event(serverEvent{Type: "conversation.item.input_audio_transcription.text", ItemID: "a", Text: "喂"}, start)
		if second {
			run.event(serverEvent{Type: "input_audio_buffer.speech_started", ItemID: "b"}, start)
		}
		run.event(serverEvent{Type: queueFinalEvent, ItemID: "a"}, start.Add(time.Second))
		if second {
			if len(events) != 1 || !events[0].Early {
				t.Fatal("muted a second live utterance")
			}
			run.event(serverEvent{Type: queueFinalEvent, ItemID: "b"}, start.Add(2*time.Second))
		}
		if len(events) != 2 || events[0].Kind != "speech" || !events[0].Early || events[1].Kind != "speech" || events[1].Early || run.audible || run.done {
			t.Errorf("empty final did not restore hold mute: %+v", events)
		}
	}
}

func TestQueueSpokenGreetingExpiryAndSyntheticIntroductions(t *testing.T) {
	for _, tc := range []struct {
		phrase string
		speak  bool
	}{
		{"这里是语音客服，请问有什么可以帮您？", false},
		{"我是虚拟客服，请问有什么可以帮您？", false},
		{"我是AI客服，请问有什么可以帮您？", false},
		{"这里是人工客服，我是工号三五七，请问有什么可以帮您？", true},
	} {
		start := time.Now()
		var alert service.QueueEvent
		run := queueTurns{ctx: t.Context(), emit: func(e service.QueueEvent) { alert = e }}
		run.final("a", "您好", start, 2*time.Second)
		run.final("b", tc.phrase, start.Add(time.Second), queueFresh)
		if alert.Kind != "human" || alert.Confident != tc.speak || !alert.Expires.Equal(start.Add(2*time.Second)) {
			t.Errorf("greeting %q: %+v", tc.phrase, alert)
		}
	}
}

// spoken is a statement as the recognizer reports it, times in ms.
type spoken struct {
	start, stop, final int
	text               string
}

func hearQueue(t *testing.T, statements []spoken) []service.QueueEvent {
	t.Helper()
	return hearQueueAfter(t, 10_000, statements)
}

// hearQueueAfter starts the audio so many ms before the first statement.
func hearQueueAfter(t *testing.T, lead int, statements []spoken) []service.QueueEvent {
	t.Helper()
	var got []service.QueueEvent
	run := queueTurns{ctx: t.Context(), emit: func(e service.QueueEvent) { got = append(got, e) }}
	base := time.Now()
	for ms := 0; ms <= statements[len(statements)-1].final+4500 && !run.done; ms += 10 {
		now := base.Add(time.Duration(ms) * time.Millisecond)
		run.sentMS = lead + ms
		for i, s := range statements {
			e := serverEvent{ItemID: strconv.Itoa(i), AudioStartMS: lead + s.start, AudioEndMS: lead + s.stop}
			if heard := ms - s.start; heard > 0 && ms < s.stop && heard%500 == 0 && !run.done {
				words := []rune(s.text)
				run.event(serverEvent{Type: "conversation.item.input_audio_transcription.text", ItemID: e.ItemID,
					Text: string(words[:len(words)*heard/(s.stop-s.start)])}, now)
			}
			for _, step := range []struct {
				at   int
				kind string
			}{{s.start, "input_audio_buffer.speech_started"}, {s.stop, "input_audio_buffer.speech_stopped"},
				{s.stop, "input_audio_buffer.committed"}, {s.final, queueFinalEvent}} {
				if step.at != ms || run.done {
					continue
				}
				if e.Type = step.kind; e.Type == queueFinalEvent {
					e.Transcript = s.text
				}
				if err := run.event(e, now); err != nil {
					t.Fatal(err)
				}
			}
		}
		if !run.done {
			if err := run.tick(now); err != nil {
				t.Fatal(err)
			}
		}
	}
	return got
}

// The recognizer cuts a statement at its pauses. The key after a refusal to
// wait must never be pressed, whatever the other half says.
func TestQueueNeverPressesAfterHalfARefusal(t *testing.T) {
	for name, statements := range map[string][]spoken{
		"three parts":            {{0, 1500, 1600, "如果您不想等候，"}, {1700, 2300, 2400, "请按1，"}, {2500, 3100, 3200, "继续等待，"}, {4100, 5100, 5200, "请不要挂机。"}},
		"cut after the negation": {{0, 2500, 2600, "感谢您的等待，如果您不想"}, {2700, 3900, 4000, "继续等待，请按1"}},
		"english": {{0, 1500, 1600, "If you would rather not stay on hold,"}, {1700, 2300, 2400, "press 1."},
			{2500, 3100, 3200, "To continue holding,"}, {4100, 5100, 5200, "please stay on the line."}},
	} {
		for _, e := range hearQueue(t, statements) {
			if e.Kind == "press" {
				t.Errorf("%s: pressed %s", name, e.Key)
			}
		}
	}

	// Nor may the model's word that the queue goes on make such a half harmless.
	var got []string
	run := queueTurns{ctx: t.Context(), emit: func(e service.QueueEvent) { got = append(got, e.Kind) },
		reviewer: func(context.Context, []string) string { return "waiting" }}
	now := time.Now()
	run.event(serverEvent{Type: queueFinalEvent, ItemID: "a", Transcript: "感谢您的来电，如果您不想"}, now)
	if run.review == nil {
		t.Fatal("the model was not asked")
	}
	run.reviewed(<-run.review)
	run.event(serverEvent{Type: queueFinalEvent, ItemID: "b", Transcript: "继续等待，请按1"}, now.Add(2*time.Second))
	if !slices.Equal(got, []string{"speech", "speech", "waiting", "attention"}) {
		t.Errorf("after half a refusal: %v", got)
	}
}

func TestQueueIgnoresNoise(t *testing.T) {
	for name, statements := range map[string][]spoken{
		"after the command":  {{0, 3000, 3200, "如需继续等待，请按1。"}, {3250, 3600, 3750, ""}},
		"between its halves": {{0, 1500, 1600, "如需继续等待"}, {1650, 1800, 1850, ""}, {2000, 2600, 2700, "请按1"}},
	} {
		if got := hearQueue(t, statements); len(got) == 0 || got[len(got)-1].Kind+got[len(got)-1].Key != "press1" {
			t.Errorf("%s: %+v", name, got)
		}
	}
}

// A blank result decides nothing but still ends its item, in whatever order
// and however often the service reports it.
func TestQueueBlankResultOutOfOrder(t *testing.T) {
	type step struct {
		ms             int
		kind, id, text string
	}
	const started, stopped, committed = "input_audio_buffer.speech_started", "input_audio_buffer.speech_stopped", "input_audio_buffer.committed"
	for name, steps := range map[string][]step{
		"committed last": {{0, started, "a", ""}, {500, queueFinalEvent, "a", ""}, {510, committed, "a", ""}},
		"stopped last":   {{0, started, "a", ""}, {500, queueFinalEvent, "a", ""}, {510, stopped, "a", ""}},
		"twice": {{0, started, "a", ""}, {400, committed, "a", ""}, {500, queueFinalEvent, "a", ""}, {900, started, "b", ""},
			{2000, committed, "b", ""}, {2050, queueFinalEvent, "a", ""}, {2100, queueFinalEvent, "b", "请耐心等待"}},
	} {
		run := queueTurns{ctx: t.Context(), emit: func(e service.QueueEvent) {
			if e.Kind != "waiting" {
				t.Errorf("%s: %+v", name, e)
			}
		}}
		base := time.Now()
		for ms := 0; ms <= 15000; ms += 10 {
			now := base.Add(time.Duration(ms) * time.Millisecond)
			for _, s := range steps {
				if s.ms == ms {
					run.event(serverEvent{Type: s.kind, ItemID: s.id, Transcript: s.text}, now)
				}
			}
			if err := run.tick(now); err != nil {
				t.Fatalf("%s: %v", name, err)
			}
		}
	}
}

// A recording may pause after its apology. The owner hears the line meanwhile.
func TestQueueApologyMayGoOn(t *testing.T) {
	for want, parts := range map[string][]string{
		"speech speech waiting": {"对不起，", "让您久等了，", "目前坐席全忙，请您继续等待。"},
		"speech human":          {"您好，", "让您久等了。"},
	} {
		var got []string
		for _, e := range hearQueue(t, speak(parts, 440)) {
			got = append(got, e.Kind)
		}
		if strings.Join(got, " ") != want {
			t.Errorf("%q: %v, want %s", parts, got, want)
		}
	}
}

// The words of recordings go on for the queue, a person's do not.
func TestQueueWordsAfterARecording(t *testing.T) {
	for _, tc := range []struct {
		pause int
		parts []string
		want  string
	}{
		{1400, []string{"客服正忙，", "麻烦您稍候。"}, "waiting"},
		{2000, []string{"客服正忙，", "麻烦您稍候。"}, "waiting human"},
		{1400, []string{"客服正忙，", "麻烦您稍等一下。"}, "waiting human"},
		{1400, []string{"客服正忙，", "不好意思，请稍候。"}, "waiting human"},
		{1400, []string{"客服正忙，", "对不起，请不要挂机。"}, "waiting human"},
		{1400, []string{"如需继续等待，请按1。", "麻烦您稍候。"}, "press1 human"},
		{1400, []string{"您好，", "您的退款需要等待。"}, "attention"},
		{1400, []string{"客服正忙，", "您好，工作人员比较忙，请您留下电话。"}, "waiting attention"},
		{1400, []string{"请不要挂机，谢谢，继续等待，请按0，", "转人工客服。"}, "attention"},
		{1400, []string{"请保持在线，", "客服正忙，继续等待，请按0，", "返回主菜单。"}, "waiting attention"},
		{1400, []string{"请不要挂机，", "谢谢，", "客服正忙，", "继续等待，请按0，", "转人工客服。"}, "waiting attention"},
		{4000, []string{"请不要挂机，", "继续等待，请按1。"}, "waiting press1"},
		{1400, []string{"感谢致电中国移动，投诉热线，", "工作人员正忙，", "请按1，继续等待，", "请按2。"}, "waiting attention"},
		{1400, []string{"Welcome to Acme. Hang up.", "We are experiencing a high volume of calls.", "Press 1. To continue holding,", "press 2."}, "waiting attention"},
		{4000, []string{"客服正忙，请稍候。", "抱歉让您排队这么久。"}, "waiting human"},
		{1400, []string{"坐席全忙，请继续等待。", "自助查询不用排队。"}, "waiting"},
		{1400, []string{"坐席全忙，", "请耐心等待，晚点一定为您接通。"}, "waiting"},
		{1400, []string{"坐席全忙，", "请继续等待或稍后致电。"}, "waiting"},
		{1400, []string{"坐席全忙，继续等待请按1，请不要挂机。", "坐席全忙，继续等待请按1，请不要挂机。"}, "press1"},
		{1400, []string{"坐席全忙，继续等待请按1，请不要挂机。", "继续等待请按0，"}, "press1 attention"},
	} {
		if got := strings.Join(decisions(hearQueue(t, speak(tc.parts, tc.pause))), " "); got != tc.want {
			t.Errorf("%q, pauses of %d ms: %s, want %s", tc.parts, tc.pause, got, tc.want)
		}
	}
}
