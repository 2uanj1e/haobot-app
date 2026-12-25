package web

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"log/slog"
	"math"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/f0rmatting/haobot/internal/agent/assistant"
	"github.com/f0rmatting/haobot/internal/agent/classify"
	"github.com/f0rmatting/haobot/internal/agent/hostvoice"
	"github.com/f0rmatting/haobot/internal/agent/media"
	"github.com/f0rmatting/haobot/internal/agent/pcm"
	"github.com/f0rmatting/haobot/internal/agent/service"
	"github.com/f0rmatting/haobot/internal/agent/simims"
	"github.com/f0rmatting/haobot/internal/agent/simmodem"
	"github.com/f0rmatting/haobot/internal/agent/transport"
)

// oneLineModel takes the formats it is said to, says one line and hangs up. It
// keeps what it was asked for.
type oneLineModel struct {
	takes func(in, out int) bool

	mu    sync.Mutex
	asked [][2]int
}

func (m *oneLineModel) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	ws, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	defer ws.CloseNow()
	send := func(e map[string]any) {
		data, _ := json.Marshal(e)
		ws.Write(r.Context(), websocket.MessageText, data)
	}
	out := 0
	for {
		_, data, err := ws.Read(r.Context())
		if err != nil {
			return
		}
		var e struct {
			Type    string
			Session struct {
				Audio *struct {
					Input, Output struct {
						Format struct {
							Rate int `json:"sample_rate"`
						}
					}
				}
			}
		}
		if json.Unmarshal(data, &e) != nil {
			return
		}
		switch a := e.Session.Audio; {
		case e.Type == "session.update" && a != nil:
			in := a.Input.Format.Rate
			out = a.Output.Format.Rate
			m.mu.Lock()
			m.asked = append(m.asked, [2]int{in, out})
			m.mu.Unlock()
			if !m.takes(in, out) {
				send(map[string]any{"type": "error", "error": map[string]any{"message": "unsupported sample_rate"}})
				continue
			}
			var echo map[string]any
			json.Unmarshal(data, &echo)
			send(map[string]any{"type": "session.updated", "session": echo["session"]})
		case e.Type == "response.create":
			x := make([]int16, out)
			for i := range x {
				x[i] = int16(8000 * math.Sin(2*math.Pi*440*float64(i)/float64(out)))
			}
			send(map[string]any{"type": "response.created"})
			send(map[string]any{"type": "response.audio.delta", "delta": base64.StdEncoding.EncodeToString(pcm.Encode(x))})
			send(map[string]any{"type": "response.audio.done"})
			send(map[string]any{"type": "response.audio_transcript.done", "transcript": "再见"})
			send(map[string]any{"type": "response.function_call_arguments.done", "name": "end_call", "call_id": "1", "arguments": "{}"})
			send(map[string]any{"type": "response.done", "response": map[string]any{}})
		}
	}
}

// Only in an EVS call does the assistant ask its model for 24 kHz, and it knows
// that before the call is answered.
func TestAssistantFormatOfACall(t *testing.T) {
	if _, err := media.EVSReady(pcm.Full); err != nil {
		t.Skip(err)
	}
	all := func(int, int) bool { return true }
	for _, c := range []struct {
		name  string
		phone simims.EVSUse
		takes func(in, out int) bool
		asked [][2]int
		codec string
	}{
		{"EVS", simims.EVSByPhone, all, [][2]int{{16000, 24000}}, "EVS"},
		{"EVS, a model without 24 kHz", simims.EVSByPhone, func(_, out int) bool { return out != 24000 }, [][2]int{{16000, 24000}, {16000, 16000}}, "EVS"},
		{"AMR-WB", simims.NoEVS, all, [][2]int{{16000, 16000}}, "AMR-WB"},
	} {
		t.Run(c.name, func(t *testing.T) {
			model := &oneLineModel{takes: c.takes}
			srv := httptest.NewServer(model)
			defer srv.Close()
			cfg := assistant.DefaultConfig()
			cfg.Enabled, cfg.RingDelaySec, cfg.URL = true, 1, "ws"+strings.TrimPrefix(srv.URL, "http")
			s, d := phoneCallServer(t, func(o *service.Options) {
				simmodem.Default.Device("sim0").SetRebootTime(300 * time.Millisecond)
				o.PollInterval = time.Second
				o.HostVoice = hostvoice.Factory(slog.New(slog.DiscardHandler), hostvoice.EVS)
				o.VoiceChoice = func(context.Context, string, transport.Config) (service.VoiceChoice, error) {
					return service.VoiceChoice{Host: true}, nil
				}
				o.Assistant = &assistant.Agent{
					Config: func(context.Context) (assistant.Config, error) { return cfg, nil },
					LLM: func(context.Context) (classify.Config, error) {
						return classify.Config{Provider: classify.ProviderOpenAI, APIKey: "sk-test"}, nil
					},
					Log: slog.New(slog.DiscardHandler),
				}
			})
			within := func(what string, ok func() bool) {
				t.Helper()
				for start := time.Now(); !ok(); time.Sleep(20 * time.Millisecond) {
					if time.Since(start) > 30*time.Second {
						t.Fatal("waited too long for " + what)
					}
				}
			}
			within("the registration", func() bool {
				svc := s.Devices.Device(d.IMEI())
				return svc != nil && svc.Snapshot().HostVoice != nil && svc.Snapshot().HostVoice.Registered
			})
			simmodem.Default.Core().SetEVS(c.phone)
			if err := simmodem.Default.Core().Invite(d.Number(), "10010"); err != nil {
				t.Fatal(err)
			}
			var note struct {
				Usage assistant.Usage `json:"usage"`
			}
			within("the note", func() bool {
				calls, _, err := s.Store.ListCalls(t.Context(), "", "", 1, 0)
				if err != nil || len(calls) != 1 || calls[0].Summary == "" {
					return false
				}
				if calls[0].Codec != c.codec {
					t.Errorf("the call came in %q", calls[0].Codec)
				}
				return json.Unmarshal([]byte(calls[0].Summary), &note) == nil
			})
			model.mu.Lock()
			defer model.mu.Unlock()
			if !slices.Equal(model.asked, c.asked) {
				t.Errorf("it asked for %v, want %v", model.asked, c.asked)
			}
			if want := c.asked[len(c.asked)-1]; !strings.Contains(note.Usage.Format, "输出 "+map[int]string{16000: "16000", 24000: "24000"}[want[1]]) || note.Usage.Replies != 1 {
				t.Errorf("the note says %+v", note.Usage)
			}
		})
	}
}
