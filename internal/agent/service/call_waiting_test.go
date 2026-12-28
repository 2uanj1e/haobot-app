package service

import (
	"context"
	"crypto/rand"
	"errors"
	"io"
	"net"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/f0rmatting/haobot/internal/agent/modem"
	"github.com/f0rmatting/haobot/internal/agent/pcm"
)

// holdLine is a fakeLine that can hold calls. fail is what answering and
// holding return, slow how long they take.
type holdLine struct {
	*fakeLine
	fail error
	slow time.Duration
}

func (l *holdLine) wait(ctx context.Context) error {
	select {
	case <-time.After(l.slow):
		return l.fail
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (l *holdLine) AnswerCall(ctx context.Context, id int, holdOthers bool) error {
	if err := l.wait(ctx); err != nil {
		return err
	}
	l.record("answer waiting", func(f *fakeLine) {
		if !holdOthers {
			f.calls = slices.DeleteFunc(f.calls, func(c modem.Call) bool { return c.ID != id })
		}
		for i := range f.calls {
			f.calls[i].State = modem.CallHeld
			if f.calls[i].ID == id {
				f.calls[i].State = modem.CallActive
			}
		}
	})
	return nil
}

func (l *holdLine) HangupCall(_ context.Context, id int) error {
	l.record("hangup one", func(f *fakeLine) {
		f.calls = slices.DeleteFunc(f.calls, func(c modem.Call) bool { return c.ID == id })
	})
	return nil
}

func (l *holdLine) HoldCall(ctx context.Context, id int, held bool) error {
	if err := l.wait(ctx); err != nil {
		return err
	}
	l.record("hold", func(f *fakeLine) {
		for i := range f.calls {
			if f.calls[i].ID == id {
				f.calls[i].State = modem.CallActive
				if held {
					f.calls[i].State = modem.CallHeld
				}
			}
		}
	})
	return nil
}

// OpenAudio gives a new port each time, as a call that was on hold gets.
func (l *holdLine) OpenAudio() (io.ReadWriteCloser, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if !slices.ContainsFunc(l.calls, func(c modem.Call) bool { return c.State == modem.CallActive }) {
		return nil, errors.New("no call audio yet")
	}
	port, peer := net.Pipe()
	go io.Copy(io.Discard, peer)
	return port, nil
}

func (l *holdLine) options(o Options) Options {
	o.HostVoice = func(context.Context, HostVoiceEnv) (HostVoice, error) { return l, nil }
	o.VoiceChoice = hostChosen
	return o
}

// testHoldLine is a holdLine or something built on one.
type testHoldLine interface {
	HostVoice
	set(func(*fakeLine))
}

// assistantThenWaiting has the assistant on call 1 and call 2 waiting.
func assistantThenWaiting(t *testing.T, line testHoldLine, o Options) (s *Service, first, waiting CallTarget) {
	t.Helper()
	o.Assistant = waitingAssistant{}
	o.HostVoice = func(context.Context, HostVoiceEnv) (HostVoice, error) { return line, nil }
	o.VoiceChoice = hostChosen
	s, _ = voiceReadyService(t, o)
	line.set(func(f *fakeLine) {
		f.calls = []modem.Call{{ID: 1, Incoming: true, State: modem.CallIncoming, Number: "13900000002"}}
	})
	synctest.Wait()
	if !s.Snapshot().Assistant.Active {
		if _, err := s.Decline(t.Context(), true); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
	}
	if !s.Snapshot().Assistant.Active {
		t.Fatal("no assistant")
	}
	line.set(func(f *fakeLine) {
		f.calls = append(f.calls, modem.Call{ID: 2, Incoming: true, State: modem.CallWaiting, Number: "13900000003"})
	})
	synctest.Wait()
	calls := s.Snapshot().Calls
	if len(calls) != 2 {
		t.Fatalf("got %d calls", len(calls))
	}
	return s, CallTarget{Phone: 42, Stream: "stream", State: "assistant", Generation: calls[0].Generation},
		CallTarget{Phone: 42, Stream: "stream", State: "ringing", Generation: calls[1].Generation}
}

func TestAnswerWaitingOverAssistant(t *testing.T) {
	for _, hold := range []bool{true, false} {
		synctest.Test(t, func(t *testing.T) {
			var mu sync.Mutex
			var asked []bool
			line := &holdLine{fakeLine: newFakeLine()}
			s, first, waiting := assistantThenWaiting(t, line, Options{RecordingDir: t.TempDir(),
				KeepRecording: func(_ context.Context, _ string, byAI bool) bool {
					mu.Lock()
					defer mu.Unlock()
					asked = append(asked, byAI)
					return false
				}})
			if err := s.AnswerCall(WithCallTarget(t.Context(), waiting), hold); err != nil {
				t.Fatal(err)
			}
			synctest.Wait()
			if a := s.Snapshot().Assistant; a.Active {
				t.Errorf("hold=%v: the assistant still shows as on call %d", hold, a.RecordID)
			}
			if hold {
				first.State = "owned"
				if err := s.Hangup(WithCallTarget(t.Context(), first)); err != nil {
					t.Error("the owner cannot end the call on hold:", err)
				}
			}
			synctest.Wait()
			mu.Lock()
			defer mu.Unlock()
			if !slices.Equal(asked, []bool{true}) {
				t.Errorf("hold=%v: recording of the assistant's call judged as %v", hold, asked)
			}
		})
	}
}

func TestFailedAnswerKeepsAssistant(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		line := &holdLine{fakeLine: newFakeLine(), fail: errors.New("refused")}
		s, first, waiting := assistantThenWaiting(t, line, Options{})
		if err := s.AnswerCall(WithCallTarget(t.Context(), waiting), true); err == nil {
			t.Fatal("answered")
		}
		synctest.Wait()
		if !s.Snapshot().Assistant.Active {
			t.Error("nobody talks to the first caller now")
		}
		if err := s.TakeOver(WithCallTarget(t.Context(), first)); err != nil {
			t.Error("takeover:", err)
		}
		if n := len(s.Snapshot().Calls); n != 2 {
			t.Errorf("%d calls right after takeover, the waiting one is gone", n)
		}
	})
}

// lateLine does not get the second call answered within the service's limit. It
// has the first on hold from the beginning, or agreed too late, and takes it
// back in the end, as ims.UA does.
type lateLine struct {
	*holdLine
	agreed time.Duration // the hold, after the limit
}

func (l *lateLine) AnswerCall(ctx context.Context, _ int, _ bool) error {
	first := func(s modem.CallState) func() {
		return func() { l.set(func(f *fakeLine) { f.calls[0].State = s }) }
	}
	if l.agreed == 0 {
		first(modem.CallHeld)()
	}
	<-ctx.Done()
	if l.agreed > 0 {
		time.AfterFunc(l.agreed, first(modem.CallHeld))
	}
	time.AfterFunc(l.agreed+5*time.Second, first(modem.CallActive))
	return ctx.Err()
}

// The answer failed, but the hold for it ended the assistant: the first call is
// then that phone's, which can hear, speak and hang up.
func TestAssistantCallPutOnHoldGoesToWhoAnswered(t *testing.T) {
	for _, agreed := range []time.Duration{0, 2 * time.Second} {
		synctest.Test(t, func(t *testing.T) {
			var mu sync.Mutex
			var asked []bool
			line := &lateLine{&holdLine{fakeLine: newFakeLine()}, agreed}
			s, first, waiting := assistantThenWaiting(t, line, Options{RecordingDir: t.TempDir(),
				KeepRecording: func(_ context.Context, _ string, byAI bool) bool {
					mu.Lock()
					defer mu.Unlock()
					asked = append(asked, byAI)
					return false
				}})
			if err := s.AnswerCall(WithCallTarget(t.Context(), waiting), true); err == nil {
				t.Fatal("answered")
			}
			time.Sleep(10 * time.Second)
			snap := s.Snapshot()
			if snap.Assistant.Active || snap.Calls[0].State != modem.CallActive || snap.Calls[0].Owner.Phone != 42 {
				t.Errorf("hold after %v: assistant %v, call %+v", agreed, snap.Assistant.Active, snap.Calls[0])
			}
			// That phone asks whether the call is its own, by an operation it never used.
			for owner, want := range map[CallTarget]string{
				{Phone: 42, Stream: "stream"}: "placed", {Phone: 42, Stream: "another"}: "ended", {Phone: 43, Stream: "stream"}: "ended",
			} {
				owner.Generation, owner.Operation = first.Generation, rand.Text()
				if state, err := s.DialStatus(WithCallTarget(t.Context(), owner)); err != nil || state != want {
					t.Errorf("hold after %v: phone %d, %s: the call is %q, %v; want %q", agreed, owner.Phone, owner.Stream, state, err, want)
				}
			}
			first.State = "owned"
			l, err := s.AttachCallAudio(first, pcm.Wide)
			if err != nil {
				t.Fatalf("hold after %v: no sound: %v", agreed, err)
			}
			defer l.Close()
			if err := s.Hangup(WithCallTarget(t.Context(), first)); err != nil {
				t.Errorf("hold after %v: hangup: %v", agreed, err)
			}
			synctest.Wait()
			mu.Lock()
			defer mu.Unlock()
			if !slices.Equal(asked, []bool{true}) {
				t.Errorf("hold after %v: recording of the assistant's call judged as %v", agreed, asked)
			}
		})
	}
}

// leavingAssistant is done with a call while it is still up.
type leavingAssistant struct{ waitingAssistant }

func (leavingAssistant) Handle(_ context.Context, c *AssistantCall) {
	select {
	case <-c.Done():
	case <-time.After(10 * time.Second):
	}
}

// Whatever ends the assistant, the call goes on and somebody can have it.
func TestCallOutlivesItsAssistant(t *testing.T) {
	for how, end := range map[string]func(*testing.T, *Service, *holdLine){
		"it leaves": func(*testing.T, *Service, *holdLine) {},
		// It has nothing to do with the phone that was too late for another call.
		"it leaves after a failed answer": func(t *testing.T, s *Service, line *holdLine) {
			line.fail = errors.New("the caller is gone")
			line.set(func(f *fakeLine) {
				f.calls = append(f.calls, modem.Call{ID: 2, Incoming: true, State: modem.CallWaiting, Number: "13900000003"})
			})
			synctest.Wait()
			a := CallTarget{Phone: 42, Stream: "stream", State: "ringing", Generation: s.Snapshot().Calls[1].Generation}
			if err := s.AnswerCall(WithCallTarget(t.Context(), a), true); err == nil {
				t.Fatal("answered")
			}
			line.set(func(f *fakeLine) { f.calls = f.calls[:1] })
		},
		"hold": func(t *testing.T, s *Service, _ *holdLine) {
			for _, held := range []bool{true, false} {
				if err := s.Hold(t.Context(), held); err != nil {
					t.Fatal(err)
				}
			}
		},
	} {
		synctest.Test(t, func(t *testing.T) {
			line := &holdLine{fakeLine: newFakeLine()}
			s, _ := voiceReadyService(t, line.options(Options{Assistant: leavingAssistant{}}))
			line.set(func(f *fakeLine) {
				f.calls = []modem.Call{{ID: 1, Incoming: true, State: modem.CallIncoming, Number: "13900000002"}}
			})
			time.Sleep(5 * time.Second)
			if !s.Snapshot().Assistant.Active || s.Snapshot().Calls[0].Unowned {
				t.Fatal("no assistant")
			}
			end(t, s, line)
			time.Sleep(15 * time.Second)
			if s.Snapshot().Assistant.Active {
				t.Fatalf("%s: the assistant is still there", how)
			}
			if !s.Snapshot().Calls[0].Unowned {
				t.Errorf("%s: nobody is told that the call has nobody", how)
			}
			web := CallTarget{Stream: "tab", State: "owned", Generation: s.Snapshot().Calls[0].Generation}
			l, err := s.AttachCallAudio(web, pcm.Wide)
			if err != nil {
				t.Fatalf("%s: no sound: %v", how, err)
			}
			defer l.Close()
			if err := s.Hangup(WithCallTarget(t.Context(), web)); err != nil {
				t.Errorf("%s: hangup: %v", how, err)
			}
		})
	}
}

// deafLine has no audio for its calls before opens.
type deafLine struct {
	*holdLine
	opens time.Time
}

func (l *deafLine) OpenAudio() (io.ReadWriteCloser, error) {
	if time.Now().Before(l.opens) {
		return nil, errors.New("the port is gone")
	}
	return l.holdLine.OpenAudio()
}

// The assistant answers and the call's audio does not open. It keeps a call that
// only starts slowly; one it can never talk on, the owner hears of and can have.
func TestAssistantCallWithoutAudio(t *testing.T) {
	for _, tc := range []struct {
		name         string
		opens, lasts time.Duration
		assistant    bool // gets the call
	}{
		{"slow", 11 * time.Second, time.Hour, true},
		{"never", time.Hour, time.Hour, false},
		{"until the caller hangs up", time.Hour, 5 * time.Second, false},
		{"until the owner answers another", time.Hour, 5 * time.Second, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var mu sync.Mutex
				var told []string
				line := &deafLine{&holdLine{fakeLine: newFakeLine()}, time.Now().Add(tc.opens)}
				s, _ := voiceReadyService(t, Options{Assistant: waitingAssistant{}, VoiceChoice: hostChosen,
					HostVoice: func(context.Context, HostVoiceEnv) (HostVoice, error) { return line, nil },
					OnCall: func(e CallEvent) {
						mu.Lock()
						defer mu.Unlock()
						if e.Kind == CallEventNote {
							told = append(told, e.Record.Summary)
						}
					}})
				line.set(func(f *fakeLine) {
					f.calls = []modem.Call{{ID: 1, Incoming: true, State: modem.CallIncoming, Number: "13900000002"}}
				})
				time.Sleep(min(tc.lasts, 10*time.Second))
				synctest.Wait()
				if c := s.Snapshot().Calls; len(c) != 1 || c[0].State != modem.CallActive || s.Snapshot().Assistant.Active {
					t.Fatalf("calls %+v, assistant %v", c, s.Snapshot().Assistant.Active)
				}
				web := CallTarget{Stream: "tab", State: "owned", Generation: s.Snapshot().Calls[0].Generation}
				if err := s.Hangup(WithCallTarget(t.Context(), web)); err == nil {
					t.Fatal("no longer the assistant's")
				}
				if tc.name == "until the owner answers another" {
					line.set(func(f *fakeLine) {
						f.calls = append(f.calls, modem.Call{ID: 2, Incoming: true, State: modem.CallWaiting, Number: "13900000003"})
					})
					synctest.Wait()
					a := CallTarget{Phone: 42, Stream: "stream", State: "ringing", Generation: s.Snapshot().Calls[1].Generation}
					if err := s.AnswerCall(WithCallTarget(t.Context(), a), true); err != nil {
						t.Fatal(err)
					}
				} else if tc.lasts < time.Hour {
					line.set(func(f *fakeLine) { f.calls = nil })
				}
				time.Sleep(10 * time.Second)
				if got := s.Snapshot().Assistant.Active; got != tc.assistant {
					t.Errorf("assistant %v, want %v", got, tc.assistant)
				}
				if tc.name == "never" {
					l, err := s.AttachCallAudio(web, pcm.Wide)
					if err != nil {
						t.Fatal("the owner cannot have it:", err)
					}
					defer l.Close()
					if err := s.Hangup(WithCallTarget(t.Context(), web)); err != nil {
						t.Error("hangup:", err)
					}
				}
				synctest.Wait()
				mu.Lock()
				defer mu.Unlock()
				if tc.assistant != (len(told) == 0) || len(told) > 1 || len(told) == 1 && !strings.Contains(told[0], "the port is gone") {
					t.Errorf("the owner was told %q", told)
				}
			})
		})
	}
}

// Without its audio port a module is often about to go itself.
func TestUnheardCallEndsWithTheModule(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		told := make(chan string, 10)
		s, _, fake, done := healthService(t, Options{Assistant: waitingAssistant{},
			OpenAudio: func() (io.ReadWriteCloser, error) { return nil, errors.New("the port is gone") },
			OnCall: func(e CallEvent) {
				if e.Kind == CallEventNote {
					told <- e.Record.Summary
				}
			}})
		fake.ring(modem.Call{ID: 1, Incoming: true, State: modem.CallIncoming, Number: "13900000002"})
		time.Sleep(5 * time.Second)
		if c := s.Snapshot().Calls; len(c) != 1 || c[0].State != modem.CallActive || len(told) != 0 {
			t.Fatalf("calls %+v, told %d", c, len(told))
		}
		fake.device.Close()
		<-done
		synctest.Wait()
		if len(told) != 1 || !strings.Contains(<-told, "the port is gone") {
			t.Error("the owner was not told once, with the reason")
		}
	})
}

// A phone that changes networks loses its request, not the hold.
func TestHoldGoesOnWithoutItsCaller(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		line := &holdLine{fakeLine: newFakeLine(), slow: time.Second}
		s, _ := voiceReadyService(t, line.options(Options{}))
		a, _ := dialOwner(t, s, false)
		line.set(func(f *fakeLine) { f.calls[0].State = modem.CallActive })
		synctest.Wait()
		ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
		defer cancel()
		if err := s.Hold(WithCallTarget(ctx, a), true); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatal(err)
		}
		time.Sleep(2 * time.Second)
		if c := s.Snapshot().Calls; len(c) != 1 || c[0].State != modem.CallHeld {
			t.Errorf("calls %+v", c)
		}
		// A network that never answers must not stop everything else for long.
		line.slow = time.Hour
		began := time.Now()
		if err := s.Hold(WithCallTarget(t.Context(), a), false); err == nil || errors.Is(err, context.DeadlineExceeded) {
			t.Error("error for the owner:", err)
		}
		if d := time.Since(began); d > 15*time.Second {
			t.Errorf("held everything up for %v", d)
		}
	})
}

func TestWaitingCallLeavesTheDialledOneItsSound(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		line := &holdLine{fakeLine: newFakeLine()}
		s, _ := voiceReadyService(t, line.options(Options{}))
		a, l := dialOwner(t, s, false)
		line.set(func(f *fakeLine) {
			f.calls = append(f.calls, modem.Call{ID: 2, Incoming: true, State: modem.CallWaiting, Number: "13900000003"})
		})
		time.Sleep(2 * time.Second)
		select {
		case <-l.Done():
			t.Fatal("the sound of the ringing call was cut")
		default:
		}
		if _, err := s.AttachCallAudio(a, pcm.Wide); err != nil {
			t.Error("attach again:", err)
		}
		line.set(func(f *fakeLine) { f.calls[0].State = modem.CallActive })
		synctest.Wait()
		if n := s.Snapshot().Audio.Listeners; n != 1 {
			t.Errorf("%d listeners once answered", n)
		}
	})
}

// refusingLine accepts a dial and has no call by the first look.
type refusingLine struct{ *fakeLine }

func (refusingLine) Dial(context.Context, string) error { return nil }

func TestDialRefusedAtOnceFreesTheLine(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		line := refusingLine{newFakeLine()}
		s, _ := voiceReadyService(t, Options{HostVoice: func(context.Context, HostVoiceEnv) (HostVoice, error) { return line, nil }, VoiceChoice: hostChosen})
		a := CallTarget{Phone: 42, Operation: "one", Stream: "stream", State: "dial"}
		if err := s.Dial(WithCallTarget(t.Context(), a), "12368"); err != nil {
			t.Fatal(err)
		}
		time.Sleep(10 * time.Second)
		if state, err := s.DialStatus(WithCallTarget(t.Context(), a)); err != nil || state != "ended" {
			t.Errorf("dial status %q, %v", state, err)
		}
		a.Operation = "two"
		if err := s.Dial(WithCallTarget(t.Context(), a), "12345"); err != nil {
			t.Error("the next dial:", err)
		}
	})
}

func TestHeldCallIsRecordedWhenTheModuleGoes(t *testing.T) {
	var mu sync.Mutex
	asked := 0
	line := &holdLine{fakeLine: newFakeLine()}
	s, _, cancel, done := hostServiceWith(t, line.options(Options{RecordingDir: t.TempDir(),
		KeepRecording: func(context.Context, string, bool) bool {
			mu.Lock()
			defer mu.Unlock()
			asked++
			return false
		}}))
	a, _ := dialOwner(t, s, false)
	line.set(func(f *fakeLine) { f.calls[0].State = modem.CallActive })
	waitFor(t, "active", func() bool { return s.Snapshot().Audio.Active })
	if err := s.Hold(WithCallTarget(t.Context(), a), true); err != nil {
		t.Fatal(err)
	}
	cancel()
	<-done
	waitFor(t, "the recording of the held call", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return asked == 1
	})
}

// The reply to an answer got lost, so the phone asks again.
func TestAnswerAskedTwice(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		line := newFakeLine()
		s, _ := voiceReadyService(t, Options{HostVoice: func(context.Context, HostVoiceEnv) (HostVoice, error) { return line, nil }, VoiceChoice: hostChosen})
		line.set(func(f *fakeLine) {
			f.calls = []modem.Call{{ID: 1, Incoming: true, State: modem.CallIncoming, Number: "13900000002"}}
		})
		synctest.Wait()
		a := CallTarget{Phone: 42, Stream: "stream", State: "ringing", Generation: s.Snapshot().Calls[0].Generation}
		for range 2 {
			if err := s.Answer(WithCallTarget(t.Context(), a)); err != nil {
				t.Fatal(err)
			}
		}
		other := a
		other.Stream = "another phone"
		if err := s.Answer(WithCallTarget(t.Context(), other)); !errors.Is(err, errNotRinging) {
			t.Error("another phone got the call too:", err)
		}
	})
}
