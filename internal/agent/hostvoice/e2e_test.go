package hostvoice

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/f0rmatting/haobot/internal/agent/media"
	"github.com/f0rmatting/haobot/internal/agent/modem"
	"github.com/f0rmatting/haobot/internal/agent/pcm"
	"github.com/f0rmatting/haobot/internal/agent/quality"
	"github.com/f0rmatting/haobot/internal/agent/service"
	"github.com/f0rmatting/haobot/internal/agent/simims"
	"github.com/f0rmatting/haobot/internal/agent/simmodem"
	"github.com/f0rmatting/haobot/internal/agent/store"
	"github.com/f0rmatting/haobot/internal/agent/transport"
)

// syncBuffer collects log output from many goroutines.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// sipSink is where sipgo's default logger writes; TestMain installs it once
// so a test can capture it without racing the library's goroutines.
var sipSink = struct {
	mu sync.Mutex
	w  io.Writer
}{w: io.Discard}

type sinkWriter struct{}

func (sinkWriter) Write(p []byte) (int, error) {
	sipSink.mu.Lock()
	defer sipSink.mu.Unlock()
	return sipSink.w.Write(p)
}

func captureSIP(t *testing.T, w io.Writer) {
	sipSink.mu.Lock()
	sipSink.w = w
	sipSink.mu.Unlock()
	t.Cleanup(func() {
		sipSink.mu.Lock()
		sipSink.w = io.Discard
		sipSink.mu.Unlock()
	})
}

// endToEnd is the agent's device manager on a simulated modem whose calls
// go through host IMS.
type endToEnd struct {
	hub  *simmodem.Hub
	dev  *simmodem.Device
	svc  *service.Service
	st   *store.Store
	ctl  http.Handler
	logs *syncBuffer
	stop func() // the agent, and waits for it

	mu        sync.Mutex
	announced []string // the texts OnMessages was given
}

func startEndToEnd(t *testing.T) *endToEnd { return startWithVoice(t, High) }

func startWithVoice(t *testing.T, quality Quality) *endToEnd {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "e2e.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	old := simmodem.Default
	hub := simmodem.NewHub(1)
	simmodem.Default = hub
	dev := hub.Device("sim0")
	// As a real EC20: the factory's switch takes a reboot.
	dev.SetIMSNeedsRestart(true)
	dev.SetRebootTime(300 * time.Millisecond)
	logs := &syncBuffer{}
	// The agent's -debug logger, and sipgo's default logger at the level
	// production leaves it (Info).
	log := slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	captureSIP(t, logs)
	e := &endToEnd{hub: hub, dev: dev, st: st, ctl: simmodem.ControlHandler(hub), logs: logs}
	opts := service.Options{
		PollInterval: time.Second, Storage: "ME", ScanStorages: []string{"ME"}, DeleteAfterSave: true,
		HostVoice: Factory(log, quality),
		VoiceChoice: func(context.Context, string, transport.Config) (service.VoiceChoice, error) {
			return service.VoiceChoice{Host: true}, nil
		},
		OnMessages: func(msgs []store.Message) {
			e.mu.Lock()
			defer e.mu.Unlock()
			for _, m := range msgs {
				e.announced = append(e.announced, m.Body)
			}
		},
	}
	m := service.NewManager(opts, nil, transport.KindSim, st, log)
	ctx, cancel := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	wg.Go(func() { m.Run(ctx) })
	stop := func() {
		cancel()
		wg.Wait()
		waitFor(t, 10*time.Second, "services stopped", func() bool { return len(m.Services()) == 0 })
		waitFor(t, 10*time.Second, "ports closed", func() bool { return !dev.ATOpen() && !dev.AudioOpen() })
	}
	t.Cleanup(func() {
		stop()
		simmodem.Default = old
		hub.Close()
	})
	e.stop = stop
	waitFor(t, 10*time.Second, "service", func() bool {
		for _, s := range m.Services() {
			if snap := s.Snapshot(); snap.Connected && snap.SMSReady {
				e.svc = s
				return true
			}
		}
		return false
	})
	waitFor(t, 10*time.Second, "host registration", func() bool {
		hv := e.svc.Snapshot().HostVoice
		return hv != nil && hv.Registered
	})
	if dev.IMSMode() != modem.IMSOff {
		t.Fatalf("module VoLTE %d while the host has IMS", dev.IMSMode())
	}
	if dev.Reboots() != 1 {
		t.Fatalf("%d reboots, want the one switch", dev.Reboots())
	}
	return e
}

func (e *endToEnd) control(t *testing.T, path, body string) {
	t.Helper()
	req := httptest.NewRequest("POST", path, strings.NewReader(body))
	req.Host = "127.0.0.1:9082"
	w := httptest.NewRecorder()
	e.ctl.ServeHTTP(w, req)
	if w.Code != 200 {
		t.Fatalf("%s: %d %s", path, w.Code, w.Body.String())
	}
}

func (e *endToEnd) callIs(t *testing.T, what string, ok func(service.CallInfo) bool) service.CallInfo {
	t.Helper()
	var got service.CallInfo
	waitFor(t, 15*time.Second, what, func() bool {
		calls := e.svc.Snapshot().Calls
		if len(calls) == 1 && ok(calls[0]) {
			got = calls[0]
			return true
		}
		return false
	})
	return got
}

func (e *endToEnd) noCalls(t *testing.T) {
	t.Helper()
	waitFor(t, 10*time.Second, "no calls", func() bool {
		return len(e.svc.Snapshot().Calls) == 0 && e.hub.Core().CallState(e.dev.Number()) == ""
	})
}

// incomingCall rings sim0 from the core, answers in the agent, hears the
// core's tone and hangs up from the agent.
func incomingCall(t *testing.T, e *endToEnd) {
	ctx := context.Background()
	e.control(t, "/devices/sim0/call", `{"from":"13900000002"}`)
	e.callIs(t, "ringing", func(c service.CallInfo) bool { return c.Incoming && c.State == modem.CallIncoming })
	if e.hub.Core().CallState(e.dev.Number()) != "ringing" {
		t.Fatal("the core does not see the call ringing")
	}
	stream := e.svc.AttachAudio()
	defer stream.Close()
	if err := e.svc.Answer(ctx); err != nil {
		t.Fatal(err)
	}
	e.callIs(t, "answered", func(c service.CallInfo) bool { return c.State == modem.CallActive && !c.AnsweredAt.IsZero() })
	waitFor(t, 3*time.Second, "audio", func() bool {
		a := e.svc.Snapshot().Audio
		return a.Active || a.Error != ""
	})
	if a := e.svc.Snapshot().Audio; strings.Contains(a.Error, media.ErrNoCodec.Error()) {
		t.Skip("no AMR codec in this build")
	} else if a.Error != "" {
		t.Fatal(a.Error)
	}
	deadline := time.After(3 * time.Second)
	for heard := false; !heard; {
		select {
		case f := <-stream.Frames():
			heard = tone(f, 440) > 0.5
		case <-deadline:
			t.Fatal("no 440 Hz from the core")
		}
	}
	if err := e.svc.Hangup(ctx); err != nil {
		t.Fatal(err)
	}
	e.noCalls(t)
}

// outgoingCall dials a number the core answers after 2 s, sends a key and
// has the far end hang up.
func outgoingCall(t *testing.T, e *endToEnd) {
	ctx := context.Background()
	start := time.Now()
	if err := e.svc.Dial(ctx, "13800009999"); err != nil {
		t.Fatal(err)
	}
	e.callIs(t, "dialing", func(c service.CallInfo) bool { return !c.Incoming })
	c := e.callIs(t, "answered", func(c service.CallInfo) bool { return c.State == modem.CallActive })
	if d := time.Since(start); d < 1500*time.Millisecond {
		t.Fatalf("answered after %v, before the core's 2 s", d)
	}
	if c.Number != "13800009999" {
		t.Fatalf("call %+v", c)
	}
	if err := e.svc.SendDTMF(ctx, "9"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, 3*time.Second, "DTMF at the core", func() bool { return e.hub.Core().DTMF(e.dev.Number()) == "9" })
	if err := e.hub.Core().Hangup(e.dev.Number()); err != nil {
		t.Fatal(err)
	}
	e.noCalls(t)
}

// The bit rate of our voice goes up during a call, unless Factory was told
// to stay at the standard one. With EVS chosen and a phone that has it, it is
// EVS, or as ever in a build that has none.
func TestEndToEndVoiceRate(t *testing.T) {
	for _, c := range []struct {
		quality     Quality
		first, next string
	}{{Standard, "AMR-WB 12.65×", ""}, {High, "AMR-WB 12.65×", "AMR-WB 14.25×"}, {EVS, "EVS 13.2×", "EVS 16.4×"}} {
		_, noEVS := media.EVSReady(pcm.Full)
		if c.quality == EVS && noEVS != nil {
			c.first, c.next = "AMR-WB 12.65×", "AMR-WB 14.25×"
		}
		e := startWithVoice(t, c.quality)
		e.hub.Core().SetEVS(simims.EVSByPhone)
		e.control(t, "/devices/sim0/call", `{"from":"13900000002"}`)
		e.callIs(t, "ringing", func(c service.CallInfo) bool { return c.State == modem.CallIncoming })
		if err := e.svc.Answer(context.Background()); err != nil {
			t.Fatal(err)
		}
		e.callIs(t, "answered", func(c service.CallInfo) bool { return c.State == modem.CallActive })
		waitFor(t, 15*time.Second, "50 frames of ours", func() bool { // more than one step up takes
			a := e.svc.Snapshot().Audio
			return a.Error != "" || a.MicFrames+a.FillFrames >= 50
		})
		if strings.Contains(e.svc.Snapshot().Audio.Error, media.ErrNoCodec.Error()) {
			t.Skip("no AMR codec in this build")
		}
		if err := e.svc.Hangup(context.Background()); err != nil {
			t.Fatal(err)
		}
		e.noCalls(t)
		waitFor(t, 5*time.Second, "the count", func() bool { return strings.Contains(e.logs.String(), "msg=通话结束") })
		_, sent, _ := strings.Cut(e.logs.String(), "发出的码率 ")
		if !strings.HasPrefix(sent, c.first) || c.next != "" && !strings.Contains(sent, c.next) || c.next == "" && strings.Contains(sent, "14.25") {
			t.Fatalf("%s: sent %.80s", c.quality, sent)
		}
		if c.quality == EVS && strings.Contains(e.logs.String(), "用不了 EVS") != (noEVS != nil) {
			t.Fatalf("codec: %v, log:\n%s", noEVS, e.logs.String())
		}
		e.stop()
	}
}

// A build whose EVS is too slow for super-wideband does with wideband, and one
// that cannot do that either goes without EVS.
func TestVoiceRate(t *testing.T) {
	for _, c := range []struct {
		quality Quality
		works   []int
		want    Quality
		rate    int
	}{
		{High, []int{pcm.Full, pcm.Wide}, High, pcm.Wide},
		{Standard, nil, Standard, pcm.Wide},
		{EVS, []int{pcm.Full, pcm.Wide}, EVS, pcm.Full},
		{EVS, []int{pcm.Wide}, EVS, pcm.Wide},
		{EVS, nil, High, pcm.Wide},
	} {
		quality, rate := voiceRate(slog.New(slog.DiscardHandler), c.quality, func(rate int) (time.Duration, error) {
			if slices.Contains(c.works, rate) {
				return time.Millisecond, nil
			}
			return 0, errors.New("太慢")
		})
		if quality != c.want || rate != c.rate {
			t.Errorf("%s where %v work: %s at %d", c.quality, c.works, quality, rate)
		}
	}
}

func TestEndToEndIncomingCall(t *testing.T) {
	e := startEndToEnd(t)
	incomingCall(t, e)
	if e.dev.IMSMode() != modem.IMSOff {
		t.Fatal("module VoLTE came back during the call")
	}
}

func TestEndToEndOutgoingCall(t *testing.T) {
	e := startEndToEnd(t)
	outgoingCall(t, e)
}

// messages lists the stored messages, the latest first.
func (e *endToEnd) messages(t *testing.T) []store.Message {
	t.Helper()
	msgs, _, err := e.st.ListMessages(context.Background(), store.Filter{}, 100, 0)
	if err != nil {
		t.Fatal(err)
	}
	return msgs
}

// An SMS the network sends over IMS is in the store, and announced, by the
// time the network hears that it was kept.
func TestEndToEndSMS(t *testing.T) {
	e := startEndToEnd(t)
	long := strings.Repeat("长短信测试。", 40)
	e.control(t, "/devices/sim0/sms", `{"from":"10690000","text":"验证码 654321，5 分钟内有效"}`)
	e.control(t, "/devices/sim0/sms", `{"from":"+8613900000002","text":"`+long+`"}`)
	msgs := e.messages(t)
	if len(msgs) != 2 {
		t.Fatalf("%d messages: %+v", len(msgs), msgs)
	}
	for _, m := range msgs {
		if m.DeviceID != e.dev.IMEI() || m.Direction != store.DirectionIn || !m.Complete || m.Kind != store.KindSMS {
			t.Errorf("message %+v", m)
		}
	}
	if m := msgs[0]; m.Sender != "+8613900000002" || m.Body != long || m.Parts != 4 {
		t.Errorf("long message %+v", m)
	}
	if m := msgs[1]; m.Sender != "10690000" || m.Body != "验证码 654321，5 分钟内有效" {
		t.Errorf("short message %+v", m)
	}
	reports := 0
	for _, r := range e.hub.Core().Requests(e.dev.Number()) {
		if r == "MESSAGE esp" {
			reports++
		}
	}
	if reports != 5 {
		t.Errorf("%d reports for 5 parts", reports)
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if !slices.Equal(e.announced, []string{"验证码 654321，5 分钟内有效", long}) {
		t.Errorf("announced %q", e.announced)
	}
}

// A class 0 SMS (闪信) over IMS shows with the call it comes before, and is in
// the store like any other.
func TestEndToEndFlash(t *testing.T) {
	e := startEndToEnd(t)
	e.control(t, "/devices/sim0/sms", `{"from":"10690000","text":"普通短信"}`)
	e.control(t, "/devices/sim0/flash", `{"from":"10690000","text":"快递到楼下了"}`)
	e.control(t, "/devices/sim0/call", `{"from":"13900000002"}`)
	c := e.callIs(t, "ringing", func(c service.CallInfo) bool { return c.Incoming && c.State == modem.CallIncoming })
	if len(c.Flash) != 1 || c.Flash[0].Text != "快递到楼下了" || c.Flash[0].From != "10690000" {
		t.Errorf("shown with the call: %+v", c.Flash)
	}
	e.control(t, "/devices/sim0/flash", `{"from":"13900000002","text":"请接一下"}`)
	e.callIs(t, "the second text", func(c service.CallInfo) bool { return len(c.Flash) == 2 && c.Flash[1].Text == "请接一下" })
	if msgs := e.messages(t); len(msgs) != 3 || msgs[0].Body != "请接一下" || msgs[0].Kind != store.KindSMS {
		t.Errorf("messages %+v", msgs)
	}
}

// How the voice gets here is known during a call, and whose reception is to
// blame when it does badly; also when the far end goes without a word.
func TestEndToEndQuality(t *testing.T) {
	e := startEndToEnd(t)
	e.control(t, "/devices/sim0/call", `{"from":"13900000002"}`)
	e.callIs(t, "ringing", func(c service.CallInfo) bool { return c.State == modem.CallIncoming })
	if err := e.svc.Answer(context.Background()); err != nil {
		t.Fatal(err)
	}
	e.callIs(t, "answered", func(c service.CallInfo) bool { return c.State == modem.CallActive })
	if strings.Contains(e.svc.Snapshot().Audio.Error, media.ErrNoCodec.Error()) {
		t.Skip("no AMR codec in this build")
	}
	e.callIs(t, "a good line", func(c service.CallInfo) bool {
		return c.Quality == service.CallQuality{Line: quality.Good}
	})
	e.control(t, "/devices/sim0/signal-weak", "")
	e.control(t, "/devices/sim0/line-lossy", "")
	waitFor(t, 20*time.Second, "loss at home", func() bool {
		c := e.svc.Snapshot().Calls
		return len(c) == 1 && c[0].Quality == service.CallQuality{Line: quality.Poor, Side: service.SideHome}
	})
	e.control(t, "/devices/sim0/line-dead", "")
	waitFor(t, 20*time.Second, "the far end gone", func() bool {
		c := e.svc.Snapshot().Calls
		return len(c) == 1 && c[0].Quality.Gone && c[0].Quality.Side == service.SideHome && c[0].State == modem.CallActive
	})
	e.control(t, "/devices/sim0/line-good", "")
	e.callIs(t, "the far end back", func(c service.CallInfo) bool { return !c.Quality.Gone })
	if err := e.svc.Hangup(context.Background()); err != nil {
		t.Fatal(err)
	}
	e.noCalls(t)
	waitFor(t, 5*time.Second, "the count", func() bool { return strings.Contains(e.logs.String(), "msg=通话结束") })
	if _, line, _ := strings.Cut(e.logs.String(), "收到的语音丢 "); !strings.Contains(line, "对方的收包报告 ") {
		t.Errorf("log: %.300s", line)
	}
}

// The module's storage is not read while a call goes on; an SMS over IMS
// does not wait for the call to end.
func TestEndToEndSMSDuringCall(t *testing.T) {
	e := startEndToEnd(t)
	e.control(t, "/devices/sim0/call", `{"from":"13900000002"}`)
	e.callIs(t, "ringing", func(c service.CallInfo) bool { return c.Incoming && c.State == modem.CallIncoming })
	if err := e.svc.Answer(context.Background()); err != nil {
		t.Fatal(err)
	}
	e.callIs(t, "answered", func(c service.CallInfo) bool { return c.State == modem.CallActive })
	e.control(t, "/devices/sim0/sms", `{"from":"10690000","text":"通话中"}`)
	if msgs := e.messages(t); len(msgs) != 1 || msgs[0].Body != "通话中" {
		t.Errorf("messages %+v", msgs)
	}
	e.callIs(t, "still up", func(c service.CallInfo) bool { return c.State == modem.CallActive })
	if err := e.svc.Hangup(context.Background()); err != nil {
		t.Fatal(err)
	}
	e.noCalls(t)
}

// send sends an SMS and returns how it went, once that is known.
func (e *endToEnd) send(t *testing.T, to, text string) store.Message {
	t.Helper()
	msg, err := e.svc.Send(context.Background(), to, text)
	if err != nil {
		t.Fatal(err)
	}
	return e.outcome(t, msg.ID)
}

func (e *endToEnd) outcome(t *testing.T, id int64) store.Message {
	t.Helper()
	var msg store.Message
	waitFor(t, 5*time.Second, "how the SMS went", func() bool {
		var err error
		if msg, err = e.st.GetMessage(context.Background(), id); err != nil {
			t.Fatal(err)
		}
		return msg.Status != store.StatusSending
	})
	return msg
}

// While the module's own VoLTE is off it hangs when told to send an SMS: the
// host must send it.
func TestEndToEndSendSMS(t *testing.T) {
	e := startEndToEnd(t)
	long := strings.Repeat("长短信测试。", 40)
	for _, text := range []string{"收到，谢谢", "OK", long} {
		if m := e.send(t, "13900000002", text); m.Status != store.StatusSent || m.Error != "" {
			t.Fatalf("%.20s: %s %s", text, m.Status, m.Error)
		}
	}
	var got []string
	for _, m := range e.dev.Sent() {
		if m.To != "13900000002" {
			t.Errorf("sent to %s", m.To)
		}
		got = append(got, m.Text)
	}
	if !slices.Equal(got, []string{"收到，谢谢", "OK", long}) {
		t.Errorf("sent %q", got)
	}
	// To the card's own number, as the self-test sends it.
	if m := e.send(t, e.dev.Number(), long); m.Status != store.StatusSent {
		t.Fatalf("to itself: %s %s", m.Status, m.Error)
	}
	waitFor(t, 5*time.Second, "the message to itself", func() bool {
		return slices.ContainsFunc(e.messages(t), func(m store.Message) bool {
			return m.Direction == store.DirectionIn && m.Body == long && m.Complete
		})
	})
	if e.dev.Hung() || e.svc.Snapshot().Health.PingFailures > 0 {
		t.Error("the module was told to send it")
	}
}

// However long the network takes over an SMS, calls go on: the far end's
// hanging up shows at once, and the next call rings.
func TestEndToEndCallsWhileSending(t *testing.T) {
	e := startEndToEnd(t)
	ctx := context.Background()
	release := make(chan struct{})
	taken := make(chan struct{}, 1)
	e.hub.Core().OnSubmit(func(string, simims.Submission) simims.Outcome {
		taken <- struct{}{}
		<-release
		return simims.Outcome{}
	})
	e.control(t, "/devices/sim0/call", `{"from":"13900000002"}`)
	e.callIs(t, "ringing", func(c service.CallInfo) bool { return c.Incoming && c.State == modem.CallIncoming })
	if err := e.svc.Answer(ctx); err != nil {
		t.Fatal(err)
	}
	e.callIs(t, "answered", func(c service.CallInfo) bool { return c.State == modem.CallActive })
	msg, err := e.svc.Send(ctx, "13900000002", "通话中回一条")
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-taken:
	case <-time.After(5 * time.Second):
		t.Error("the network got no SMS")
	}
	start := time.Now()
	if err := e.hub.Core().Hangup(e.dev.Number()); err != nil {
		t.Fatal(err)
	}
	waitFor(t, 5*time.Second, "the call's end", func() bool { return len(e.svc.Snapshot().Calls) == 0 })
	if d := time.Since(start); d > 2*time.Second {
		t.Errorf("the call ended after %v", d)
	}
	start = time.Now()
	e.control(t, "/devices/sim0/call", `{"from":"13900000003"}`)
	e.callIs(t, "ringing again", func(c service.CallInfo) bool { return c.Incoming && c.State == modem.CallIncoming })
	if err := e.svc.Hangup(ctx); err != nil {
		t.Fatal(err)
	}
	e.noCalls(t)
	if d := time.Since(start); d > 3*time.Second {
		t.Errorf("the next call took %v", d)
	}
	if m, err := e.st.GetMessage(ctx, msg.ID); err != nil || m.Status != store.StatusSending {
		t.Errorf("the SMS is %s, %v while the network is at it", m.Status, err)
	}
	close(release)
	if m := e.outcome(t, msg.ID); m.Status != store.StatusSent {
		t.Errorf("the SMS is %s %s", m.Status, m.Error)
	}
}

// Without a registration nothing is sent, and the module is left alone; a
// message on its way as the registration ends fails and does not hang.
func TestEndToEndSendSMSUnregistered(t *testing.T) {
	e := startEndToEnd(t)
	e.hub.Core().OnSubmit(func(string, simims.Submission) simims.Outcome { return simims.Outcome{Silent: true} })
	msg, err := e.svc.Send(context.Background(), "13900000002", "没有回执")
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, 5*time.Second, "the network's 202", func() bool { return strings.Contains(e.logs.String(), "← 202 Accepted") })
	if !e.dev.DetachIMS() {
		t.Fatal("no connection to drop")
	}
	if m := e.outcome(t, msg.ID); m.Status != store.StatusFailed || m.Error != "网络收下了短信，但主机线路断开了，不知道发出去没有，对方可能已经收到" {
		t.Errorf("%s %s", m.Status, m.Error)
	}
	waitFor(t, 5*time.Second, "the registration's end", func() bool {
		hv := e.svc.Snapshot().HostVoice
		return hv != nil && !hv.Registered
	})
	if _, err := e.svc.Send(context.Background(), "13900000002", "没登记"); err == nil || !strings.Contains(err.Error(), "还没登记上 IMS") {
		t.Errorf("error %v", err)
	}
	if e.dev.Hung() || len(e.dev.Sent()) != 1 {
		t.Errorf("sent %+v, hung %v", e.dev.Sent(), e.dev.Hung())
	}
}

// The network sends an SMS again when our report on it was lost.
func TestEndToEndSMSAgain(t *testing.T) {
	e := startEndToEnd(t)
	tpdu, _ := hex.DecodeString("040b911346610089f60000208062917314080ae8329bfd4697d9ec37")
	for range 3 {
		cause, err := e.hub.Core().DeliverSMS(e.dev.Number(), []byte{0x91, 0x13, 0x26, 0x04, 0x00, 0x00, 0xf0}, tpdu)
		if cause != 0 || err != nil {
			t.Fatalf("cause %d, %v", cause, err)
		}
	}
	if msgs := e.messages(t); len(msgs) != 1 || msgs[0].Body != "hellohello" {
		t.Errorf("messages %+v", msgs)
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if len(e.announced) != 1 {
		t.Errorf("announced %q", e.announced)
	}
}

// callNote matches the upstream log notes of calls and new messages, which
// show the other party's number on purpose, as they do for the module's.
var callNote = regexp.MustCompile(`msg="?(【[^】]*】)?(来电：|拨出电话：|通话结束：|已拒接：|未接来电：|未接通：|new message")`)

// keyHex is a run long enough to be RES (8 bytes) or CK/IK (16 bytes).
var keyHex = regexp.MustCompile(`[0-9a-fA-F]{16,}`)

func TestLogsHaveNoIdentity(t *testing.T) {
	e := startEndToEnd(t)
	incomingCall(t, e)
	outgoingCall(t, e)
	e.control(t, "/devices/sim0/sms", `{"from":"13900000002","text":"验证码 654321，5 分钟内有效"}`)
	e.send(t, "13900000003", "回一条 765432")

	// The last is the number of the SMS service centre.
	secrets := []string{e.dev.IMSI(), e.dev.IMEI(), e.dev.Number(), "13900000002", "13900000003", "765432", "回一条", "001A0001A2B", "13800000000"}
	last := e.hub.Core().LastRegister(e.dev.Number())
	if last == nil {
		t.Fatal("no REGISTER at the core")
	}
	if pani := last.GetHeader("P-Access-Network-Info"); pani == nil || !strings.HasSuffix(pani.Value(), "001A0001A2B") {
		t.Fatalf("P-Access-Network-Info %v", pani)
	}
	nonce := regexp.MustCompile(`nonce="([^"]+)"`).FindStringSubmatch(last.GetHeader("Authorization").Value())
	if nonce == nil {
		t.Fatal("no nonce in the last REGISTER")
	}
	secrets = append(secrets, nonce[1])
	check := func(where, text string) {
		t.Helper()
		for _, s := range secrets {
			if strings.Contains(text, s) {
				t.Errorf("%s shows %s: %s", where, s, text)
			}
		}
		if k := keyHex.FindString(text); k != "" {
			t.Errorf("%s shows hex %s: %s", where, k, text)
		}
	}
	logs := e.logs.String()
	if !strings.Contains(logs, `msg="主机 IMS 信令" line=sim0 summary="← 401`) {
		t.Errorf("no signalling summaries in the logs")
	}
	if !strings.Contains(logs, "主机已登记 IMS") {
		t.Fatalf("logs not captured:\n%s", logs)
	}
	if !strings.Contains(logs, "正文 6 字节，RP-ACK") || strings.Contains(logs, "654321") || strings.Contains(logs, "验证码") {
		t.Errorf("no SMS in the logs, or what it says:\n%s", logs)
	}
	if !strings.Contains(logs, "，RP-DATA") {
		t.Error("the SMS we sent is not in the logs")
	}
	if strings.Contains(logs, "call audio read") {
		t.Errorf("a call's end read as an audio failure:\n%s", logs)
	}
	for line := range strings.SplitSeq(logs, "\n") {
		if !callNote.MatchString(line) {
			check("log", line)
		}
	}

	// The device record and identity show the IMEI and SIM by design.
	snap := e.svc.Snapshot()
	snap.Device, snap.Identity = store.Device{}, modem.Identity{}
	raw, err := json.Marshal(snap)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(raw, []byte(`"hostVoice":{`)) {
		t.Fatalf("snapshot without hostVoice: %s", raw)
	}
	check("snapshot", string(raw))
}

// The agent stops, and the network challenges the deregistration: the SIM
// must answer though the session goroutine waits for the line to close.
func TestChallengedEndOfAgent(t *testing.T) {
	e := startEndToEnd(t)
	e.hub.Core().ChallengeEnd()
	e.stop()
	if e.hub.Core().Registered(e.dev.Number()) || strings.Contains(e.logs.String(), "没得到确认") {
		t.Fatalf("still registered at the core:\n%s", e.logs.String())
	}
}

func TestEndToEndCallWaitingAndHold(t *testing.T) {
	e := startEndToEnd(t)
	ctx := context.Background()

	// First incoming call answered.
	e.control(t, "/devices/sim0/call", `{"from":"13900000002"}`)
	first := e.callIs(t, "first ringing", func(c service.CallInfo) bool { return c.Incoming && c.State == modem.CallIncoming })
	if err := e.svc.Answer(ctx); err != nil {
		t.Fatal(err)
	}
	waitFor(t, 5*time.Second, "first active", func() bool {
		calls := e.svc.Snapshot().Calls
		return len(calls) == 1 && calls[0].Generation == first.Generation && calls[0].State == modem.CallActive
	})

	// Second incoming call arrives as Waiting instead of 486.
	e.control(t, "/devices/sim0/call", `{"from":"13900000003"}`)
	var second service.CallInfo
	waitFor(t, 5*time.Second, "second waiting", func() bool {
		calls := e.svc.Snapshot().Calls
		if len(calls) == 2 && calls[0].State == modem.CallActive && calls[1].State == modem.CallWaiting {
			second = calls[1]
			return true
		}
		return false
	})

	// Hold & Accept second call.
	ctx2 := service.WithCallTarget(ctx, service.CallTarget{Generation: second.Generation, State: "ringing"})
	if err := e.svc.AnswerCall(ctx2, true); err != nil {
		t.Fatal(err)
	}
	waitFor(t, 5*time.Second, "first held, second active", func() bool {
		calls := e.svc.Snapshot().Calls
		return len(calls) == 2 && calls[0].Generation == first.Generation && calls[0].State == modem.CallHeld &&
			calls[1].Generation == second.Generation && calls[1].State == modem.CallActive
	})

	// Swap back to first.
	ctx1 := service.WithCallTarget(ctx, service.CallTarget{Generation: first.Generation, State: "owned"})
	if err := e.svc.Hold(ctx1, false); err != nil {
		t.Fatal(err)
	}
	waitFor(t, 5*time.Second, "first active, second held", func() bool {
		calls := e.svc.Snapshot().Calls
		return len(calls) == 2 && calls[0].Generation == first.Generation && calls[0].State == modem.CallActive &&
			calls[1].Generation == second.Generation && calls[1].State == modem.CallHeld
	})

	// Remote hangs up active call (first); held call (second) auto-resumes.
	e.control(t, "/devices/sim0/hangup", `{"from":"13900000002"}`)
	waitFor(t, 5*time.Second, "second auto-resumed", func() bool {
		calls := e.svc.Snapshot().Calls
		return len(calls) == 1 && calls[0].Generation == second.Generation && calls[0].State == modem.CallActive
	})

	if err := e.svc.Hangup(ctx); err != nil {
		t.Fatal(err)
	}
	e.noCalls(t)
}
