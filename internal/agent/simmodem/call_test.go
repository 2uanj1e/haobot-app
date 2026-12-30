package simmodem_test

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"math"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/f0rmatting/haobot/internal/agent/modem"
	"github.com/f0rmatting/haobot/internal/agent/service"
	"github.com/f0rmatting/haobot/internal/agent/simmodem"
	"github.com/f0rmatting/haobot/internal/agent/store"
)

func requireOK(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// TestCallsOnSimulator follows incoming and outgoing calls through the service and its audio bridge.
func TestCallsOnSimulator(t *testing.T) {
	var mu sync.Mutex
	var events []service.CallEvent
	ctx, m, st := startSimulator(t, 1, nil, func(event service.CallEvent) {
		mu.Lock()
		defer mu.Unlock()
		events = append(events, event)
	})
	eventually(t, 10*time.Second, func() bool { return online(m) == 1 })
	dev := simmodem.Default.Device("sim0")
	svc := m.Device(dev.IMEI())
	if svc == nil {
		t.Fatal("sim0 missing from the manager")
	}
	waitEvent := func(kind, number string) {
		t.Helper()
		eventually(t, 10*time.Second, func() bool {
			mu.Lock()
			defer mu.Unlock()
			return slices.ContainsFunc(events, func(e service.CallEvent) bool {
				return e.Kind == kind && e.Record.Number == number
			})
		})
	}
	waitRinging := func(number string) {
		t.Helper()
		eventually(t, 10*time.Second, func() bool {
			c := svc.Snapshot().Calls
			return len(c) == 1 && c[0].Incoming && c[0].Number == number && c[0].State == modem.CallIncoming
		})
	}
	waitActive := func() {
		t.Helper()
		eventually(t, 10*time.Second, func() bool {
			c := svc.Snapshot().Calls
			return len(c) == 1 && c[0].State == modem.CallActive
		})
	}
	checkRecord := func(number, direction, status string) {
		t.Helper()
		eventually(t, 10*time.Second, func() bool { return len(svc.Snapshot().Calls) == 0 })
		c, _, err := st.ListCalls(ctx, dev.IMEI(), "", 1, 0)
		requireOK(t, err)
		if len(c) != 1 || c[0].Number != number || c[0].Direction != direction || c[0].Status != status {
			t.Fatalf("latest call = %+v, want %s %s %s", c, number, direction, status)
		}
	}

	requireOK(t, dev.IncomingCall("13900000002"))
	waitRinging("13900000002")
	waitEvent(service.CallEventRinging, "13900000002")
	stream := svc.AttachAudio()
	defer stream.Close()
	answering := time.Now()
	requireOK(t, svc.Answer(ctx))
	select {
	case frame := <-stream.Frames():
		// The tone lasts a second from the answer; a late audio port misses it.
		if len(frame) != 320 || bytes.Equal(frame, make([]byte, 320)) && time.Since(answering) < time.Second {
			t.Fatal("expected a 320-byte tone frame")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("no tone from the audio bridge")
	}
	waitEcho := func(marker []byte) {
		t.Helper()
		tick := time.NewTicker(20 * time.Millisecond)
		defer tick.Stop()
		deadline := time.After(10 * time.Second)
		requireOK(t, stream.Write(marker))
		for sent := 1; ; {
			select {
			case <-tick.C:
				requireOK(t, stream.Write(marker))
				sent++
			case frame := <-stream.Frames():
				if bytes.Equal(frame, marker) {
					return
				}
			case <-deadline:
				t.Fatalf("no exact echo within 10 seconds after writing %d marker frames", sent)
			}
		}
	}
	waitEcho(bytes.Repeat([]byte{0x34, 0x12}, 160))

	requireOK(t, dev.RemoteHangup())
	checkRecord("13900000002", store.DirectionIn, store.CallCompleted)
	requireOK(t, dev.IncomingCall("13900000003"))
	waitRinging("13900000003")
	requireOK(t, dev.RemoteHangup())
	checkRecord("13900000003", store.DirectionIn, store.CallMissed)
	waitEvent(service.CallEventMissed, "13900000003")

	requireOK(t, svc.Dial(ctx, "10086"))
	waitActive()
	waitEcho(bytes.Repeat([]byte{0x78, 0x56}, 160))
	requireOK(t, svc.Hangup(ctx))
	checkRecord("10086", store.DirectionOut, store.CallCompleted)

	requireOK(t, svc.Dial(ctx, "13900000000"))
	<-time.After(3 * time.Second)
	if c := svc.Snapshot().Calls; len(c) != 1 || c[0].State == modem.CallActive {
		t.Fatalf("unanswered outgoing call after three seconds = %+v", c)
	}
	requireOK(t, svc.Hangup(ctx))
	checkRecord("13900000000", store.DirectionOut, store.CallCanceled)

	requireOK(t, dev.IncomingCall("13900000004"))
	waitRinging("13900000004")
	requireOK(t, svc.Answer(ctx))
	waitActive()
	if err := dev.IncomingCall("13900000005"); !errors.Is(err, simmodem.ErrBusy) {
		t.Fatalf("second incoming call = %v, want ErrBusy", err)
	}
	// Leave this call up through manager shutdown to exercise audio cleanup.

	checkForwarding := func(enabled bool) {
		t.Helper()
		settings, err := svc.Forwarding(ctx)
		requireOK(t, err)
		seen := make(map[int]bool)
		for _, f := range settings {
			_, known := modem.ForwardReasons[f.Reason]
			want := enabled && f.Reason == modem.ForwardUnreachable
			if !known || seen[f.Reason] || f.Enabled != want || (want && f.Number != "13912345678") {
				t.Fatalf("unexpected forwarding setting: %+v", f)
			}
			seen[f.Reason] = true
		}
		if len(seen) != 4 {
			t.Fatalf("expected all four forwarding reasons: %+v", settings)
		}
	}
	requireOK(t, svc.SetForwarding(ctx, modem.ForwardUnreachable, true, "13912345678"))
	checkForwarding(true)
	requireOK(t, svc.SetForwarding(ctx, modem.ForwardUnreachable, false, ""))
	checkForwarding(false)
}

// TestBackToBackIncomingCalls checks that a single CLCC refresh distinguishes two callers.
func TestBackToBackIncomingCalls(t *testing.T) {
	const first, second = "13900000001", "13900000002"
	secondRang := make(chan struct{})
	notify := sync.OnceFunc(func() { close(secondRang) })
	ctx, m, st := startSimulator(t, 1, nil, func(event service.CallEvent) {
		if event.Kind == service.CallEventRinging && event.Record.Number == second {
			notify()
		}
	})
	eventually(t, 10*time.Second, func() bool { return online(m) == 1 })
	dev := simmodem.Default.Device("sim0")
	svc := m.Device(dev.IMEI())
	if svc == nil {
		t.Fatal("sim0 missing from the manager")
	}
	ringing := func(number string) bool {
		calls := svc.Snapshot().Calls
		return len(calls) == 1 && calls[0].Incoming && calls[0].State == modem.CallIncoming && calls[0].Number == number
	}
	requireOK(t, dev.IncomingCall(first))
	eventually(t, 10*time.Second, func() bool { return ringing(first) })
	if id := svc.Snapshot().Calls[0].ID; id != 3 {
		t.Fatalf("first voice call ID = %d, want 3", id)
	}
	// Do runs between service polls, so CLCC cannot observe an idle line in between.
	requireOK(t, svc.Do(ctx, func(context.Context, *modem.Modem) error {
		if err := dev.RemoteHangup(); err != nil {
			return err
		}
		return dev.IncomingCall(second)
	}))
	select {
	case <-secondRang:
	case <-time.After(10 * time.Second):
		t.Fatalf("no ringing event for %s; service calls = %+v", second, svc.Snapshot().Calls)
	}
	eventually(t, 10*time.Second, func() bool { return ringing(second) })
	records, total, err := st.ListCalls(ctx, dev.IMEI(), "", 2, 0)
	requireOK(t, err)
	if total != 2 || len(records) != 2 ||
		records[1].Number != first || records[1].Status != store.CallMissed ||
		records[0].Number != second || records[0].Status != store.CallRinging {
		t.Fatalf("call log after consecutive calls: total = %d, records = %+v", total, records)
	}
}

// TestCallReports checks unsolicited call changes directly so service polling cannot mask a missing report.
func TestCallReports(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		hub := simmodem.NewHub(1)
		dev := hub.Device("sim0")
		port, err := hub.Open("sim0")
		requireOK(t, err)
		session := modem.NewSession(port)
		defer session.Close()
		m := modem.New(session)
		ctx := t.Context()
		m.EnableCallReports(ctx)
		report := func(prefix string, delay time.Duration) {
			t.Helper()
			start := time.Now()
			select {
			case line := <-session.URCs():
				if !strings.HasPrefix(line, prefix) || time.Since(start) != delay {
					t.Fatalf("after %s got %q, want %q after %s", time.Since(start), line, prefix, delay)
				}
			case <-time.After(delay + time.Second):
				t.Fatalf("missing %q", prefix)
			}
		}
		if err := dev.RemoteHangup(); !errors.Is(err, simmodem.ErrNoCall) {
			t.Fatalf("idle hangup = %v", err)
		}
		requireOK(t, dev.IncomingCall("13900000002"))
		report("RING", 0)
		report(`+CLIP: "13900000002",129`, 0)
		report("RING", 3*time.Second)
		report(`+CLIP: "13900000002",129`, 0)
		if err := dev.RemoteAnswer(); !errors.Is(err, simmodem.ErrNoCall) {
			t.Fatalf("remote answer to incoming call = %v", err)
		}
		requireOK(t, dev.RemoteHangup())
		report("NO CARRIER", 0)
		requireOK(t, m.Dial(ctx, "10086"))
		report(`+QIND: "ccinfo"`, 2*time.Second)
		requireOK(t, dev.RemoteHangup())
		report("NO CARRIER", 0)
		// A canceled dial's timer must not answer the next call.
		requireOK(t, m.Dial(ctx, "10086"))
		requireOK(t, dev.RemoteHangup())
		report("NO CARRIER", 0)
		requireOK(t, m.Dial(ctx, "13900000000"))
		select {
		case line := <-session.URCs():
			t.Fatalf("unexpected report on the unanswered call: %q", line)
		case <-time.After(3 * time.Second):
		}
		requireOK(t, dev.RemoteAnswer())
		report(`+QIND: "ccinfo"`, 0)
		calls, err := m.Calls(ctx)
		requireOK(t, err)
		if len(calls) != 1 || calls[0].Incoming || calls[0].State != modem.CallActive {
			t.Fatalf("after remote answer: %+v", calls)
		}
		requireOK(t, m.Hangup(ctx))
	})
}

// TestAudioPort checks PCM gating, split writes and close through the raw device ports.
func TestAudioPort(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		hub := simmodem.NewHub(1)
		dev := hub.Device("sim0")
		at, err := hub.Open("sim0")
		requireOK(t, err)
		session := modem.NewSession(at)
		defer session.Close()
		m := modem.New(session)
		ctx := t.Context()
		port, err := hub.OpenAudio("sim0")
		requireOK(t, err)
		defer port.Close()
		if second, err := hub.OpenAudio("sim0"); err == nil {
			second.Close()
			t.Fatal("opened a second audio port")
		}
		var frame [320]byte
		read := make(chan error, 1)
		go func() {
			_, err := io.ReadFull(port, frame[:])
			read <- err
		}()
		blocked := func() {
			t.Helper()
			select {
			case err := <-read:
				t.Fatalf("audio read returned early: %v", err)
			case <-time.After(40 * time.Millisecond):
			}
		}
		requireOK(t, m.SetVoiceOverUSB(ctx, true))
		blocked()
		requireOK(t, m.SetVoiceOverUSB(ctx, false))
		requireOK(t, dev.IncomingCall("13900000002"))
		answered := time.Now()
		requireOK(t, m.Answer(ctx))
		blocked()
		requireOK(t, m.SetVoiceOverUSB(ctx, true))
		requireOK(t, <-read)
		checkTone := func() {
			t.Helper()
			peak, rising := 0, 0
			var prev int16
			for i := 0; i < 320; i += 2 {
				v := int16(binary.LittleEndian.Uint16(frame[i:]))
				peak = max(peak, int(math.Abs(float64(v))))
				if i != 0 && prev <= 0 && v > 0 {
					rising++
				}
				prev = v
			}
			// 440 Hz makes 8.8 cycles in a 20 ms frame.
			if peak < 7999 || peak > 8000 || rising < 8 || rising > 9 {
				t.Fatalf("tone peak = %d, upward zero crossings = %d", peak, rising)
			}
		}
		checkTone()
		// The downlink clock produces frames even between host reads.
		<-time.After(60 * time.Millisecond)
		now := time.Now()
		for range 3 {
			_, err := io.ReadFull(port, frame[:])
			requireOK(t, err)
			checkTone()
		}
		if time.Now() != now {
			t.Fatal("downlink waited for a read to produce its frames")
		}
		// One odd cut and one write spanning the frame boundary.
		var sent [640]byte
		for i := range sent {
			sent[i] = byte(i)
		}
		written := time.Now()
		for _, part := range [][]byte{sent[:7], sent[7:511], sent[511:]} {
			n, err := port.Write(part)
			requireOK(t, err)
			if n != len(part) {
				t.Fatalf("short PCM write: %d/%d", n, len(part))
			}
		}
		for {
			_, err := io.ReadFull(port, frame[:])
			requireOK(t, err)
			if bytes.Equal(frame[:], sent[:320]) {
				break
			}
			if time.Since(answered) <= time.Second {
				checkTone()
			} else if frame != [320]byte{} {
				t.Fatal("expected silence between the tone and the first echo")
			}
			if time.Since(written) > time.Second+20*time.Millisecond {
				t.Fatal("first echo missing")
			}
		}
		if elapsed := time.Since(written); elapsed < time.Second || elapsed > time.Second+20*time.Millisecond {
			t.Fatalf("echo delay = %s", elapsed)
		}
		_, err = io.ReadFull(port, frame[:3])
		requireOK(t, err)
		_, err = io.ReadFull(port, frame[3:])
		requireOK(t, err)
		if !bytes.Equal(frame[:], sent[320:]) {
			t.Fatal("second echoed frame lost byte alignment")
		}
		_, err = io.ReadFull(port, frame[:])
		requireOK(t, err)
		if frame != [320]byte{} {
			t.Fatal("expected silence after the last echo")
		}
		requireOK(t, dev.RemoteHangup())
		go func() {
			_, err := port.Read(frame[:])
			read <- err
		}()
		blocked()
		requireOK(t, port.Close())
		if err := <-read; err == nil || dev.AudioOpen() {
			t.Fatalf("close: read error = %v, port open = %t", err, dev.AudioOpen())
		}
	})
}
