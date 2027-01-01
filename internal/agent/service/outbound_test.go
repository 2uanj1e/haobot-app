package service

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"strconv"
	"testing"
	"testing/synctest"
	"time"

	"github.com/f0rmatting/haobot/internal/agent/modem"
	"github.com/f0rmatting/haobot/internal/agent/pcm"
)

func dialOwner(t *testing.T, s *Service, repeat bool) (CallTarget, *AudioStream) {
	t.Helper()
	a := CallTarget{Phone: 42, Operation: "test", Stream: "stream", State: "dial"}
	start := s.Dial
	if repeat {
		start = s.Redial
	}
	if err := start(WithCallTarget(t.Context(), a), "12368"); err != nil {
		t.Fatal(err)
	}
	calls := s.Snapshot().Calls
	if len(calls) != 1 {
		t.Fatalf("got %d calls", len(calls))
	}
	a.Generation = calls[0].Generation
	a.State = "owned"
	l, err := s.AttachCallAudio(a, pcm.Wide)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(l.Close)
	return a, l
}

func testLine(line *fakeLine) Options {
	return Options{HostVoice: func(context.Context, HostVoiceEnv) (HostVoice, error) { return line, nil }, VoiceChoice: hostChosen}
}

func TestRedialImmediateUntilAnswer(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		line := newFakeLine()
		s, f := voiceReadyService(t, testLine(line))
		a, stream := dialOwner(t, s, true)
		ctx := WithCallTarget(t.Context(), a)
		start := time.Now()
		var last int64
		for attempt := 1; attempt <= 25; attempt++ {
			synctest.Wait()
			calls := s.Snapshot().Calls
			if len(calls) != 1 || calls[0].Generation != a.Generation || calls[0].Operation != a.Operation ||
				calls[0].Redial == nil || calls[0].Redial.Attempt != attempt || calls[0].State != modem.CallAlerting ||
				calls[0].RecordID <= last || calls[0].Number != "12368" {
				t.Fatalf("attempt %d: %+v", attempt, calls)
			}
			last = calls[0].RecordID
			select {
			case <-stream.Done():
				t.Fatal("lost original socket")
			default:
			}
			if attempt < 25 {
				line.set(func(l *fakeLine) { l.calls = nil })
			}
		}
		if time.Since(start) != 0 {
			t.Fatal("extra delay on idle host line")
		}
		if state, err := s.DialStatus(ctx); err != nil || state != "placed" {
			t.Fatal(state, err)
		}
		line.set(func(l *fakeLine) { l.calls[0].State = modem.CallActive })
		synctest.Wait()
		if s.Snapshot().Calls[0].AnsweredAt.IsZero() {
			t.Fatal("answer not tracked")
		}
		line.set(func(l *fakeLine) { l.calls = nil })
		time.Sleep(time.Minute)
		synctest.Wait()
		if len(s.Snapshot().Calls) != 0 {
			t.Fatal("redialed after answer")
		}
		if _, total, err := s.store.ListCalls(t.Context(), "", "", 5, 0); err != nil || total != 25 {
			t.Fatal(total, err)
		}
		if f.saw("ATD") {
			t.Fatal("changed line")
		}
		if err := s.Redial(WithCallTarget(t.Context(), CallTarget{Phone: a.Phone, Operation: a.Operation, Stream: a.Stream}), "12368"); err == nil {
			t.Fatal("replayed operation")
		}
	})
}

func TestRedialStops(t *testing.T) {
	for _, how := range []string{"gap", "outgoing", "disconnected", "incoming", "ordinary", "revoked"} {
		t.Run(how, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s, f := voiceReadyService(t, Options{})
				a, l := dialOwner(t, s, how != "ordinary")
				ctx := WithCallTarget(t.Context(), a)
				if how == "outgoing" {
					if err := s.Hangup(ctx); err != nil {
						t.Fatal(err)
					}
				} else {
					f.set(func(f *healthModem) { f.calls = nil })
					time.Sleep(time.Second)
					synctest.Wait()
					if how != "ordinary" {
						cs := s.Snapshot().Calls
						if len(cs) != 1 || cs[0].Redial.NextAt == nil {
							t.Fatal("lost gap")
						}
						if err := s.Dial(t.Context(), "12345"); !errors.Is(err, ErrCallBusy) {
							t.Fatalf("parallel dial: %v", err)
						}
					}
					switch how {
					case "gap":
						other := a
						other.Stream = "other"
						if err := s.Hangup(WithCallTarget(t.Context(), other)); err == nil {
							t.Fatal("wrong stream stopped redial")
						}
						if err := s.Hangup(ctx); err != nil {
							t.Fatal(err)
						}
					case "disconnected":
						l.Close()
					case "revoked":
						s.RevokePhone(a.Phone)
					case "incoming":
						f.ring(modem.Call{ID: 3, State: modem.CallIncoming, Incoming: true, Number: "12345"})
					}
				}
				time.Sleep(25 * time.Second)
				synctest.Wait()
				wantCommandCount(t, f, "ATD12368;", 1)
				if how == "incoming" {
					if len(s.Snapshot().Calls) != 1 || !s.Snapshot().Calls[0].Incoming || f.saw("AT+CHUP") {
						t.Fatal("incoming call affected")
					}
				} else if len(s.Snapshot().Calls) != 0 {
					t.Fatal("redial still present")
				}
			})
		})
	}
}

func TestRedialShortAndPreempted(t *testing.T) {
	s, f := voiceReadyService(t, Options{})
	a := CallTarget{Operation: "cancelled", Stream: "browser", State: "owned"}
	ctx := WithCallTarget(t.Context(), a)
	if s.Redial(ctx, "110") == nil || s.Redial(ctx, "+9 11") == nil {
		t.Fatal("short number accepted")
	}
	if err := s.Hangup(ctx); err != nil {
		t.Fatal(err)
	}
	if s.Redial(ctx, "12368") == nil || f.saw("ATD") {
		t.Fatal("late dial started")
	}
}

type queueFake struct {
	events  chan QueueEvent
	audio   chan []byte
	stopped chan struct{}
}

func (q *queueFake) QueueReady(context.Context) error { return nil }
func (q *queueFake) ListenQueue(ctx context.Context, rate int, frames <-chan []byte, event func(QueueEvent)) error {
	defer close(q.stopped)
	event(QueueEvent{Kind: "ready"})
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case e := <-q.events:
			if e.Kind == "fail" {
				return io.EOF
			}
			event(e)
		case b := <-frames:
			select {
			case q.audio <- b:
			default:
			}
		}
	}
}

func TestQueueAudioAndTakeover(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		port, remote := net.Pipe()
		defer remote.Close()
		q := &queueFake{make(chan QueueEvent, 1), make(chan []byte, 1), make(chan struct{})}
		s, f := voiceReadyService(t, Options{Queue: q, OpenAudio: func() (io.ReadWriteCloser, error) { return port, nil }})
		a, l := dialOwner(t, s, true)
		ctx := WithCallTarget(t.Context(), a)
		if err := s.SetQueue(ctx, true); err == nil {
			t.Fatal("started before answer")
		}
		f.set(func(f *healthModem) { f.calls[0].State = modem.CallActive })
		other := a
		other.Stream = "other"
		if s.SetQueue(WithCallTarget(t.Context(), other), true) == nil {
			t.Fatal("wrong owner")
		}
		if err := s.SetQueue(ctx, true); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		if s.Snapshot().Calls[0].Queue.State != "waiting" {
			t.Fatal("not listening")
		}
		voice := bytes.Repeat([]byte{10, 70}, audioFrame/2)
		l.Write(voice)
		if _, err := remote.Write(voice); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		if !bytes.Equal(<-q.audio, voice) || !bytes.Equal(<-l.Frames(), make([]byte, audioFrame)) {
			t.Fatal("wrong audio routing")
		}
		if err := s.SendDTMF(ctx, "9"); !errors.Is(err, errQueueBusy) {
			t.Fatal("manual key accepted")
		}
		q.events <- QueueEvent{Kind: "press", Key: "1", ItemID: "A"}
		synctest.Wait()
		q.events <- QueueEvent{Kind: "press", Key: "1", ItemID: "A"}
		synctest.Wait()
		wantCommandCount(t, f, "AT+VTS=1", 1)
		q.events <- QueueEvent{Kind: "human"}
		synctest.Wait()
		<-q.stopped
		if info := s.Snapshot().Calls[0].Queue; info.State != "human" || info.Presses != 1 || info.LastKey != "1" {
			t.Fatal(info)
		}
		if _, err := remote.Write(voice); err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(<-l.Frames(), voice) {
			t.Fatal("downlink not restored")
		}
		l.Write(voice)
		s.audioMu.Lock()
		buffered := len(s.audio.up.waiting)
		s.audioMu.Unlock()
		if buffered != 0 {
			t.Fatal("mic opened before explicit takeover")
		}
		if err := s.SetQueue(ctx, false); err != nil {
			t.Fatal(err)
		}
		if s.Snapshot().Calls[0].Queue != nil {
			t.Fatal("still listening after takeover")
		}
		l.Write(voice)
		s.audioMu.Lock()
		buffered = len(s.audio.up.waiting)
		s.audioMu.Unlock()
		if buffered != 1 {
			t.Fatal("manual control did not return")
		}
		if err := s.SendDTMF(ctx, "9"); err != nil {
			t.Fatal(err)
		}
		wantCommandCount(t, f, "AT+VTS=9", 1)
	})
}

func TestQueueEndsSafely(t *testing.T) {
	for _, scenario := range []string{"takeover", "hangup", "waiting", "no-id", "badkey", "disconnected", "fail", "long wait", "repeat"} {
		t.Run(scenario, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				q := &queueFake{make(chan QueueEvent, 1), nil, make(chan struct{})}
				s, f := voiceReadyService(t, Options{Queue: q})
				a, l := dialOwner(t, s, false)
				ctx := WithCallTarget(t.Context(), a)
				f.set(func(f *healthModem) { f.calls[0].State = modem.CallActive })
				if err := s.SetQueue(ctx, true); err != nil {
					t.Fatal(err)
				}
				synctest.Wait()
				var old *queueSession
				if err := s.Do(ctx, func(context.Context, *modem.Modem) error { old = s.mediaTarget().queue; return nil }); err != nil {
					t.Fatal(err)
				}
				expected := "attention"
				switch scenario {
				case "takeover":
					if err := s.SetQueue(ctx, false); err != nil {
						t.Fatal(err)
					}
					expected = ""
				case "hangup":
					if err := s.Hangup(ctx); err != nil {
						t.Fatal(err)
					}
					expected = ""
				case "waiting":
					f.set(func(f *healthModem) {
						f.calls = append(f.calls, modem.Call{ID: 5, Incoming: true, Number: "12345", State: modem.CallWaiting})
					})
					q.events <- QueueEvent{Kind: "press", Key: "2", ItemID: "B"}
				case "no-id":
					q.events <- QueueEvent{Kind: "press", Key: "2"}
				case "badkey":
					q.events <- QueueEvent{Kind: "press", Key: "12", ItemID: "bad"}
				case "disconnected":
					l.Close()
					time.Sleep(2 * time.Second)
				case "fail":
					q.events <- QueueEvent{Kind: "fail"}
					expected = "error"
				case "long wait":
					for i := range 65 {
						time.Sleep(30 * time.Second)
						q.events <- QueueEvent{Kind: "press", Key: "1", ItemID: strconv.Itoa(i)}
						synctest.Wait()
					}
					wantCommandCount(t, f, "AT+VTS=1", 65)
					q.events <- QueueEvent{Kind: "human"}
					expected = "human"
				case "repeat":
					// Six distinct prompts for the same key, followed by a
					// changed key and an out-of-order replay of the first.
					for i := range 6 {
						q.events <- QueueEvent{Kind: "press", Key: "#", ItemID: strconv.Itoa(i)}
						time.Sleep(5 * time.Second)
					}
					q.events <- QueueEvent{Kind: "press", Key: "7", ItemID: "next"}
					synctest.Wait()
					q.events <- QueueEvent{Kind: "press", Key: "#", ItemID: "0"}
					synctest.Wait()
					wantCommandCount(t, f, "AT+VTS=#", 6)
					wantCommandCount(t, f, "AT+VTS=7", 1)
					if got := s.Snapshot().Calls[0].Queue; got.Presses != 7 || got.LastKey != "7" {
						t.Fatal(got)
					}
					q.events <- QueueEvent{Kind: "attention"}
				}
				synctest.Wait()
				select {
				case <-q.stopped:
				default:
					t.Fatal("listener survived")
				}
				s.queueEvent(old, QueueEvent{Kind: "press", Key: "2", ItemID: "stale"})
				wantCommandCount(t, f, "AT+VTS=2", 0)
				got := ""
				if c := s.Snapshot().Calls; len(c) > 0 && c[0].Queue != nil {
					got = c[0].Queue.State
				}
				if got != expected {
					t.Fatal(got, expected)
				}
			})
		})
	}
}

// A call-forwarding query can keep the session busy for seconds, which must
// not stop the listening.
func TestQueueListensWhileSessionIsBusy(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		port, remote := net.Pipe()
		defer remote.Close()
		q := &queueFake{make(chan QueueEvent, 1), make(chan []byte, 4), make(chan struct{})}
		s, f := voiceReadyService(t, Options{Queue: q, OpenAudio: func() (io.ReadWriteCloser, error) { return port, nil }})
		a, l := dialOwner(t, s, false)
		go func() {
			for {
				select {
				case <-l.Frames():
				case <-l.Done():
					return
				}
			}
		}()
		f.set(func(f *healthModem) { f.calls[0].State = modem.CallActive })
		if err := s.SetQueue(WithCallTarget(t.Context(), a), true); err != nil {
			t.Fatal(err)
		}
		stop, fed := make(chan struct{}), make(chan struct{})
		go func() {
			defer close(fed)
			tick := time.NewTicker(20 * time.Millisecond)
			defer tick.Stop()
			for {
				select {
				case <-stop:
					return
				case <-tick.C:
					remote.Write(bytes.Repeat([]byte{50, 20}, audioFrame/2))
				}
			}
		}()
		time.Sleep(time.Second)
		go s.Do(context.Background(), func(context.Context, *modem.Modem) error {
			time.Sleep(3 * time.Second)
			return nil
		})
		time.Sleep(50 * time.Millisecond)
		q.events <- QueueEvent{Kind: "waiting"}
		time.Sleep(5 * time.Second)
		if c := s.Snapshot().Calls; len(c) != 1 || c[0].Queue == nil || c[0].Queue.State != "waiting" {
			t.Errorf("calls %+v", c)
		}
		close(stop)
		<-fed
	})
}
