package web

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/f0rmatting/haobot/internal/agent/hostvoice"
	"github.com/f0rmatting/haobot/internal/agent/modem"
	"github.com/f0rmatting/haobot/internal/agent/pcm"
	"github.com/f0rmatting/haobot/internal/agent/service"
	"github.com/f0rmatting/haobot/internal/agent/simmodem"
	"github.com/f0rmatting/haobot/internal/agent/transport"
)

func hostCallServer(t *testing.T) (*Server, *simmodem.Device, *service.Service) {
	t.Helper()
	s, d := phoneCallServer(t, func(o *service.Options) {
		simmodem.Default.Device("sim0").SetRebootTime(300 * time.Millisecond)
		o.PollInterval = time.Second
		o.HostVoice = hostvoice.Factory(slog.New(slog.DiscardHandler), hostvoice.High)
		o.VoiceChoice = func(context.Context, string, transport.Config) (service.VoiceChoice, error) {
			return service.VoiceChoice{Host: true}, nil
		}
	})
	var svc *service.Service
	for start := time.Now(); ; time.Sleep(20 * time.Millisecond) {
		if svc = s.Devices.Device(d.IMEI()); svc != nil {
			if hv := svc.Snapshot().HostVoice; hv != nil && hv.Registered {
				break
			}
		}
		if time.Since(start) > 30*time.Second {
			t.Fatal("host did not register")
		}
	}
	return s, d, svc
}

func postPhoneCall(t *testing.T, s *Server, deviceID, action, gen, state, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequestWithContext(t.Context(), "POST", "/api/devices/"+deviceID+"/call/"+action, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer test-phone")
	req.Header.Set("X-Call-Stream", "phone-1")
	req.Header.Set("X-Call-Generation", gen)
	req.Header.Set("X-Call-State", state)
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, req)
	return w
}

func TestHostCallWaitingAndHoldAPI(t *testing.T) {
	s, d, svc := hostCallServer(t)
	ctl := simmodem.ControlHandler(simmodem.Default)
	invite := func(from string) {
		t.Helper()
		var w *httptest.ResponseRecorder
		// The network lets go of a call that was declined a moment after we do.
		for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(20 * time.Millisecond) {
			req := httptest.NewRequest("POST", "/devices/sim0/call", bytes.NewBufferString(`{"from":"`+from+`"}`))
			req.Host = "127.0.0.1:9082"
			w = httptest.NewRecorder()
			ctl.ServeHTTP(w, req)
			if w.Code != 409 || time.Now().After(deadline) {
				break
			}
		}
		if w.Code != 200 {
			t.Fatalf("invite %s: %d %s", from, w.Code, w.Body)
		}
	}

	invite("13900000002")
	awaitCall(t, func() bool {
		return len(svc.Snapshot().Calls) == 1 && svc.Snapshot().Calls[0].State == modem.CallIncoming
	})
	gen1 := svc.Snapshot().Calls[0].Generation

	// Empty body defaults to hold=true (backward compatibility).
	if w := postPhoneCall(t, s, d.IMEI(), "answer", gen1, "ringing", `{}`); w.Code != 200 {
		t.Fatalf("answer 1: %d %s", w.Code, w.Body)
	}
	awaitCall(t, func() bool {
		return len(svc.Snapshot().Calls) == 1 && svc.Snapshot().Calls[0].State == modem.CallActive
	})

	// Second call arrives as Waiting.
	invite("13900000003")
	awaitCall(t, func() bool {
		return len(svc.Snapshot().Calls) == 2 && svc.Snapshot().Calls[1].State == modem.CallWaiting
	})
	gen2 := svc.Snapshot().Calls[1].Generation

	// Decline waiting call leaves call 1 active.
	w := postPhoneCall(t, s, d.IMEI(), "decline", gen2, "ringing", `{}`)
	if w.Code != 200 {
		t.Fatalf("decline 2: %d %s", w.Code, w.Body)
	}
	var decl struct {
		HandledBy string `json:"handledBy"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &decl); err != nil || decl.HandledBy != "rejected" {
		t.Fatalf("decline reply: %s", w.Body)
	}
	awaitCall(t, func() bool {
		return len(svc.Snapshot().Calls) == 1 && svc.Snapshot().Calls[0].Generation == gen1 && svc.Snapshot().Calls[0].State == modem.CallActive
	})

	// Another waiting call: Hold & Accept.
	invite("13900000004")
	awaitCall(t, func() bool {
		return len(svc.Snapshot().Calls) == 2 && svc.Snapshot().Calls[1].State == modem.CallWaiting
	})
	gen3 := svc.Snapshot().Calls[1].Generation
	// A page has to answer first and open the sound of the call after that.
	listen := func(gen string) error {
		l, err := svc.AttachCallAudio(service.CallTarget{Phone: svc.Snapshot().Calls[0].Owner.Phone, Stream: "phone-1", Generation: gen, State: "owned"}, pcm.Wide)
		if err == nil {
			l.Close()
		}
		return err
	}
	if listen(gen3) == nil {
		t.Error("a call still waiting took the sound")
	}
	if w := postPhoneCall(t, s, d.IMEI(), "answer", gen3, "ringing", `{"hold":true}`); w.Code != 200 {
		t.Fatalf("hold & accept: %d %s", w.Code, w.Body)
	}
	awaitCall(t, func() bool {
		c := svc.Snapshot().Calls
		return len(c) == 2 && c[0].Generation == gen1 && c[0].State == modem.CallHeld && c[1].Generation == gen3 && c[1].State == modem.CallActive
	})
	if err := listen(gen3); err != nil {
		t.Error("no sound after the answer:", err)
	}
	if listen(gen1) == nil {
		t.Error("a call on hold took the sound")
	}

	// Swap back via POST /call/hold {"held":false} on held call 1.
	if w := postPhoneCall(t, s, d.IMEI(), "hold", gen1, "owned", `{"held":false}`); w.Code != 200 {
		t.Fatalf("resume 1: %d %s", w.Code, w.Body)
	}
	awaitCall(t, func() bool {
		c := svc.Snapshot().Calls
		return len(c) == 2 && c[0].Generation == gen1 && c[0].State == modem.CallActive && c[1].Generation == gen3 && c[1].State == modem.CallHeld
	})

	// Hang up only held call 3 leaves call 1 active.
	if w := postPhoneCall(t, s, d.IMEI(), "hangup", gen3, "owned", `{}`); w.Code != 200 {
		t.Fatalf("hangup 3: %d %s", w.Code, w.Body)
	}
	awaitCall(t, func() bool {
		return len(svc.Snapshot().Calls) == 1 && svc.Snapshot().Calls[0].Generation == gen1 && svc.Snapshot().Calls[0].State == modem.CallActive
	})

	// Lone call hold and End & Accept with a new waiting call.
	if w := postPhoneCall(t, s, d.IMEI(), "hold", gen1, "owned", `{"held":true}`); w.Code != 200 {
		t.Fatalf("hold lone: %d %s", w.Code, w.Body)
	}
	awaitCall(t, func() bool { return len(svc.Snapshot().Calls) == 1 && svc.Snapshot().Calls[0].State == modem.CallHeld })

	invite("13900000005")
	awaitCall(t, func() bool {
		return len(svc.Snapshot().Calls) == 2 && svc.Snapshot().Calls[1].State == modem.CallWaiting
	})
	gen4 := svc.Snapshot().Calls[1].Generation
	if w := postPhoneCall(t, s, d.IMEI(), "answer", gen4, "ringing", `{"hold":false}`); w.Code != 200 {
		t.Fatalf("end & accept: %d %s", w.Code, w.Body)
	}
	awaitCall(t, func() bool {
		return len(svc.Snapshot().Calls) == 1 && svc.Snapshot().Calls[0].Generation == gen4 && svc.Snapshot().Calls[0].State == modem.CallActive
	})

	// Clean up.
	if w := postPhoneCall(t, s, d.IMEI(), "hangup", gen4, "owned", `{}`); w.Code != 200 {
		t.Fatalf("hangup 4: %d %s", w.Code, w.Body)
	}
	awaitCall(t, func() bool { return len(svc.Snapshot().Calls) == 0 })
}
