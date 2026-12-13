package service

import (
	"context"
	"io"
	"net"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/f0rmatting/haobot/internal/agent/modem"
	"github.com/f0rmatting/haobot/internal/agent/store"
)

func dialAudioTestCall(t *testing.T, opts Options) (*Service, *store.Store, *healthModem) {
	t.Helper()
	svc, st, fake, done := healthService(t, opts)
	t.Cleanup(func() {
		defer func() {
			fake.device.Close()
			<-done
		}()
		if len(svc.Snapshot().Calls) > 0 {
			if err := svc.Hangup(context.Background()); err != nil {
				t.Error(err)
			}
		}
		waitFor(t, "audio bridge to stop", func() bool { return !svc.Snapshot().Audio.Active })
	})
	if err := svc.Dial(t.Context(), "10086"); err != nil {
		t.Fatal(err)
	}
	return svc, st, fake
}

func TestDialOpensAudioAtOnce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		peer, port := net.Pipe()
		t.Cleanup(func() { peer.Close(); port.Close() })
		var opens atomic.Int32
		svc, _, _ := dialAudioTestCall(t, Options{OpenAudio: func() (io.ReadWriteCloser, error) {
			opens.Add(1)
			startDownlink(t, peer, make([]byte, audioFrame))
			return port, nil
		}})

		deadline := time.Now().Add(500 * time.Millisecond)
		for opens.Load() == 0 && time.Now().Before(deadline) {
			time.Sleep(5 * time.Millisecond)
		}
		if opens.Load() == 0 {
			t.Fatal("OpenAudio was not called within 500 ms of Dial")
		}
		if err := peer.SetReadDeadline(deadline); err != nil {
			t.Fatal(err)
		}
		var frame [320]byte
		if _, err := io.ReadFull(peer, frame[:]); err != nil {
			t.Fatalf("reading the first 320-byte uplink frame: %v", err)
		}
		if n := opens.Load(); n != 1 {
			t.Fatalf("OpenAudio called %d times, want 1", n)
		}
		if calls := svc.Snapshot().Calls; len(calls) != 1 || calls[0].State != modem.CallAlerting {
			t.Fatalf("calls after first frame = %+v, want one alerting call", calls)
		}
	})
}

func TestOutgoingCallRecording(t *testing.T) {
	for _, name := range []string{"answered", "unanswered"} {
		testRecording := func(t *testing.T) {
			ctx := t.Context()
			dir := t.TempDir()
			peer, port := net.Pipe()
			t.Cleanup(func() { peer.Close(); port.Close() })
			svc, st, fake := dialAudioTestCall(t, Options{
				OpenAudio: func() (io.ReadWriteCloser, error) {
					startDownlink(t, peer, make([]byte, audioFrame))
					return port, nil
				},
				RecordingDir:  dir,
				KeepRecording: func(context.Context, string, bool) bool { return true },
			})
			calls := svc.Snapshot().Calls
			if len(calls) != 1 || calls[0].RecordID == 0 {
				t.Fatalf("missing dialed call record: %+v", calls)
			}
			record := func() store.CallRecord {
				t.Helper()
				c, err := st.GetCall(ctx, calls[0].RecordID)
				if err != nil {
					t.Fatal(err)
				}
				return c
			}
			status := store.CallCanceled
			if name == "answered" {
				fake.set(func(f *healthModem) { f.calls[0].State = modem.CallActive })
				if _, err := io.WriteString(fake.device, "\r\n+QIND: \"ccinfo\",3,0,0,0,0,\"10086\",129\r\n"); err != nil {
					t.Fatal(err)
				}
				waitFor(t, "answer reported by CLCC", func() bool {
					c := svc.Snapshot().Calls
					return len(c) == 1 && c[0].State == modem.CallActive
				})
				status = store.CallCompleted
			}

			// Drain the pacer's frames long enough to pass the minimum WAV duration.
			if err := peer.SetReadDeadline(time.Now().Add(3 * time.Second)); err != nil {
				t.Fatal(err)
			}
			var frame [320]byte
			for until := time.Now().Add(1500 * time.Millisecond); time.Now().Before(until); {
				if _, err := io.ReadFull(peer, frame[:]); err != nil {
					t.Fatal(err)
				}
			}
			if err := svc.Hangup(ctx); err != nil {
				t.Fatal(err)
			}
			waitFor(t, "finished call record and stopped audio bridge", func() bool {
				return !record().EndedAt.IsZero() && !svc.Snapshot().Audio.Active
			})
			if got := record().Status; got != status {
				t.Fatalf("call status = %q, want %q", got, status)
			}
			if name == "answered" {
				waitFor(t, "nonempty Recording on answered call", func() bool { return record().Recording != "" })
				info, err := os.Stat(filepath.Join(dir, record().Recording))
				if err != nil {
					t.Fatal(err)
				}
				if !info.Mode().IsRegular() {
					t.Fatal("recording path does not point to a file")
				}
				return
			}

			until := time.Now().Add(300 * time.Millisecond)
			for {
				entries, err := os.ReadDir(dir)
				if err != nil {
					t.Fatal(err)
				}
				if len(entries) != 0 {
					t.Fatalf("unanswered call left recording files: %v", entries)
				}
				if !time.Now().Before(until) {
					break
				}
				time.Sleep(10 * time.Millisecond)
			}
			if got := record().Recording; got != "" {
				t.Fatalf("unanswered call Recording = %q, want empty", got)
			}
		}
		t.Run(name, func(t *testing.T) { synctest.Test(t, testRecording) })
	}
}
