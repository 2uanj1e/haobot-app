package service

import (
	"context"
	"errors"
	"io"
	"net"
	"slices"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/f0rmatting/haobot/internal/agent/modem"
	"github.com/f0rmatting/haobot/internal/agent/store"
)

func voiceReadyService(t *testing.T, opts Options) (*Service, *healthModem) {
	t.Helper()
	var drains sync.WaitGroup
	if opts.OpenAudio == nil {
		opts.OpenAudio = func() (io.ReadWriteCloser, error) {
			port, peer := net.Pipe()
			drains.Go(func() {
				defer peer.Close()
				io.Copy(io.Discard, peer)
			})
			return port, nil
		}
	}
	svc, _, fake, done := healthService(t, opts)
	t.Cleanup(func() {
		defer func() {
			fake.device.Close()
			<-done
			drains.Wait()
		}()
		if len(svc.Snapshot().Calls) > 0 {
			if err := svc.Hangup(context.Background()); err != nil {
				t.Error(err)
			}
		}
		waitFor(t, "audio bridge to stop", func() bool { return !svc.Snapshot().Audio.Active })
	})
	return svc, fake
}

func dialWithAudio(t *testing.T, svc *Service, number string) {
	t.Helper()
	if err := svc.Dial(t.Context(), number); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "audio active", func() bool { return svc.Snapshot().Audio.Active })
}

func hangupAndWait(t *testing.T, svc *Service) {
	t.Helper()
	if err := svc.Hangup(t.Context()); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "audio stopped", func() bool { return !svc.Snapshot().Audio.Active })
}

func wantCommandCount(t *testing.T, fake *healthModem, command string, want int) {
	t.Helper()
	got := 0
	fake.set(func(f *healthModem) {
		for _, cmd := range f.commands {
			if cmd == command {
				got++
			}
		}
	})
	if got != want {
		t.Fatalf("modem received %s %d times, want %d", command, got, want)
	}
}

func TestVoiceChannelStaysOn(t *testing.T) {
	svc, fake := voiceReadyService(t, Options{VoiceRecovery: 50 * time.Millisecond})
	wantCommandCount(t, fake, "AT+QPCMV=1,0", 1)
	dialWithAudio(t, svc, "10086")
	hangupAndWait(t, svc)
	dialWithAudio(t, svc, "10010")
	hangupAndWait(t, svc)

	wantCommandCount(t, fake, "AT+QPCMV=1,0", 1)
	wantCommandCount(t, fake, "AT+QPCMV=0", 0)
}

func TestVoiceChannelTurnedBackOn(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		opts := Options{PollInterval: 30 * time.Second}
		firstPoll := time.Now().Add(opts.PollInterval)
		svc, fake := voiceReadyService(t, opts)
		synctest.Wait()
		wantCommandCount(t, fake, "AT+QPCMV=1,0", 1)
		fake.set(func(f *healthModem) { f.voiceOff = true })

		wantOneRepair := func() {
			t.Helper()
			wantCommandCount(t, fake, "AT+QPCMV=1,0", 2)
			const note = "通话声音通道是关着的，已重新打开"
			events, count, err := svc.store.ListEvents(t.Context(), store.EventFilter{Query: note}, 1, 0)
			if err != nil {
				t.Fatal(err)
			}
			if count != 1 {
				t.Fatalf("found %d events containing %q, want 1", count, note)
			}
			if events[0].Level != "info" {
				t.Errorf("repair event level = %q, want info", events[0].Level)
			}
		}
		time.Sleep(time.Until(firstPoll))
		synctest.Wait()
		wantOneRepair()

		reopened := time.Now()
		if err := svc.Dial(t.Context(), "10010"); err != nil {
			t.Fatal(err)
		}
		if elapsed := time.Since(reopened); elapsed < voiceRecovery {
			t.Errorf("dial returned %s after voice was turned back on, want at least %s", elapsed, voiceRecovery)
		}
		wantCommandCount(t, fake, "ATD10010;", 1)
		hangupAndWait(t, svc)
		time.Sleep(2 * opts.PollInterval)
		synctest.Wait()
		wantOneRepair()
	})
}

func TestDialAfterLostVoiceChannel(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		svc, fake := voiceReadyService(t, Options{PollInterval: 30 * time.Second})
		synctest.Wait()
		fake.set(func(f *healthModem) {
			f.voiceOff = true
			f.commands = nil // exclude the enable at connect time
		})
		start := time.Now()
		if err := svc.Dial(t.Context(), "10010"); err != nil {
			t.Fatal(err)
		}
		if elapsed := time.Since(start); elapsed < 12*time.Second || elapsed >= 13*time.Second {
			t.Errorf("dial after channel loss took %s, want at least 12s and less than 13s", elapsed)
		}
		fake.set(func(f *healthModem) {
			enable := slices.Index(f.commands, "AT+QPCMV=1,0")
			dial := slices.Index(f.commands, "ATD10010;")
			if enable < 0 || dial <= enable {
				t.Errorf("repair command at %d, dial command at %d, want repair before dial", enable, dial)
			}
		})
	})
}

func wantNoVoiceRepairEvent(t *testing.T, svc *Service) {
	t.Helper()
	const note = "已重新打开"
	_, count, err := svc.store.ListEvents(t.Context(), store.EventFilter{Query: note}, 1, 0)
	if err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Errorf("found %d events containing %q, want 0", count, note)
	}
}

func TestVoiceChannelRepairDoesNotHold(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const poll = 30 * time.Second
		svc, fake := voiceReadyService(t, Options{PollInterval: poll})
		synctest.Wait()
		fake.set(func(f *healthModem) { f.voiceOff, f.voiceSetReply = true, "OK" })
		time.Sleep(2 * poll)
		synctest.Wait()
		wantCommandCount(t, fake, "AT+QPCMV=1,0", 3)
		wantNoVoiceRepairEvent(t, svc)

		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		start := time.Now()
		if err := svc.Dial(ctx, "10010"); err != nil {
			t.Errorf("dial after ineffective repair: %v", err)
		}
		if elapsed := time.Since(start); elapsed >= time.Second {
			t.Errorf("dial after ineffective repair took %s, want less than 1s", elapsed)
		}
		wantCommandCount(t, fake, "ATD10010;", 1)
	})
}

func TestVoiceChannelRepairFails(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const poll = 30 * time.Second
		svc, fake := voiceReadyService(t, Options{PollInterval: poll})
		synctest.Wait()
		fake.set(func(f *healthModem) { f.voiceOff, f.voiceSetReply = true, "ERROR" })
		time.Sleep(poll)
		synctest.Wait()
		wantCommandCount(t, fake, "AT+QPCMV=1,0", 2)
		wantNoVoiceRepairEvent(t, svc)

		// With no further status report, Dial must remember that enabling failed.
		fake.set(func(f *healthModem) { f.voiceSetReply, f.failVoiceQuery = "", true })
		if err := svc.Dial(t.Context(), "10010"); err != nil {
			t.Fatal(err)
		}
		wantCommandCount(t, fake, "AT+QPCMV=1,0", 3)
		wantCommandCount(t, fake, "ATD10010;", 1)
	})
}

func TestVoiceChannelQueryRefused(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const poll = 30 * time.Second
		svc, fake := voiceReadyService(t, Options{PollInterval: poll})
		synctest.Wait()
		fake.set(func(f *healthModem) { f.failVoiceQuery = true })
		time.Sleep(2 * poll)
		synctest.Wait()
		wantCommandCount(t, fake, "AT+QPCMV=1,0", 1)
		wantNoVoiceRepairEvent(t, svc)
		wantCommandCount(t, fake, "AT+QPCMV?", 3)
	})
}

func TestVoiceChannelLeftAloneDuringCall(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		opts := Options{PollInterval: 30 * time.Second, VoiceRecovery: 12 * time.Second}
		svc, fake := voiceReadyService(t, opts)
		dialWithAudio(t, svc, "10086")
		synctest.Wait()
		fake.set(func(f *healthModem) { f.voiceOff = true })
		time.Sleep(2 * opts.PollInterval)
		synctest.Wait()
		wantCommandCount(t, fake, "AT+QPCMV=1,0", 1)

		hangupAndWait(t, svc)
		time.Sleep(opts.PollInterval)
		synctest.Wait()
		wantCommandCount(t, fake, "AT+QPCMV=1,0", 2)
	})
}

func TestVoiceChannelLeftAloneWithSIMLocked(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		opts := Options{PollInterval: 30 * time.Second, VoiceRecovery: 12 * time.Second}
		svc, fake := voiceReadyService(t, opts)
		synctest.Wait()
		fake.set(func(f *healthModem) { f.voiceOff, f.simLocked = true, true })
		time.Sleep(2 * opts.PollInterval)
		synctest.Wait()
		if got := svc.Snapshot().Modem.SIM; got != modem.SIMPIN {
			t.Fatalf("SIM state = %q, want %q", got, modem.SIMPIN)
		}
		wantCommandCount(t, fake, "AT+QPCMV=1,0", 1)
	})
}

func TestDialWaitsForVoiceRecovery(t *testing.T) {
	const recovery = 500 * time.Millisecond
	svc, fake := voiceReadyService(t, Options{VoiceRecovery: recovery})
	dialWithAudio(t, svc, "10086")
	start := time.Now()
	hangupAndWait(t, svc)
	if err := svc.Dial(t.Context(), "10010"); err != nil {
		t.Fatal(err)
	}
	if elapsed := time.Since(start); elapsed < recovery {
		t.Errorf("second dial returned after %s, want at least %s", elapsed, recovery)
	}
	if !fake.saw("ATD10010;") {
		t.Error("second dial did not reach the modem")
	}
}

func TestDialWaitCanBeCanceled(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		svc, fake := voiceReadyService(t, Options{VoiceRecovery: time.Minute})
		dialWithAudio(t, svc, "10086")
		hangupAndWait(t, svc)

		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		timer := time.AfterFunc(100*time.Millisecond, cancel)
		defer timer.Stop()
		start := time.Now()
		err := svc.Dial(ctx, "10010")
		if elapsed := time.Since(start); elapsed >= time.Second {
			t.Errorf("canceled dial returned after %s, want less than one second", elapsed)
		}
		if !errors.Is(err, context.Canceled) {
			t.Errorf("second dial returned %v, want context.Canceled", err)
		}
		if fake.saw("ATD10010;") {
			t.Error("canceled dial reached the modem")
		}
		const note = "模组的通话声音还没准备好，约 60 秒后自动拨出"
		_, count, err := svc.store.ListEvents(t.Context(), store.EventFilter{Query: note}, 1, 0)
		if err != nil {
			t.Fatal(err)
		}
		if count != 1 {
			t.Errorf("found %d events containing %q, want 1", count, note)
		}
	})
}

func TestDialAfterCallWithoutAudio(t *testing.T) {
	svc, fake := voiceReadyService(t, Options{VoiceRecovery: time.Minute})
	fake.ring(modem.Call{ID: 5, Incoming: true, State: modem.CallIncoming, Number: "10086"})
	waitFor(t, "incoming call", func() bool { return len(svc.Snapshot().Calls) == 1 })
	hangupAndWait(t, svc)

	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	start := time.Now()
	if err := svc.Dial(ctx, "10010"); err != nil {
		t.Fatal(err)
	}
	if elapsed := time.Since(start); elapsed >= time.Second {
		t.Errorf("dial after rejected call took %s, want less than one second", elapsed)
	}
}

func TestDialBeforeCallEndIsNoticed(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		svc, fake := voiceReadyService(t, Options{VoiceRecovery: time.Minute})
		dialWithAudio(t, svc, "10086")
		// Let the poll after Dial finish before the far end silently hangs up.
		synctest.Wait()
		fake.set(func(f *healthModem) { f.calls = nil })

		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		if err := svc.Dial(ctx, "10010"); !errors.Is(err, ErrCallBusy) {
			t.Errorf("second dial returned %v, want ErrCallBusy", err)
		}
		if fake.saw("ATD10010;") {
			t.Error("second dial reached the modem")
		}
	})
}

func TestDialDuringAnotherCall(t *testing.T) {
	svc, fake := voiceReadyService(t, Options{VoiceRecovery: time.Minute})
	dialWithAudio(t, svc, "10086")
	hangupAndWait(t, svc)
	fake.ring(modem.Call{ID: 5, Incoming: true, State: modem.CallIncoming, Number: "10086"})
	waitFor(t, "incoming call", func() bool {
		calls := svc.Snapshot().Calls
		return len(calls) == 1 && calls[0].Incoming
	})

	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	if err := svc.Dial(ctx, "10010"); !errors.Is(err, ErrCallBusy) {
		t.Errorf("dial during incoming call returned %v, want ErrCallBusy", err)
	}
	if fake.saw("ATD10010;") {
		t.Error("dial during incoming call reached the modem")
	}
}

func TestVoiceRecoveryDefault(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var svc Service
		svc.markVoiceUsed(false)
		if wait := time.Until(svc.calls.quietUntil); wait < 4*time.Second || wait >= 5*time.Second {
			t.Errorf("default rest = %s, want at least 4s and less than 5s", wait)
		}
		svc.audio = &audioBridge{stats: audioStats{WriteFails: 1}}
		svc.markVoiceUsed(false)
		if wait := time.Until(svc.calls.quietUntil); wait < 12*time.Second || wait >= 13*time.Second {
			t.Errorf("rest after one failed write = %s, want at least 12s and less than 13s", wait)
		}
		var answered Service
		answered.markVoiceUsed(true)
		if wait := time.Until(answered.calls.quietUntil); wait < 12*time.Second || wait >= 13*time.Second {
			t.Errorf("rest after answered call = %s, want at least 12s and less than 13s", wait)
		}
	})
}

func TestDialAfterCallRestsBriefly(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		svc, fake := voiceReadyService(t, Options{})
		dialWithAudio(t, svc, "10086")
		start := time.Now()
		hangupAndWait(t, svc)
		dialWithAudio(t, svc, "10010")
		if elapsed := time.Since(start); elapsed < 4*time.Second || elapsed >= 5*time.Second {
			t.Errorf("redial after call with audio took %s, want at least 4s and less than 5s", elapsed)
		}
		wantCommandCount(t, fake, "ATD10010;", 1)
		const note = "约 4 秒后自动拨出"
		_, count, err := svc.store.ListEvents(t.Context(), store.EventFilter{Query: note}, 1, 0)
		if err != nil {
			t.Fatal(err)
		}
		if count != 1 {
			t.Errorf("found %d events containing %q, want 1", count, note)
		}
	})
}

func TestDialAfterAnsweredCall(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		svc, fake := voiceReadyService(t, Options{})
		dialWithAudio(t, svc, "10086")
		fake.set(func(f *healthModem) { f.calls[0].State = modem.CallActive })
		waitFor(t, "outgoing call answered", func() bool {
			calls := svc.Snapshot().Calls
			return len(calls) == 1 && !calls[0].AnsweredAt.IsZero()
		})

		start := time.Now()
		hangupAndWait(t, svc)
		dialWithAudio(t, svc, "10010")
		if elapsed := time.Since(start); elapsed < 12*time.Second || elapsed >= 13*time.Second {
			t.Errorf("redial after answered call took %s, want at least 12s and less than 13s", elapsed)
		}
		wantCommandCount(t, fake, "ATD10010;", 1)
		const note = "约 12 秒后自动拨出"
		_, count, err := svc.store.ListEvents(t.Context(), store.EventFilter{Query: note}, 1, 0)
		if err != nil {
			t.Fatal(err)
		}
		if count != 1 {
			t.Errorf("found %d events containing %q, want 1", count, note)
		}
	})
}

func TestDialAfterRefusedUplink(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		svc, fake := voiceReadyService(t, Options{OpenAudio: func() (io.ReadWriteCloser, error) {
			port, peer := net.Pipe()
			t.Cleanup(func() { peer.Close() })
			// Every write times out for the lifetime of this port.
			return port, port.SetWriteDeadline(time.Now())
		}})
		dialWithAudio(t, svc, "10086")
		time.Sleep(2 * time.Second)
		synctest.Wait()
		start := time.Now()
		hangupAndWait(t, svc)
		dialWithAudio(t, svc, "10010")
		if elapsed := time.Since(start); elapsed < 12*time.Second || elapsed >= 13*time.Second {
			t.Errorf("redial after refused uplink took %s, want at least 12s and less than 13s", elapsed)
		}
		wantCommandCount(t, fake, "ATD10010;", 1)
	})
}

// ringAfterAudio returns the time just before hanging up the outgoing call.
func ringAfterAudio(t *testing.T, svc *Service, fake *healthModem) time.Time {
	t.Helper()
	dialWithAudio(t, svc, "10086")
	start := time.Now()
	hangupAndWait(t, svc)
	fake.ring(modem.Call{ID: 5, Incoming: true, State: modem.CallIncoming, Number: "10010"})
	waitFor(t, "incoming call", func() bool {
		calls := svc.Snapshot().Calls
		return len(calls) == 1 && calls[0].Incoming
	})
	return start
}

func TestAnswerAfterAnsweredCall(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		svc, fake := voiceReadyService(t, Options{})
		ringAndAnswer := func(number string) {
			t.Helper()
			fake.ring(modem.Call{ID: 5, Incoming: true, State: modem.CallIncoming, Number: number})
			waitFor(t, "incoming call", func() bool {
				calls := svc.Snapshot().Calls
				return len(calls) == 1 && calls[0].Incoming && calls[0].Number == number
			})
			if err := svc.Answer(t.Context()); err != nil {
				t.Fatal(err)
			}
		}
		ringAndAnswer("10086")
		waitFor(t, "audio active", func() bool { return svc.Snapshot().Audio.Active })

		start := time.Now()
		hangupAndWait(t, svc)
		ringAndAnswer("10010")
		if elapsed := time.Since(start); elapsed < 12*time.Second || elapsed >= 13*time.Second {
			t.Errorf("answer after answered call took %s, want at least 12s and less than 13s", elapsed)
		}
		wantCommandCount(t, fake, "ATA", 2)
	})
}

func TestAnswerWaitsForVoiceRecovery(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const recovery = 12 * time.Second
		svc, fake := voiceReadyService(t, Options{VoiceRecovery: recovery})
		start := ringAfterAudio(t, svc, fake)
		if err := svc.Answer(t.Context()); err != nil {
			t.Fatal(err)
		}
		if elapsed := time.Since(start); elapsed < recovery {
			t.Errorf("answer returned after %s, want at least %s", elapsed, recovery)
		}
		if !fake.saw("ATA") {
			t.Error("answer did not reach the modem")
		}
		const note = "后自动接听"
		_, count, err := svc.store.ListEvents(t.Context(), store.EventFilter{Query: note}, 1, 0)
		if err != nil {
			t.Fatal(err)
		}
		if count != 1 {
			t.Errorf("found %d events containing %q, want 1", count, note)
		}
	})
}

func TestAnswerWithAssistantWaits(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const recovery = 12 * time.Second
		ai := &fakeAssistant{delay: time.Hour, done: make(chan struct{})}
		svc, fake := voiceReadyService(t, Options{VoiceRecovery: recovery, Assistant: ai})
		start := ringAfterAudio(t, svc, fake)
		if err := svc.AnswerWithAssistant(t.Context()); err != nil {
			t.Fatal(err)
		}
		if elapsed := time.Since(start); elapsed < recovery {
			t.Errorf("assistant answer returned after %s, want at least %s", elapsed, recovery)
		}
		if !fake.saw("ATA") {
			t.Error("assistant answer did not reach the modem")
		}
		select {
		case <-ai.done:
		case <-time.After(4 * time.Second):
			t.Fatal("assistant did not finish handling the call")
		}
	})
}

func TestAnswerWaitEndsWithTheCall(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		svc, fake := voiceReadyService(t, Options{VoiceRecovery: time.Minute})
		ringAfterAudio(t, svc, fake)
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		defer cancel()
		start := time.Now()
		done := make(chan error, 1)
		go func() { done <- svc.Answer(ctx) }()
		time.Sleep(100 * time.Millisecond)
		fake.set(func(f *healthModem) { f.calls = nil })
		err := <-done
		if elapsed := time.Since(start); elapsed >= 4*time.Second {
			t.Errorf("answer returned after %s, want less than four seconds", elapsed)
		}
		if err == nil || errors.Is(err, context.DeadlineExceeded) || err.Error() != "没有正在响铃的来电" {
			t.Errorf("answer returned %v, want 没有正在响铃的来电", err)
		}
		if fake.saw("ATA") {
			t.Error("answer reached the modem for a call that stopped ringing")
		}
	})
}

func TestAnswerWaitCanBeCanceled(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		svc, fake := voiceReadyService(t, Options{VoiceRecovery: time.Minute})
		ringAfterAudio(t, svc, fake)
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		timer := time.AfterFunc(100*time.Millisecond, cancel)
		defer timer.Stop()
		start := time.Now()
		err := svc.Answer(ctx)
		if elapsed := time.Since(start); elapsed >= time.Second {
			t.Errorf("canceled answer returned after %s, want less than one second", elapsed)
		}
		if !errors.Is(err, context.Canceled) {
			t.Errorf("answer returned %v, want context.Canceled", err)
		}
		if fake.saw("ATA") {
			t.Error("canceled answer reached the modem")
		}
		const note = "模组的通话声音还没准备好，约 60 秒后自动接听"
		_, count, err := svc.store.ListEvents(t.Context(), store.EventFilter{Query: note}, 1, 0)
		if err != nil {
			t.Fatal(err)
		}
		if count != 1 {
			t.Errorf("found %d events containing %q, want 1", count, note)
		}
	})
}

func TestAnswerWaitEndsWithAnotherCall(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		svc, fake := voiceReadyService(t, Options{VoiceRecovery: time.Minute})
		ringAfterAudio(t, svc, fake)
		done := make(chan error, 1)
		go func() { done <- svc.Answer(t.Context()) }()
		synctest.Wait() // the pickup is waiting for the original call
		fake.ring(modem.Call{ID: 6, Incoming: true, State: modem.CallIncoming, Number: "10000"})
		if err := <-done; err == nil || err.Error() != "没有正在响铃的来电" {
			t.Errorf("answer returned %v, want 没有正在响铃的来电", err)
		}
		if fake.saw("ATA") {
			t.Error("answer reached the modem for the replacement call")
		}
	})
}

func TestAnswerWithoutRingingCall(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		svc, fake := voiceReadyService(t, Options{VoiceRecovery: time.Minute})
		if err := svc.Answer(t.Context()); err == nil || err.Error() != "没有正在响铃的来电" {
			t.Errorf("answer returned %v, want 没有正在响铃的来电", err)
		}
		if fake.saw("ATA") {
			t.Error("answer reached an idle modem")
		}
	})
}

func TestPickupAfterWaitingCall(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const recovery = 12 * time.Second
		svc, fake := voiceReadyService(t, Options{VoiceRecovery: recovery})
		dialWithAudio(t, svc, "10086")
		fake.set(func(f *healthModem) { f.calls[0].State = modem.CallActive })
		waitFor(t, "outgoing call answered", func() bool {
			calls := svc.Snapshot().Calls
			return len(calls) == 1 && !calls[0].AnsweredAt.IsZero()
		})
		waiting := modem.Call{ID: 5, Incoming: true, State: modem.CallWaiting, Number: "10010"}
		fake.set(func(f *healthModem) { f.calls = append(f.calls, waiting) })
		waitFor(t, "second call waiting", func() bool {
			calls := svc.Snapshot().Calls
			return len(calls) == 2 && (calls[0].State == modem.CallWaiting || calls[1].State == modem.CallWaiting)
		})
		time.Sleep(5 * time.Second)
		ended := time.Now()
		waiting.State = modem.CallIncoming
		fake.set(func(f *healthModem) { f.calls = []modem.Call{waiting} })
		waitFor(t, "only the incoming call remains", func() bool {
			calls := svc.Snapshot().Calls
			return len(calls) == 1 && calls[0].ID == waiting.ID && calls[0].State == modem.CallIncoming
		})
		done := make(chan error, 1)
		go func() { done <- svc.Answer(t.Context()) }()
		select {
		case err := <-done:
			t.Fatalf("answer returned %v after %s, want at least %s", err, time.Since(ended), recovery)
		case <-time.After(time.Until(ended.Add(recovery - time.Millisecond))):
		}
		if fake.saw("ATA") {
			t.Error("ATA reached the modem before recovery")
		}
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		if elapsed := time.Since(ended); elapsed < recovery {
			t.Errorf("answer returned after %s, want at least %s", elapsed, recovery)
		}
		if !fake.saw("ATA") {
			t.Error("waiting call was never answered")
		}
	})
}

func TestPickupAtOnce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		svc, fake := voiceReadyService(t, Options{VoiceRecovery: 12 * time.Second})
		fake.ring(modem.Call{ID: 5, Incoming: true, State: modem.CallIncoming, Number: "10010"})
		waitFor(t, "incoming call", func() bool { return len(svc.Snapshot().Calls) == 1 })
		synctest.Wait() // finish processing RING and +CLIP before the click
		fake.set(func(f *healthModem) { f.commands = nil })
		if err := svc.Answer(t.Context()); err != nil {
			t.Fatal(err)
		}
		fake.set(func(f *healthModem) {
			if len(f.commands) == 0 || f.commands[0] != "ATA" {
				t.Errorf("commands after click = %v, want ATA first", f.commands)
			}
		})
	})
}

// pickupAssistant needs no audio when testing the automatic pickup time.
type pickupAssistant struct{ fakeAssistant }

func (*pickupAssistant) Handle(context.Context, *AssistantCall) {}

func TestAssistantWaitsForVoiceRecovery(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const recovery = time.Minute
		ai := &pickupAssistant{}
		svc, fake := voiceReadyService(t, Options{VoiceRecovery: recovery, Assistant: ai})
		start := ringAfterAudio(t, svc, fake)
		if at := svc.Snapshot().Assistant.AnswerAt; at.Before(start.Add(recovery)) {
			t.Errorf("scheduled answer at %v, want %v or later", at, start.Add(recovery))
		}
		time.Sleep(1500 * time.Millisecond)
		if fake.saw("ATA") {
			t.Fatal("assistant answered during voice recovery")
		}
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		timer := time.AfterFunc(100*time.Millisecond, cancel)
		defer timer.Stop()
		if err := svc.Answer(ctx); !errors.Is(err, context.Canceled) {
			t.Errorf("answer returned %v, want context.Canceled", err)
		}
		if at := svc.Snapshot().Assistant.AnswerAt; !at.IsZero() {
			t.Errorf("assistant still scheduled to answer at %v after manual answer request", at)
		}
		time.Sleep(recovery)
		if fake.saw("ATA") {
			t.Error("assistant picked up after the manual answer request")
		}
	})
}
