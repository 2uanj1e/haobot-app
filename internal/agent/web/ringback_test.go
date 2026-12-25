package web

import (
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/f0rmatting/haobot/internal/agent/hostvoice"
	"github.com/f0rmatting/haobot/internal/agent/modem"
	"github.com/f0rmatting/haobot/internal/agent/opus"
	"github.com/f0rmatting/haobot/internal/agent/pcm"
	"github.com/f0rmatting/haobot/internal/agent/service"
	"github.com/f0rmatting/haobot/internal/agent/simmodem"
	"github.com/f0rmatting/haobot/internal/agent/transport"
)

// The simulated network sends 183 and 180 but no RTP until we answer.
// Listen on the paired app's socket, including across a busy first attempt.
func TestHostRingbackAtPhone(t *testing.T) {
	s, d := phoneCallServer(t, func(o *service.Options) {
		simmodem.Default.Device("sim0").SetRebootTime(300 * time.Millisecond)
		o.PollInterval = time.Second
		o.HostVoice = hostvoice.Factory(slog.New(slog.DiscardHandler), hostvoice.High)
		o.VoiceChoice = func(context.Context, string, transport.Config) (service.VoiceChoice, error) {
			return service.VoiceChoice{Host: true}, nil
		}
	})
	svc := s.Devices.Device(d.IMEI())
	for start := time.Now(); ; time.Sleep(20 * time.Millisecond) {
		if svc = s.Devices.Device(d.IMEI()); svc != nil {
			if hv := svc.Snapshot().HostVoice; hv != nil && hv.Registered {
				break
			}
		}
		if time.Since(start) > 30*time.Second {
			t.Fatal("IMS registration timed out")
		}
	}
	core := simmodem.Default.Core()
	handler := s.Handler()
	srv := httptest.NewServer(handler)
	defer srv.Close()
	path := "/api/devices/" + d.IMEI() + "/call/"
	for _, action := range []string{"dial", "redial"} {
		t.Run(action, func(t *testing.T) {
			awaitCall(t, func() bool { return len(svc.Snapshot().Calls) == 0 })
			rate, query := pcm.Wide, "?rate=16000"
			if action == "redial" {
				if err := core.BusyFor(d.Number(), 1); err != nil {
					t.Fatal(err)
				}
			} else if opus.Available {
				rate, query = pcm.Full, query+"&codec=opus"
			}
			h := http.Header{}
			h.Set("Content-Type", "application/json")
			h.Set("Authorization", "Bearer test-phone")
			h.Set("X-Call-Operation", "ringback-"+action)
			h.Set("X-Call-Stream", "app")
			h.Set("X-Call-State", "dial")
			post := func(name, body string) {
				t.Helper()
				req := httptest.NewRequestWithContext(t.Context(), "POST", path+name, strings.NewReader(body))
				req.Header = h.Clone()
				res := httptest.NewRecorder()
				handler.ServeHTTP(res, req)
				if res.Code != 200 {
					t.Fatalf("%s: %d %s", name, res.Code, res.Body)
				}
			}
			post(action, `{"to":"1230000"}`) // suffix 0000 waits for an explicit answer
			awaitCall(t, func() bool { return len(svc.Snapshot().Calls) == 1 })
			h.Set("X-Call-Generation", svc.Snapshot().Calls[0].Generation)
			h.Set("X-Call-State", "owned")
			defer post("hangup", "{}")
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			ws, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(srv.URL, "http")+path+"audio"+query, &websocket.DialOptions{HTTPHeader: h})
			if err != nil {
				t.Fatal(err)
			}
			defer ws.CloseNow()
			client := audioClient{ws: ws, rate: rate}
			// A 100 ms window separates the local 450 Hz from the simulated
			// phone's 440 Hz. Single 20 ms frames cannot distinguish them.
			hear := func(want, reject float64) {
				t.Helper()
				var peak float64
				for range 30 {
					var p []byte
					for range 5 {
						f, err := client.read(ctx)
						if err != nil || len(f) != pcm.FrameBytes(rate) {
							t.Fatalf("waiting for %.0f Hz: %d bytes, %v", want, len(f), err)
						}
						p = append(p, f...)
					}
					got, other := level(p, want, rate), level(p, reject, rate)
					peak = max(peak, got)
					if got > 500 && other < got/5 {
						t.Logf("%.0f Hz at %.0f, %.0f Hz at %.0f", want, got, reject, other)
						return
					}
				}
				t.Fatalf("no clean %.0f Hz in 3 s of audio, peak %.0f", want, peak)
			}
			hear(450, 440)
			calls := svc.Snapshot().Calls
			if len(calls) != 1 || calls[0].State != modem.CallAlerting || !calls[0].AnsweredAt.IsZero() {
				t.Fatalf("ringback outside alerting: %+v", calls)
			}
			if action == "redial" && (calls[0].Redial == nil || calls[0].Redial.Attempt != 2) {
				t.Fatal("no ringback on the second attempt")
			}
			if err := core.Answer(d.Number()); err != nil {
				t.Fatal(err)
			}
			hear(440, 450)
			awaitCall(t, func() bool {
				c := svc.Snapshot().Calls
				return len(c) == 1 && c[0].State == modem.CallActive
			})
		})
	}
}
