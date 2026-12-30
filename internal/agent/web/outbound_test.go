package web

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/f0rmatting/haobot/internal/agent/assistant"
	"github.com/f0rmatting/haobot/internal/agent/classify"
	"github.com/f0rmatting/haobot/internal/agent/hostvoice"
	"github.com/f0rmatting/haobot/internal/agent/service"
	"github.com/f0rmatting/haobot/internal/agent/simmodem"
	"github.com/f0rmatting/haobot/internal/agent/transport"
)

// End to end through the paired app routes, audio socket, simulated modem,
// real queue listener and a local stand-in for the recognition provider.
func TestOutboundAssistance(t *testing.T) {
	t.Run("module", func(t *testing.T) { testOutbound(t, false) })
	t.Run("host", func(t *testing.T) { testOutbound(t, true) })
}

func testOutbound(t *testing.T, host bool) {
	var recognitionSessions atomic.Int32
	closed := make(chan struct{}, 1)
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		recognitionSessions.Add(1)
		defer func() {
			select {
			case closed <- struct{}{}:
			default:
			}
		}()
		defer ws.CloseNow()
		if r.URL.Query().Get("model") != "qwen3-asr-flash-realtime" {
			t.Error("unexpected model")
			return
		}
		ctx := r.Context()
		frames, answered, at := 0, 0, time.Now() // the frame last answered, and when
		for {
			_, raw, err := ws.Read(ctx)
			if err != nil {
				return
			}
			var req struct {
				Type string `json:"type"`
			}
			if json.Unmarshal(raw, &req) != nil {
				return
			}
			var reply string
			switch req.Type {
			case "session.update":
				if !host {
					// A real handshake can outlast the former 150-frame buffer.
					time.Sleep(3400 * time.Millisecond)
				}
				reply = `{"type":"session.updated"}`
			case "input_audio_buffer.append":
				frames++
				switch frames {
				case 1:
					reply = `{"type":"conversation.item.input_audio_transcription.completed","item_id":"a","transcript":"当前所有坐席均忙，如需继续等待请按一。"}`
				case 2: // the first event arrives twice
					reply = `{"type":"conversation.item.input_audio_transcription.completed","item_id":"a","transcript":"当前所有坐席均忙，如需继续等待请按一。"}`
				case 3: // explicit rephrasing in the same announcement
					reply = `{"type":"conversation.item.input_audio_transcription.completed","item_id":"a2","transcript":"重复一遍，请按1。"}`
				case 18: // a fresh instruction for the same key
					reply = `{"type":"conversation.item.input_audio_transcription.completed","item_id":"b","transcript":"如需继续等待请按一。"}`
				case 34: // split utterance, different key
					reply = `{"type":"conversation.item.input_audio_transcription.completed","item_id":"c","transcript":"如需继续等待，"}`
				case 35:
					reply = `{"type":"conversation.item.input_audio_transcription.completed","item_id":"c2","transcript":"请按7。"}`
				case 50:
					reply = `{"type":"conversation.item.input_audio_transcription.completed","item_id":"d","transcript":"您好，这里是人工客服，我是工号三五七，请问有什么可以帮您？"}`
				}
			default:
				t.Errorf("unexpected event %q", req.Type)
				return
			}
			if reply == "" {
				continue
			}
			if frames > 0 { // of 100 ms, though a slow machine sends many at once
				time.Sleep(time.Until(at.Add(time.Duration(frames-answered) * 100 * time.Millisecond)))
				answered, at = frames, time.Now()
			}
			if ws.Write(ctx, websocket.MessageText, []byte(reply)) != nil {
				return
			}
		}
	}))
	defer model.Close()
	s, d := phoneCallServer(t, func(o *service.Options) {
		if host {
			simmodem.Default.Device("sim0").SetRebootTime(300 * time.Millisecond)
			o.PollInterval = time.Second
			o.HostVoice = hostvoice.Factory(slog.New(slog.DiscardHandler), hostvoice.High)
			o.VoiceChoice = func(context.Context, string, transport.Config) (service.VoiceChoice, error) {
				return service.VoiceChoice{Host: true}, nil
			}
		}
		o.Queue = &assistant.Agent{
			Config: func(context.Context) (assistant.Config, error) {
				return assistant.Config{APIKey: "test", URL: "ws" + strings.TrimPrefix(model.URL, "http")}, nil
			},
			LLM: func(context.Context) (classify.Config, error) { return classify.Config{}, nil },
		}
	})
	svc := s.Devices.Device(d.IMEI())
	attempts := 2
	if host {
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
		attempts = 9
		if err := simmodem.Default.Core().BusyFor(d.Number(), attempts-1); err != nil {
			t.Fatal(err)
		}
	}
	path := "/api/devices/" + d.IMEI() + "/call/"
	h := http.Header{}
	h.Set("Content-Type", "application/json")
	h.Set("Authorization", "Bearer test-phone")
	h.Set("X-Call-Stream", "app")
	h.Set("X-Call-State", "dial")
	h.Set("X-Call-Operation", "outbound")
	post := func(action, body string, want int) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest("POST", path+action, strings.NewReader(body))
		req.Header = h.Clone()
		res := httptest.NewRecorder()
		s.Handler().ServeHTTP(res, req)
		if res.Code != want {
			t.Fatalf("%s: %d", action, res.Code)
		}
		return res
	}
	post("redial", `{"to":"1230000"}`, 200)
	c := svc.Snapshot().Calls[0]
	if c.Redial == nil || c.Redial.Attempt != 1 {
		t.Fatal("no progress")
	}
	h.Set("X-Call-State", "owned")
	h.Set("X-Call-Generation", c.Generation)
	srv := httptest.NewServer(s.Handler())
	defer srv.Close()
	ws, _, err := websocket.Dial(t.Context(), "ws"+strings.TrimPrefix(srv.URL, "http")+path+"audio", &websocket.DialOptions{HTTPHeader: h})
	if err != nil {
		t.Fatal(err)
	}
	defer ws.CloseNow()
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	go func() {
		for {
			if _, _, err := ws.Read(ctx); err != nil {
				return
			}
		}
	}()
	awaitCall(t, func() bool { return svc.Snapshot().Audio.Listeners == 1 })
	if !host {
		if err := d.RemoteHangup(); err != nil {
			t.Fatal(err)
		}
	}
	awaitCall(t, func() bool {
		x := svc.Snapshot().Calls
		return len(x) == 1 && x[0].Redial != nil && x[0].Redial.Attempt == attempts
	})
	if host {
		awaitCall(t, func() bool { return simmodem.Default.Core().Answer(d.Number()) == nil })
	} else if err := d.RemoteAnswer(); err != nil {
		t.Fatal(err)
	}
	awaitCall(t, func() bool { return svc.Snapshot().Audio.Active && !svc.Snapshot().Calls[0].AnsweredAt.IsZero() })
	post("queue", `{}`, 400)
	h.Set("X-Call-Stream", "wrong")
	post("queue", `{"enabled":true}`, 422)
	if recognitionSessions.Load() != 0 {
		t.Fatal("listening before owner opt-in")
	}
	h.Set("X-Call-Stream", "app")
	post("queue/replay", "{}", 422)
	post("queue", `{"enabled":true,"initialKey":"12"}`, 422)
	post("queue", fmt.Sprintf(`{"enabled":true, "speakOnHuman":%t,"queueRevision":0}`, host), 200)
	awaitCall(t, func() bool { q := svc.Snapshot().Calls[0].Queue; return q != nil && q.State == "waiting" })
	deadline := time.Now().Add(20 * time.Second)
	for {
		q := svc.Snapshot().Calls[0].Queue
		if q != nil && q.State == "human" {
			break
		}
		if q == nil || q.State != "waiting" || time.Now().After(deadline) {
			t.Fatalf("missing handoff: %+v", q)
		}
		time.Sleep(20 * time.Millisecond)
	}
	// The ASR stream closes on a human alert, even before takeover.
	select {
	case <-closed:
	case <-time.After(10 * time.Second):
		t.Fatal("recognizer stayed connected during human alert")
	}
	calls, _ := s.toCallsJSON(svc.Snapshot())
	if len(calls) != 1 || calls[0].Queue.Presses != 3 || calls[0].Queue.LastKey != "7" ||
		calls[0].Generation != c.Generation || calls[0].RecordID == c.RecordID {
		t.Fatalf("wrong result %+v", calls)
	}
	if !calls[0].QueueFeatures || !calls[0].Queue.CanReplay {
		t.Fatal("missing queue capabilities")
	}
	status, _ := json.Marshal(calls)
	if bytes.Contains(status, []byte("三五七")) {
		t.Fatal("text in live status")
	}
	h.Set("X-Call-Stream", "wrong")
	post("queue/replay", "{}", 422)
	h.Set("X-Call-Stream", "app")
	w := post("queue/replay", "{}", 200)
	var replay service.QueueReplay
	if !strings.Contains(w.Header().Get("Cache-Control"), "no-store") || json.Unmarshal(w.Body.Bytes(), &replay) != nil ||
		!strings.Contains(replay.Text, "三五七") || len(replay.Audio) < 44 || string(replay.Audio[:4]) != "RIFF" {
		t.Fatal("missing private WAV/text response")
	}
	hz := int(binary.LittleEndian.Uint32(replay.Audio[24:28]))
	if (hz != 8000 && hz != 16000) || len(replay.Audio) > 8*hz*2+44 {
		t.Fatal("unsafe replay duration")
	}
	if host {
		awaitCall(t, func() bool { return simmodem.Default.Core().DTMF(d.Number()) == "117" })
		if calls[0].Queue.Greeting != "playing" {
			t.Fatal("opted-in greeting not started")
		}
	} else if calls[0].Queue.Greeting != "off" {
		t.Fatal("unrequested greeting")
	}
	if _, count, err := s.Store.ListCalls(ctx, d.IMEI(), "", 1, 0); err != nil || count != attempts {
		t.Fatalf("call log has %d attempts, want %d, err %v", count, attempts, err)
	}
	post("dtmf", `{"key":"3"}`, 422)
	post("queue", `{"enabled":false}`, 200)
	post("queue/replay", "{}", 422)
	post("queue", `{"enabled":true,"queueRevision":0,"speakOnHuman":true}`, 422)
	if svc.Snapshot().Calls[0].QueueRevision != 1 {
		t.Fatal("takeover failed to fence delayed starts")
	}
	if svc.Snapshot().Calls[0].Queue != nil {
		t.Fatal("queue not cleared")
	}
	post("dtmf", `{"key":"3"}`, 200)
	if recognitionSessions.Load() != 1 {
		t.Fatal("unexpected recognition session")
	}
	post("hangup", "{}", 200)
	awaitCall(t, func() bool { return len(svc.Snapshot().Calls) == 0 })
}
