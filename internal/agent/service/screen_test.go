package service

import (
	"context"
	"io"
	"log/slog"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/f0rmatting/haobot/internal/agent/modem"
	"github.com/f0rmatting/haobot/internal/agent/simmodem"
	"github.com/f0rmatting/haobot/internal/agent/store"
	"github.com/f0rmatting/haobot/internal/agent/transport"
)

type waitingAssistant struct{ delay time.Duration }

func (a waitingAssistant) AnswerAfter(context.Context, string, string, AssistantRates) (time.Duration, bool) {
	return a.delay, true
}
func (waitingAssistant) Ready(string) (bool, error)                 { return true, nil }
func (waitingAssistant) Handle(_ context.Context, c *AssistantCall) { <-c.Done() }

func screenedService(t *testing.T, opts Options) (*Service, *store.Store, *simmodem.Device) {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "calls.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	h := simmodem.NewHub(1)
	port, err := h.Open("sim0")
	if err != nil {
		t.Fatal(err)
	}
	opts.Transport = transport.Config{Kind: transport.KindSim, Device: "sim0"}
	opts.Storage, opts.PollInterval = "ME", time.Hour
	opts.OpenAudio = func() (io.ReadWriteCloser, error) { return h.OpenAudio("sim0") }
	svc := New(opts, st, slog.New(slog.DiscardHandler))
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { defer close(done); svc.serve(ctx, port) }()
	t.Cleanup(func() { cancel(); <-done })
	waitFor(t, "sim ready", func() bool { return svc.Snapshot().SMSReady })
	return svc, st, h.Device("sim0")
}

func TestScreenRejects(t *testing.T) {
	var ringing, screens atomic.Int32
	svc, st, dev := screenedService(t, Options{Assistant: waitingAssistant{time.Hour}, Screen: func(_ context.Context, id, n string) bool {
		if id != "" && n == "13900000002" {
			screens.Add(1)
			return true
		}
		return false
	}, OnCall: func(e CallEvent) {
		if e.Kind == CallEventRinging {
			ringing.Add(1)
		}
	}})
	if err := dev.IncomingCall("13900000002"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "call rejected", func() bool {
		recs, _, err := st.ListCalls(t.Context(), "", "", 1, 0)
		return err == nil && len(recs) == 1 && recs[0].Status == "rejected" && recs[0].HandledBy == "rule"
	})
	if screens.Load() != 1 || ringing.Load() != 0 || !svc.Snapshot().Assistant.AnswerAt.IsZero() {
		t.Fatal("rule did not reject silently")
	}
	events, total, err := st.ListEvents(t.Context(), store.EventFilter{Query: "按规则挂断：13900000002"}, 10, 0)
	if err != nil || total != 1 || events[0].Level != "info" {
		t.Fatal("missing rule rejection in local history")
	}
}

func TestAssistantEvent(t *testing.T) {
	var count atomic.Int32
	svc, _, dev := screenedService(t, Options{Assistant: waitingAssistant{}, OnCall: func(e CallEvent) {
		if e.Kind == CallEventAssistant {
			if e.Record.HandledBy != store.HandledByAssistant || e.Record.Status != store.CallActive || e.Record.AnsweredAt.IsZero() {
				t.Error("assistant event preceded the answered call record")
			}
			count.Add(1)
		}
	}})
	if err := dev.IncomingCall("13900000002"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "answered", func() bool { return count.Load() > 0 })
	if err := svc.Hangup(t.Context()); err != nil {
		t.Fatal(err)
	}
	if count.Load() != 1 {
		t.Fatalf("assistant events: %d", count.Load())
	}
}

func TestDeclineWithoutAssistantSendsNoATA(t *testing.T) {
	svc, _, fake, _ := healthService(t, Options{})
	fake.ring(modem.Call{ID: 3, Incoming: true, State: modem.CallIncoming, Number: "13900000002"})
	waitFor(t, "ringing", func() bool { return len(svc.Snapshot().Calls) == 1 })
	if _, err := svc.Decline(t.Context(), false); err != nil {
		t.Fatal(err)
	}
	if fake.saw("ATA") || !fake.saw("AT+CHUP") {
		t.Fatal("decline must send only hangup")
	}
}

func TestDeclineFallsBackAfterFailedATA(t *testing.T) {
	svc, st, fake, _ := healthService(t, Options{Assistant: &fakeAssistant{delay: time.Hour}})
	fake.set(func(f *healthModem) { f.failATA = true })
	fake.ring(modem.Call{ID: 3, Incoming: true, State: modem.CallIncoming, Number: "13900000002"})
	waitFor(t, "ringing", func() bool { return len(svc.Snapshot().Calls) == 1 })
	id := svc.Snapshot().Calls[0].RecordID
	got, err := svc.Decline(t.Context(), true)
	if err != nil || got != "rejected" || !fake.saw("ATA") || !fake.saw("AT+CHUP") {
		t.Fatalf("fallback = %q, %v", got, err)
	}
	rec, err := st.GetCall(t.Context(), id)
	if err != nil || rec.Status != store.CallRejected || !rec.AnsweredAt.IsZero() {
		t.Fatalf("fallback record = %+v, %v", rec, err)
	}
}
