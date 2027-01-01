package service

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"testing"
	"testing/synctest"
	"time"

	"github.com/f0rmatting/haobot/internal/agent/modem"
	"github.com/f0rmatting/haobot/internal/agent/pcm"
)

func TestQueuePrerollAndWindow(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	q := &queueSession{ctx: ctx, cancel: cancel, frames: make(chan []byte, 75), queueAudio: queueAudio{rate: pcm.Wide}}
	var expected []byte
	for i := range 490 {
		p := make([]byte, pcm.FrameBytes(pcm.Wide))
		binary.LittleEndian.PutUint16(p, uint16(i))
		if q.hear(p, time.Now()) {
			t.Fatal("muted the owner's downlink during setup")
		}
		if i >= 90 {
			expected = append(expected, p...)
		}
	}
	if !bytes.Equal(expected, q.freeze()) || len(q.frames) != 0 || q.ctx.Err() != nil {
		t.Fatal("setup leaked or lost the in-memory window")
	}
	q.activate(time.Now())
	if len(q.frames) != 25 || binary.LittleEndian.Uint16(<-q.frames) != 465 {
		t.Fatal("stale prompt sent after handshake")
	}
	if !q.hear(make([]byte, 640), time.Now()) {
		t.Fatal("ready queue was not muted")
	}
	q.early = true
	if q.hear(make([]byte, 640), time.Now()) {
		t.Fatal("early human voice not routed to owner")
	}
	q.early = false
	for i := 0; i < 80; i++ {
		q.hear(make([]byte, 640), time.Now())
	}
	if ctx.Err() == nil {
		t.Fatal("stale live recognition backlog not cancelled")
	}
}

func TestQueueGatingReplayAndConfirmedKey(t *testing.T) {
	for _, tc := range []struct {
		name, kind           string
		optIn, strong, speak bool
	}{
		{"default", "human", false, true, false},
		{"uncertain", "human", true, false, false},
		{"sensitive", "attention", true, true, false},
		{"confirmed", "human", true, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				port, remote := net.Pipe()
				defer remote.Close()
				q := &queueFake{make(chan QueueEvent, 1), make(chan []byte, 4), make(chan struct{})}
				s, f := voiceReadyService(t, Options{Queue: q, OpenAudio: func() (io.ReadWriteCloser, error) { return port, nil }})
				a, l := dialOwner(t, s, false)
				ctx := WithCallTarget(t.Context(), a)
				f.set(func(f *healthModem) { f.calls[0].State = modem.CallActive })
				if err := s.ConfigureQueue(ctx, true, QueueOptions{Revision: new(int), SpeakOnHuman: tc.optIn, InitialKey: "7", InitialKeyExpiresAt: time.Now().Add(5 * time.Second).UnixMilli()}); err != nil {
					t.Fatal(err)
				}
				synctest.Wait()
				if err := s.ConfigureQueue(ctx, true, QueueOptions{Revision: new(int), SpeakOnHuman: tc.optIn, InitialKey: "7", InitialKeyExpiresAt: time.Now().Add(5 * time.Second).UnixMilli()}); err != nil {
					t.Fatal(err)
				}
				wantCommandCount(t, f, "AT+VTS=7", 1)
				if _, err := s.ReplayQueue(ctx); err == nil {
					t.Fatal("replayed an active queue")
				}
				voice := bytes.Repeat([]byte{50, 20}, audioFrame/2)
				doFrame := func(audible bool) {
					t.Helper()
					if _, err := remote.Write(voice); err != nil {
						t.Fatal(err)
					}
					synctest.Wait()
					frame := <-l.Frames()
					if bytes.Equal(frame, voice) != audible {
						t.Fatal("wrong downlink audibility")
					}
				}
				doFrame(false)
				q.events <- QueueEvent{Kind: "speech", Early: true}
				synctest.Wait()
				doFrame(true)
				q.events <- QueueEvent{Kind: "speech", Early: false}
				synctest.Wait()
				doFrame(false)
				q.events <- QueueEvent{Kind: tc.kind, Confident: tc.strong, Text: "您好，请问有什么可以帮您？"}
				synctest.Wait()
				<-q.stopped
				info := s.Snapshot().Calls[0].Queue
				if !info.CanReplay || (info.Greeting == "playing") != tc.speak || info.State != tc.kind {
					t.Fatalf("alert %+v", info)
				}
				other := a
				other.Stream = "other"
				if _, err := s.ReplayQueue(WithCallTarget(t.Context(), other)); !errors.Is(err, errStaleCall) {
					t.Fatal("replayed for another client")
				}
				replay, err := s.ReplayQueue(ctx)
				if err != nil || replay.Text != "您好，请问有什么可以帮您？" || len(replay.Audio) != 44+audioFrame*3 || !bytes.Equal(replay.Audio[44:], bytes.Repeat(voice, 3)) {
					t.Fatal("incorrect remote-only replay", err)
				}
				doFrame(true)
				replay2, _ := s.ReplayQueue(ctx)
				if !bytes.Equal(replay2.Audio, replay.Audio) {
					t.Fatal("added new speech after handoff")
				}
				l.Write(voice)
				s.audioMu.Lock()
				b := s.audio
				queued := len(b.up.waiting)
				g := s.greetingFrameLocked(b)
				s.audioMu.Unlock()
				if queued != 0 || (g != nil) != tc.speak {
					t.Fatal("incorrect uplink gate")
				}
				if err := s.SetQueue(ctx, false); err != nil {
					t.Fatal(err)
				}
				if _, err := s.ReplayQueue(ctx); err == nil {
					t.Fatal("replay survived takeover")
				}
				s.audioMu.Lock()
				after := s.greetingFrameLocked(b)
				s.audioMu.Unlock()
				if after != nil {
					t.Fatal("greeting continued after takeover")
				}
			})
		})
	}
}

func TestQueueGreetingAllRatesAndExpiry(t *testing.T) {
	if len(pleaseWaitPCM)%640 != 0 || len(pleaseWaitPCM) < 32000 || len(pleaseWaitPCM) > 7*32000 {
		t.Fatal("unexpected clip")
	}
	for _, rate := range []int{pcm.Narrow, pcm.Wide, pcm.Full} {
		owner := CallTarget{Generation: "current", Phone: 42, Stream: "app"}
		g := &queueGreeting{owner: owner, generation: owner.Generation, until: time.Now().Add(8 * time.Second)}
		b := &audioBridge{generation: owner.Generation, greeting: g, rate: rate}
		s := &Service{audio: b, media: CallInfo{Generation: owner.Generation, Queue: &QueueInfo{State: "human"}}, speaker: &AudioStream{target: owner}}
		var speech []byte
		for i := 0; i < len(pleaseWaitPCM)/640; i++ {
			f := s.greetingFrameLocked(b)
			if len(f) != pcm.FrameBytes(rate) {
				t.Fatal("wrong frame size", rate)
			}
			speech = append(speech, f...)
			s.greetingWritten(b, g, true)
		}
		if !g.finished || s.greetingFrameLocked(b) != nil || bytes.Equal(speech, make([]byte, len(speech))) {
			t.Fatal("incomplete, silent or looping greeting")
		}
		if rate == pcm.Wide && !bytes.Equal(speech, pleaseWaitPCM) {
			t.Fatal("fixed words changed")
		}
		b.greeting = &queueGreeting{owner: owner, generation: owner.Generation, until: time.Now().Add(-time.Second)}
		if s.greetingFrameLocked(b) != nil {
			t.Fatal("expired greeting")
		}
		b.greeting = &queueGreeting{owner: owner, generation: "old", until: time.Now().Add(time.Second)}
		if s.greetingFrameLocked(b) != nil {
			t.Fatal("wrong call")
		}
	}
}

func TestQueueDiscardExpiredInitialKeyAndLateStart(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		q := &queueFake{make(chan QueueEvent, 1), nil, make(chan struct{})}
		s, f := voiceReadyService(t, Options{Queue: q})
		a, l := dialOwner(t, s, false)
		f.set(func(f *healthModem) { f.calls[0].State = modem.CallActive })
		ctx := WithCallTarget(t.Context(), a)
		rev := 0
		for _, delta := range []time.Duration{0, -time.Second, 20 * time.Second} {
			err := s.ConfigureQueue(ctx, true, QueueOptions{Revision: &rev, InitialKey: "1", InitialKeyExpiresAt: time.Now().Add(delta).UnixMilli()})
			if !errors.Is(err, errExpiredKey) {
				t.Fatal("accepted expired or invalid first decision", err)
			}
		}
		if err := s.ConfigureQueue(ctx, false, QueueOptions{Revision: &rev}); err != nil {
			t.Fatal(err)
		}
		if err := s.ConfigureQueue(ctx, true, QueueOptions{Revision: &rev, SpeakOnHuman: true, InitialKey: "1", InitialKeyExpiresAt: time.Now().Add(time.Second).UnixMilli()}); !errors.Is(err, errStaleCall) {
			t.Fatal("reactivated after takeover", err)
		}
		wantCommandCount(t, f, "AT+VTS=1", 0)
		rev = 1
		if err := s.ConfigureQueue(ctx, true, QueueOptions{Revision: &rev}); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		q.events <- QueueEvent{Kind: "press", ItemID: "late", Key: "9", Expires: time.Now().Add(-time.Millisecond)}
		synctest.Wait()
		wantCommandCount(t, f, "AT+VTS=9", 0)
		if got := s.Snapshot().Calls[0].Queue; got == nil || got.State != "attention" {
			t.Fatal(got)
		}
		l.Close()
	})
}

// Verify what the other party actually receives through the normal pacer.
// Neither an opt-out nor a low-confidence alert may produce a single sample.
func TestQueueGreetingOnWire(t *testing.T) {
	for _, scenario := range []string{"play", "takeover", "default", "uncertain", "disconnect", "revoke", "expired"} {
		t.Run(scenario, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				port, remote := net.Pipe()
				defer remote.Close()
				q := &queueFake{make(chan QueueEvent, 1), nil, make(chan struct{})}
				s, f := voiceReadyService(t, Options{Queue: q, OpenAudio: func() (io.ReadWriteCloser, error) { return port, nil }})
				a, l := dialOwner(t, s, false)
				ctx := WithCallTarget(t.Context(), a)
				f.set(func(f *healthModem) { f.calls[0].State = modem.CallActive })
				if err := s.ConfigureQueue(ctx, true, QueueOptions{Revision: new(int), SpeakOnHuman: scenario != "default"}); err != nil {
					t.Fatal(err)
				}
				var wire bytes.Buffer
				ended := make(chan struct{})
				go func() { defer close(ended); _, _ = io.Copy(&wire, remote) }()
				frame := make([]byte, audioFrame)
				advance := func(n int) {
					t.Helper()
					for range n {
						time.Sleep(20 * time.Millisecond)
						if _, err := remote.Write(frame); err != nil {
							t.Fatal(err)
						}
						synctest.Wait()
					}
				}
				advance(12)
				until := time.Now().Add(time.Second)
				if scenario == "expired" {
					until = time.Now().Add(-time.Second)
				}
				q.events <- QueueEvent{Kind: "human", Confident: scenario != "uncertain", Text: "开场白", Expires: until}
				synctest.Wait()
				advance(35)
				switch scenario {
				case "takeover":
					if err := s.SetQueue(ctx, false); err != nil {
						t.Fatal(err)
					}
				case "disconnect":
					l.Close()
				case "revoke":
					s.RevokePhone(a.Phone)
				}
				advance(320)
				if scenario == "play" && s.Snapshot().Calls[0].Queue.Greeting != "played" {
					t.Fatal("playback did not finish")
				}
				if err := s.Hangup(ctx); err != nil {
					t.Fatal(err)
				}
				<-ended
				heard := wire.Bytes()
				if len(heard) < 300*audioFrame {
					t.Fatal("test line did not clock uplink")
				}
				expected := pcm.NewResampler(pcm.Wide, pcm.Narrow).Bytes(pleaseWaitPCM)
				switch scenario {
				case "play":
					if bytes.Count(heard, expected) != 1 {
						t.Fatal("did not send exactly the fixed phrase")
					}
				case "takeover", "disconnect", "revoke":
					if !bytes.Contains(heard, expected[:25*audioFrame]) || !bytes.Equal(heard[55*audioFrame:], make([]byte, len(heard)-55*audioFrame)) {
						t.Fatal("did not interrupt fixed phrase")
					}
				default:
					if !bytes.Equal(heard, make([]byte, len(heard))) {
						t.Fatal("unexpected speech")
					}
				}
			})
		})
	}
}

// The deadline is the offer's, not one that starts when the request arrives.
func TestQueueLateInitialKey(t *testing.T) {
	for delay, pressed := range map[time.Duration]int{200 * time.Millisecond: 1, 4 * time.Second: 1, 4600 * time.Millisecond: 0, 9 * time.Second: 0} {
		synctest.Test(t, func(t *testing.T) {
			q := &queueFake{make(chan QueueEvent, 1), nil, make(chan struct{})}
			s, f := voiceReadyService(t, Options{Queue: q})
			a, l := dialOwner(t, s, false)
			defer l.Close()
			f.set(func(f *healthModem) { f.calls[0].State = modem.CallActive })
			var options QueueOptions
			// An app of a test build once sent the time left as well.
			body := fmt.Sprintf(`{"queueRevision":0,"initialKey":"1","initialKeyTTL":4500,"initialKeyExpiresAt":%d}`, time.Now().Add(4500*time.Millisecond).UnixMilli())
			if err := json.Unmarshal([]byte(body), &options); err != nil {
				t.Fatal(err)
			}
			time.Sleep(delay)
			err := s.ConfigureQueue(WithCallTarget(t.Context(), a), true, options)
			if pressed == 0 && !errors.Is(err, errExpiredKey) || pressed == 1 && err != nil {
				t.Errorf("%v late: %v", delay, err)
			}
			wantCommandCount(t, f, "AT+VTS=1", pressed)
		})
	}
}

// The other party speaks while the session still handles something else. The
// owner hears them at once and can replay what was said before.
func TestQueueHandoffWhileSessionIsBusy(t *testing.T) {
	for _, kind := range []string{"human", "attention"} {
		for _, busy := range []time.Duration{0, 2 * time.Second, 4 * time.Second, 20 * time.Second} {
			synctest.Test(t, func(t *testing.T) {
				port, remote := net.Pipe()
				defer remote.Close()
				q := &queueFake{make(chan QueueEvent, 1), make(chan []byte, 4), make(chan struct{})}
				s, f := voiceReadyService(t, Options{Queue: q, OpenAudio: func() (io.ReadWriteCloser, error) { return port, nil }})
				a, l := dialOwner(t, s, false)
				ctx := WithCallTarget(t.Context(), a)
				f.set(func(f *healthModem) { f.calls[0].State = modem.CallActive })
				if err := s.ConfigureQueue(ctx, true, QueueOptions{Revision: new(int), SpeakOnHuman: true}); err != nil {
					t.Fatal(err)
				}
				hear := func(voice []byte, frames int) (audible int) {
					for range frames {
						time.Sleep(20 * time.Millisecond)
						if _, err := remote.Write(voice); err != nil {
							t.Fatal(err)
						}
						synctest.Wait()
						if bytes.Equal(<-l.Frames(), voice) {
							audible++
						}
					}
					return audible
				}
				opening, later := bytes.Repeat([]byte{50, 20}, audioFrame/2), bytes.Repeat([]byte{70, 30}, audioFrame/2)
				if n := hear(opening, 50); n != 0 {
					t.Fatalf("%d frames of the queue were audible", n)
				}
				go s.Do(context.Background(), func(context.Context, *modem.Modem) error {
					time.Sleep(busy)
					return nil
				})
				time.Sleep(time.Millisecond)
				q.events <- QueueEvent{Kind: kind, Confident: true, Text: "您好，请问有什么可以帮您？", Expires: time.Now().Add(3 * time.Second)}
				synctest.Wait()
				frames := int(busy/(20*time.Millisecond)) + 50
				if n := hear(later, frames); n != frames {
					t.Errorf("%s, busy for %v: only %d of %d frames audible", kind, busy, n, frames)
				}
				c := s.Snapshot().Calls
				if len(c) != 1 || c[0].Queue == nil || c[0].Queue.State != kind || !c[0].Queue.CanReplay {
					t.Fatalf("%s, busy for %v: %+v", kind, busy, c)
				}
				// A greeting this late would talk over the other party.
				if playing := c[0].Queue.Greeting == "playing"; playing != (kind == "human" && busy == 0) {
					t.Errorf("%s, busy for %v: greeting %s", kind, busy, c[0].Queue.Greeting)
				}
				replay, err := s.ReplayQueue(ctx)
				if err != nil || !bytes.Equal(replay.Audio[44:], bytes.Repeat(opening, 50)) {
					t.Errorf("%s, busy for %v: replay of %d bytes, %v", kind, busy, len(replay.Audio), err)
				}
			})
		}
	}
}
