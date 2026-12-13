package main

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"log/slog"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/f0rmatting/haobot/internal/agent/service"
	"github.com/f0rmatting/haobot/internal/agent/simmodem"
	"github.com/f0rmatting/haobot/internal/agent/store"
	"github.com/f0rmatting/haobot/internal/agent/transport"
)

func TestSimAssistantFlag(t *testing.T) {
	dir := t.TempDir()
	err := runServe([]string{"-sim-assistant", "-data", dir})
	if err == nil || err.Error() != "-sim-assistant 只能和模拟模组一起用" {
		t.Fatalf("flag error: %v", err)
	}
	files, err := os.ReadDir(dir)
	if err != nil || len(files) != 0 {
		t.Fatal("invalid flag touched data directory")
	}
}

type observedSimAssistant struct {
	simAssistant
	finished chan []service.TranscriptLine
}

func (a observedSimAssistant) Handle(ctx context.Context, c *service.AssistantCall) {
	a.simAssistant.Handle(ctx, c)
	a.finished <- c.Lines()
}

func waitForScript(t *testing.T, what string, check func() bool) {
	t.Helper()
	timeout := time.After(6 * time.Second)
	tick := time.NewTicker(5 * time.Millisecond)
	defer tick.Stop()
	for !check() {
		select {
		case <-tick.C:
		case <-timeout:
			t.Fatalf("timed out waiting for %s", what)
		}
	}
}

func scriptedCall(t *testing.T, delay time.Duration) (*service.Service, *store.Store, *simmodem.Device, <-chan []service.TranscriptLine) {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "sim.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	prev := simmodem.Default
	simmodem.Default = simmodem.NewHub(1)
	dev := simmodem.Default.Device("sim0")
	a := observedSimAssistant{simAssistant{delay: func(context.Context) time.Duration { return delay }}, make(chan []service.TranscriptLine, 1)}
	svc := service.New(service.Options{Transport: transport.Config{Kind: transport.KindSim, Device: "sim0"}, Storage: "ME", PollInterval: time.Hour, Assistant: a}, st, slog.New(slog.DiscardHandler))
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { defer close(done); svc.Run(ctx) }()
	t.Cleanup(func() { cancel(); <-done; simmodem.Default = prev })
	waitForScript(t, "sim ready", func() bool { return svc.Snapshot().SMSReady })
	return svc, st, dev, a.finished
}

var wantScript = []struct{ role, text string }{
	{"assistant", "您好，请问哪位？"}, {"caller", "我是快递。"}, {"assistant", "好的，请问有什么事？"}, {"caller", "东西放门口可以吗？"}, {"assistant", "好的，我会转告他。"},
}

// Measure the 660 Hz component of one incoming PCM frame. The modem's own
// 440 Hz prompt alone is well below the threshold.
func amplitude(frame []byte, hz float64) float64 {
	var sin, cos float64
	n := len(frame) / 2
	for i := 0; i < n; i++ {
		x := float64(int16(binary.LittleEndian.Uint16(frame[2*i:])))
		angle := 2 * math.Pi * hz * float64(i) / 8000
		sin += x * math.Sin(angle)
		cos += x * math.Cos(angle)
	}
	return 2 * math.Hypot(sin, cos) / float64(n)
}

func TestSimAssistantCall(t *testing.T) {
	const delay = time.Second
	svc, st, dev, _ := scriptedCall(t, delay)
	stream := svc.AttachAudio()
	defer stream.Close()
	if err := dev.IncomingCall("13900000002"); err != nil {
		t.Fatal(err)
	}
	waitForScript(t, "scheduled pick-up", func() bool { return !svc.Snapshot().Assistant.AnswerAt.IsZero() })
	snap := svc.Snapshot()
	waitForScript(t, "ringing call published", func() bool { return len(svc.Snapshot().Calls) == 1 })
	c := svc.Snapshot().Calls[0]
	if snap.Assistant.AnswerAt.Sub(c.StartedAt) < delay || !c.AnsweredAt.IsZero() {
		t.Fatal("did not ring for configured delay")
	}
	waitForScript(t, "assistant active", func() bool { return svc.Snapshot().Assistant.Active })
	if svc.Snapshot().Calls[0].AnsweredAt.Before(snap.Assistant.AnswerAt) {
		t.Fatal("answered early")
	}
	deadline := time.After(4 * time.Second)
	for heard := false; !heard; {
		select {
		case pcm := <-stream.Frames():
			heard = amplitude(pcm, 660) > 2000
		case <-deadline:
			t.Fatal("no 660 Hz tone on the listening stream")
		}
	}
	var prev time.Time
	for i, line := range wantScript {
		waitForScript(t, line.text, func() bool { return len(svc.Snapshot().Assistant.Lines) > i })
		l := svc.Snapshot().Assistant.Lines[i]
		if l.Role != line.role || l.Text != line.text || !l.Final {
			t.Fatalf("line %d: %+v", i, l)
		}
		if !prev.IsZero() && l.At.Sub(prev) < 1400*time.Millisecond {
			t.Fatalf("lines too close: %v", l.At.Sub(prev))
		}
		prev = l.At
	}
	waitForScript(t, "script hung up", func() bool { return len(svc.Snapshot().Calls) == 0 })
	rec, err := st.GetCall(t.Context(), c.RecordID)
	if err != nil || rec.HandledBy != "assistant" || rec.Status != "completed" {
		t.Fatalf("call record: %+v, %v", rec, err)
	}
	var summary map[string]string
	want := map[string]string{"caller": "快递", "purpose": "问东西能不能放门口", "urgency": "低", "callback": "不需要", "category": "快递外卖", "brief": "快递：问东西能不能放门口"}
	if json.Unmarshal([]byte(rec.Summary), &summary) != nil || !reflect.DeepEqual(summary, want) {
		t.Fatalf("summary: %s", rec.Summary)
	}
	var lines []service.TranscriptLine
	if json.Unmarshal([]byte(rec.Transcript), &lines) != nil || len(lines) != len(wantScript) {
		t.Fatalf("saved transcript: %s", rec.Transcript)
	}
}

func TestSimAssistantTakeover(t *testing.T) {
	svc, st, dev, done := scriptedCall(t, 0)
	if err := dev.IncomingCall("13900000002"); err != nil {
		t.Fatal(err)
	}
	waitForScript(t, "second line", func() bool { return len(svc.Snapshot().Assistant.Lines) == 2 })
	before := svc.Snapshot().Assistant
	if err := svc.TakeOver(t.Context()); err != nil {
		t.Fatal(err)
	}
	select {
	case lines := <-done:
		if !reflect.DeepEqual(lines, before.Lines) {
			t.Fatal("script continued after takeover")
		}
	case <-time.After(time.Second):
		t.Fatal("script did not stop on takeover")
	}
	snap := svc.Snapshot()
	if snap.Assistant.Active || len(snap.Calls) != 1 || snap.Calls[0].AnsweredAt.IsZero() {
		t.Fatal("call dropped on takeover")
	}
	rec, err := st.GetCall(t.Context(), before.RecordID)
	if err != nil || rec.Status != "active" || rec.Summary != "" || rec.Transcript != "" {
		t.Fatalf("takeover record: %+v, %v", rec, err)
	}
	if err := svc.Hangup(t.Context()); err != nil {
		t.Fatal(err)
	}
}
