package service

import (
	"bytes"
	"context"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/f0rmatting/haobot/internal/agent/modem"
	"github.com/f0rmatting/haobot/internal/agent/pcm"
)

func TestRecoveryHangup(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, f := voiceReadyService(t, Options{VoiceRecovery: 12 * time.Second})
		dialWithAudio(t, s, "10010")
		hangupAndWait(t, s)
		done := make(chan error, 1)
		go func() { done <- s.Dial(t.Context(), "10086") }()
		synctest.Wait()
		if err := s.Hangup(t.Context()); err != nil {
			t.Fatal(err)
		}
		time.Sleep(13 * time.Second)
		if <-done == nil {
			t.Error("cancelled dial succeeded")
		}
		wantCommandCount(t, f, "ATD10086;", 0)
	})
}

func TestCallerIDResolution(t *testing.T) {
	for _, late := range []bool{false, true} {
		synctest.Test(t, func(t *testing.T) {
			var count atomic.Int32
			s, f := voiceReadyService(t, Options{Screen: func(_ context.Context, _, n string) bool { count.Add(1); return n == "" || n == "10086" }})
			f.ring(modem.Call{ID: 3, State: modem.CallIncoming, Incoming: true})
			synctest.Wait()
			if count.Load() != 0 || f.saw("AT+CHUP") {
				t.Error("unresolved caller treated as hidden")
			}
			if late {
				f.ring(modem.Call{ID: 3, State: modem.CallIncoming, Incoming: true, Number: "10086"})
			}
			time.Sleep(4 * time.Second)
			if count.Load() != 1 {
				t.Errorf("screened %d times", count.Load())
			}
			wantCommandCount(t, f, "AT+CHUP", 1)
			rows, n, err := s.store.ListCalls(t.Context(), "", "", 10, 0)
			if err != nil || n != 1 || rows[0].HandledBy != "rule" || late && (rows[0].Number != "10086" || rows[0].Peer != "10086") {
				t.Error("wrong history after caller identification")
			}
		})
	}
}

func TestQueuedAssistantHangup(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, f := voiceReadyService(t, Options{Assistant: waitingAssistant{}})
		f.ring(modem.Call{ID: 3, State: modem.CallIncoming, Incoming: true, Number: "10086"})
		synctest.Wait()
		s.audioMu.Lock()
		ai := s.ai
		s.audioMu.Unlock()
		if ai == nil {
			t.Fatal("no assistant")
		}
		hold := make(chan struct{})
		go s.Do(t.Context(), func(context.Context, *modem.Modem) error { <-hold; return nil })
		synctest.Wait()
		hang := make(chan error, 1)
		take := make(chan error, 1)
		go func() { hang <- ai.Hangup(t.Context()) }()
		synctest.Wait()
		go func() { take <- s.TakeOver(t.Context()) }()
		synctest.Wait()
		close(hold)
		<-hang
		if err := <-take; err == nil && f.saw("AT+CHUP") {
			t.Fatal("both takeover and assistant hangup won")
		}
		if err := s.TakeOver(t.Context()); err == nil {
			t.Fatal("second takeover succeeded")
		}
	})
}

func TestPickupPending(t *testing.T) {
	for _, drop := range []bool{false, true} {
		synctest.Test(t, func(t *testing.T) {
			var events atomic.Int32
			s, f := voiceReadyService(t, Options{Assistant: waitingAssistant{}, OnCall: func(e CallEvent) {
				if e.Kind == CallEventAssistant {
					events.Add(1)
				}
			}})
			f.set(func(f *healthModem) { f.lagATA = true; f.dropATA = drop })
			f.ring(modem.Call{ID: 3, Incoming: true, State: modem.CallIncoming, Number: "10086"})
			synctest.Wait()
			if events.Load() != 0 {
				t.Error("premature assistant event")
			}
			if err := s.Answer(t.Context()); err == nil {
				t.Error("duplicate pickup")
			}
			wantCommandCount(t, f, "ATA", 1)
			if !drop {
				f.set(func(f *healthModem) { f.calls[0].State = modem.CallActive })
				time.Sleep(2 * time.Second)
				if events.Load() != 1 {
					t.Fatalf("assistant events %d", events.Load())
				}
			}
		})
	}
}

func TestMediaEndBoundary(t *testing.T) {
	s, _, dev := screenedService(t, Options{Assistant: waitingAssistant{}})
	if err := dev.IncomingCall("10010"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "AI", func() bool { return s.Snapshot().Assistant.Active })
	a := s.AttachAudio()
	defer a.Close()
	b := s.AttachAudio()
	defer b.Close()
	s.audioMu.Lock()
	speaker := s.speaker
	s.audioMu.Unlock()
	if speaker != nil {
		t.Error("listener was granted speaker while AI active")
	}
	if err := s.Hangup(t.Context()); err != nil {
		t.Fatal(err)
	}
	if s.Snapshot().Audio.Listeners != 0 {
		t.Error("audio survived hangup")
	}
}

func TestBoundMediaAndWinner(t *testing.T) {
	for _, phoneFirst := range []bool{true, false} {
		s, _, dev := screenedService(t, Options{Assistant: waitingAssistant{}})
		if err := dev.IncomingCall("101"); err != nil {
			t.Fatal(err)
		}
		waitFor(t, "assistant", func() bool { return s.Snapshot().Assistant.Active })
		gen := s.Snapshot().Calls[0].Generation
		phone := CallTarget{Generation: gen, Phone: 1, State: "assistant"}
		web := CallTarget{Generation: gen, Stream: "tab", State: "assistant"}
		attach := func(a CallTarget) *AudioStream {
			v, err := s.AttachCallAudio(a, pcm.Narrow)
			if err != nil {
				t.Fatal(err)
			}
			return v
		}
		var a, b *AudioStream
		if phoneFirst {
			a = attach(phone)
			b = attach(web)
		} else {
			b = attach(web)
			a = attach(phone)
		}
		if err := s.TakeOver(WithCallTarget(t.Context(), phone)); err != nil {
			t.Fatal(err)
		}
		if err := s.TakeOver(WithCallTarget(t.Context(), web)); err == nil {
			t.Fatal("second takeover")
		}
		s.audioMu.Lock()
		winner := s.speaker
		s.audioMu.Unlock()
		if winner != a {
			t.Fatal("wrong microphone")
		}
		// The simulator echoes exactly the winning microphone's PCM.
		mine := bytes.Repeat([]byte{0x18, 0x34}, audioFrame/2)
		lost := bytes.Repeat([]byte{0x35, 0x22}, audioFrame/2)
		until := time.After(4 * time.Second)
	heard:
		for {
			b.Write(lost)
			a.Write(mine)
			select {
			case frame := <-a.Frames():
				if bytes.Equal(frame, lost) {
					t.Fatal("browser reached modem after phone takeover")
				}
				if bytes.Equal(frame, mine) {
					break heard
				}
			case <-until:
				t.Fatal("winning microphone not echoed")
			}
		}
		b.Close()
		s.RevokePhone(1)
		select {
		case <-a.Done():
		default:
			t.Fatal("revoked stream alive")
		}
		if _, err := s.AttachCallAudio(phone, pcm.Narrow); err == nil {
			t.Fatal("revoked phone reconnected")
		}
		if err := s.Hangup(t.Context()); err != nil {
			t.Fatal(err)
		}
		if err := dev.IncomingCall("102"); err != nil {
			t.Fatal(err)
		}
		waitFor(t, "second call", func() bool { return len(s.Snapshot().Calls) == 1 })
		phone.Phone = 2
		if _, err := s.AttachCallAudio(phone, pcm.Narrow); err == nil {
			t.Fatal("old generation attached")
		}
	}
}

func TestBoundDialCancellation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, f := voiceReadyService(t, Options{VoiceRecovery: 12 * time.Second})
		dialWithAudio(t, s, "10010")
		hangupAndWait(t, s)
		ctx := WithCallTarget(t.Context(), CallTarget{Phone: 1, Operation: "op", State: "owned"})
		done := make(chan error, 1)
		go func() { done <- s.Dial(ctx, "10086") }()
		synctest.Wait()
		if err := s.Hangup(ctx); err != nil {
			t.Fatal(err)
		}
		time.Sleep(time.Second * 13)
		if <-done == nil {
			t.Fatal("cancelled dial succeeded")
		}
		if err := s.Dial(ctx, "10086"); err == nil {
			t.Fatal("operation replay")
		}
		wantCommandCount(t, f, "ATD10086;", 0)
	})
}

func TestSameSlotReplacement(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, f := voiceReadyService(t, Options{})
		f.ring(modem.Call{ID: 3, Incoming: true, State: modem.CallIncoming, Number: "101"})
		synctest.Wait()
		first := s.Snapshot().Calls[0]
		f.set(func(f *healthModem) { f.calls[0].Number = "102" })
		ctx := WithCallTarget(t.Context(), CallTarget{Phone: 1, Generation: first.Generation, State: "ringing"})
		if err := s.Answer(ctx); err == nil {
			t.Error("answered replacement in same slot")
		}
		wantCommandCount(t, f, "ATA", 0)
	})
}

func TestOperationSurvivesLostDialReply(t *testing.T) {
	s, f := voiceReadyService(t, Options{})
	a := CallTarget{Phone: 2, Operation: "unique", State: "owned"}
	ctx := WithCallTarget(t.Context(), a)
	if err := s.Dial(ctx, "10086"); err != nil {
		t.Fatal(err)
	}
	if calls := s.Snapshot().Calls; len(calls) != 1 || calls[0].Operation != "unique" {
		t.Fatal("no correlated leg")
	}
	if status, err := s.DialStatus(ctx); err != nil || status != "placed" {
		t.Fatal("missing dial status")
	}
	if err := s.Hangup(WithCallTarget(t.Context(), CallTarget{Phone: 1, Operation: "unique", State: "owned"})); err == nil {
		t.Fatal("stale end won")
	}
	if err := s.Hangup(ctx); err != nil {
		t.Fatal(err)
	}
	if status, err := s.DialStatus(ctx); err != nil || status != "ended" {
		t.Fatal("missing terminal status")
	}
	if err := s.Dial(ctx, "10086"); err == nil {
		t.Fatal("replayed dial")
	}
	wantCommandCount(t, f, "ATD10086;", 1)
}

func TestListenerReplacementAndBrowserWinner(t *testing.T) {
	s, _, d := screenedService(t, Options{Assistant: waitingAssistant{}})
	if err := d.IncomingCall("101"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "AI active", func() bool { return s.Snapshot().Assistant.Active })
	g := s.Snapshot().Calls[0].Generation
	phone := CallTarget{Generation: g, Phone: 1, Stream: "session", State: "assistant"}
	tab := CallTarget{Generation: g, Stream: "tab", State: "assistant"}
	a, err := s.AttachCallAudio(phone, pcm.Narrow)
	if err != nil {
		t.Fatal(err)
	}
	b, err := s.AttachCallAudio(tab, pcm.Narrow)
	if err != nil {
		t.Fatal(err)
	}
	c, err := s.AttachCallAudio(phone, pcm.Narrow)
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-a.Done():
	default:
		t.Error("old socket remained attached after reconnect")
	}
	if err := s.TakeOver(WithCallTarget(t.Context(), tab)); err != nil {
		t.Fatal(err)
	}
	s.audioMu.Lock()
	speaker := s.speaker
	s.audioMu.Unlock()
	if speaker != b {
		t.Fatal("browser did not win")
	}
	select {
	case <-c.Done():
	default:
		t.Error("loser still attached")
	}
	if err := s.Hangup(t.Context()); err != nil {
		t.Fatal(err)
	}
	select {
	case <-b.Done():
	default:
		t.Error("browser stream survived hangup")
	}
}

func TestAcknowledgedPickupIsNotRinging(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, f := voiceReadyService(t, Options{})
		f.set(func(f *healthModem) { f.lagATA = true })
		f.ring(modem.Call{ID: 3, State: modem.CallIncoming, Incoming: true, Number: "10086"})
		synctest.Wait()
		if err := s.Answer(t.Context()); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		if !s.Snapshot().Calls[0].PickingUp {
			t.Error("acknowledged pickup still displayed as ringing")
		}
		if err := s.Answer(t.Context()); err == nil {
			t.Fatal("answered twice")
		}
		wantCommandCount(t, f, "ATA", 1)
	})
}
