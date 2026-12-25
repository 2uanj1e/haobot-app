package web

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"math"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/f0rmatting/haobot/internal/agent/assistant"
	"github.com/f0rmatting/haobot/internal/agent/hostvoice"
	"github.com/f0rmatting/haobot/internal/agent/media"
	"github.com/f0rmatting/haobot/internal/agent/opus"
	"github.com/f0rmatting/haobot/internal/agent/pcm"
	"github.com/f0rmatting/haobot/internal/agent/service"
	"github.com/f0rmatting/haobot/internal/agent/simims"
	"github.com/f0rmatting/haobot/internal/agent/simmodem"
	"github.com/f0rmatting/haobot/internal/agent/transport"
)

// level is the amplitude of one frequency in p.
func level(p []byte, freq float64, rate int) float64 {
	x := pcm.Decode(p)
	var re, im float64
	for i, v := range x {
		s, c := math.Sincos(2 * math.Pi * freq * float64(i) / float64(rate))
		re, im = re+float64(v)*c, im+float64(v)*s
	}
	return 2 * math.Hypot(re, im) / float64(len(x))
}

// high is the amplitude of all there is between 9 and 15 kHz, which only
// super-wideband brings. EVS gives back the rough shape of it, which a noise
// survives and a note does not.
func high(p []byte) float64 {
	sum := 0.0
	n := len(p) / 2
	for k := 9000 * n / pcm.Full; k < 15000*n/pcm.Full; k++ {
		l := level(p, float64(k)*pcm.Full/float64(n), pcm.Full)
		sum += l * l
	}
	return math.Sqrt(sum)
}

// Each kind of card is called with a phone app from before 16 kHz, one that
// asks for it, and one that asks for Opus. The far end plays 440 Hz and more
// for a second and then says back what it hears.
func TestCallAudioRates(t *testing.T) {
	for _, card := range []string{"module", "host", "host with EVS"} {
		t.Run(card, func(t *testing.T) { testCallAudioRates(t, card) })
	}
}

// audioClient is an app's end of the call audio. It reads and writes PCM
// frames, and what it was told to say with Opus goes and comes as that.
type audioClient struct {
	ws   *websocket.Conn
	rate int // of the frames
	enc  *opus.Encoder
	dec  *opus.Decoder
}

func (c *audioClient) read(ctx context.Context) ([]byte, error) {
	for {
		kind, data, err := c.ws.Read(ctx)
		switch {
		case err != nil:
			return nil, err
		case kind == websocket.MessageText:
			if string(data) != opusFormat || c.dec != nil {
				return nil, fmt.Errorf("told %q", data)
			}
			if c.dec, err = opus.NewDecoder(); err != nil {
				return nil, err
			}
			continue
		case c.dec != nil:
			return c.dec.Decode(data)
		}
		return data, nil
	}
}

func (c *audioClient) write(ctx context.Context, frame []byte) error {
	if c.rate == pcm.Full {
		if c.enc == nil {
			// Until now it was at 8 kHz, not knowing better.
			for range 3 {
				if err := c.ws.Write(ctx, websocket.MessageBinary, make([]byte, pcm.FrameBytes(pcm.Narrow))); err != nil {
					return err
				}
			}
			var err error
			if c.enc, err = opus.NewEncoder(pcm.Full); err != nil {
				return err
			}
			if err := c.ws.Write(ctx, websocket.MessageText, []byte(opusFormat)); err != nil {
				return err
			}
		}
		var err error
		if frame, err = c.enc.Encode(frame); err != nil {
			return err
		}
	}
	return c.ws.Write(ctx, websocket.MessageBinary, frame)
}

// testedFormat presses the test button of the assistant's settings, with a
// model that takes any format.
func testedFormat(t *testing.T, s *Server) string {
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer ws.CloseNow()
		var e map[string]any
		if _, data, err := ws.Read(r.Context()); err == nil && json.Unmarshal(data, &e) == nil {
			e["type"] = "session.updated"
			data, _ = json.Marshal(e)
			ws.Write(r.Context(), websocket.MessageText, data)
			ws.Read(r.Context())
		}
	}))
	defer model.Close()
	s.Assistant = &assistant.Agent{LLM: s.Settings.LLM}
	cfg := assistant.DefaultConfig()
	cfg.URL = "ws" + strings.TrimPrefix(model.URL, "http")
	key := "sk-test"
	body, _ := json.Marshal(assistantRequest{Config: cfg, APIKey: &key})
	w := httptest.NewRecorder()
	s.testAssistant(w, httptest.NewRequestWithContext(t.Context(), "POST", "/api/settings/assistant/test", bytes.NewReader(body)))
	var got struct{ Format string }
	if err := json.Unmarshal(w.Body.Bytes(), &got); w.Code != 200 || err != nil {
		t.Fatalf("%d %s, %v", w.Code, w.Body, err)
	}
	return got.Format
}

func testCallAudioRates(t *testing.T, card string) {
	host, quality := card != "module", hostvoice.High
	if card == "host with EVS" {
		if _, err := media.EVSReady(pcm.Full); err != nil {
			t.Skip(err)
		}
		quality = hostvoice.EVS
	}
	s, d := phoneCallServer(t, func(o *service.Options) {
		if host {
			simmodem.Default.Device("sim0").SetRebootTime(300 * time.Millisecond)
			o.PollInterval = time.Second
			o.HostVoice = hostvoice.Factory(slog.New(slog.DiscardHandler), quality)
			o.VoiceChoice = func(context.Context, string, transport.Config) (service.VoiceChoice, error) {
				return service.VoiceChoice{Host: true}, nil
			}
		}
	})
	svc := s.Devices.Device(d.IMEI())
	for start := time.Now(); host; time.Sleep(20 * time.Millisecond) {
		// The module restarts first, to leave VoLTE to the host.
		if svc = s.Devices.Device(d.IMEI()); svc != nil {
			if hv := svc.Snapshot().HostVoice; hv != nil && hv.Registered {
				break
			}
		}
		if time.Since(start) > 30*time.Second {
			t.Fatal("the host did not register")
		}
	}
	// The settings page tries the format calls will have.
	if quality == hostvoice.EVS {
		simmodem.Default.Core().SetEVS(simims.EVSByPhone)
	}
	want := "输入 8000 Hz / 输出 8000 Hz"
	switch {
	case quality == hostvoice.EVS:
		want = "输入 16000 Hz / 输出 24000 Hz"
	case host:
		want = "输入 16000 Hz / 输出 16000 Hz"
	}
	if got := testedFormat(t, s); got != want {
		t.Errorf("tested %q, want %q", got, want)
	}
	srv := httptest.NewServer(s.Handler())
	defer srv.Close()
	const withOpus = "?rate=16000&codec=opus"
	for _, query := range []string{"", "?rate=16000", withOpus} {
		t.Run("audio"+query, func(t *testing.T) {
			want := pcm.Narrow
			switch {
			case host && query == withOpus && opus.Available:
				want = pcm.Full
			case host && query != "":
				want = pcm.Wide
			}
			awaitCall(t, func() bool { return len(svc.Snapshot().Calls) == 0 })
			awaitCall(t, func() bool {
				if host {
					return simmodem.Default.Core().Invite(d.Number(), "10010") == nil
				}
				return d.IncomingCall("10010") == nil
			})
			awaitCall(t, func() bool { return len(svc.Snapshot().Calls) == 1 })
			h := http.Header{}
			h.Set("Authorization", "Bearer test-phone")
			h.Set("Content-Type", "application/json")
			h.Set("X-Call-Generation", svc.Snapshot().Calls[0].Generation)
			h.Set("X-Call-Stream", "app")
			post := func(action, state string) {
				req := httptest.NewRequest("POST", "/api/devices/"+d.IMEI()+"/call/"+action, strings.NewReader("{}"))
				req.Header = h.Clone()
				req.Header.Set("X-Call-State", state)
				w := httptest.NewRecorder()
				s.Handler().ServeHTTP(w, req)
				if w.Code != 200 {
					t.Fatalf("%s: %d", action, w.Code)
				}
			}
			post("answer", "ringing")
			defer post("hangup", "owned")
			h.Set("X-Call-State", "owned")
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			ws, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(srv.URL, "http")+"/api/devices/"+d.IMEI()+"/call/audio"+query, &websocket.DialOptions{HTTPHeader: h})
			if err != nil {
				t.Fatal(err)
			}
			defer ws.CloseNow()
			client := &audioClient{ws: ws, rate: want}
			hear := func(freq float64) []byte {
				t.Helper()
				var got []byte
				for len(got) < 12*pcm.FrameBytes(want) {
					f, err := client.read(ctx)
					if err != nil {
						t.Fatalf("no %.0f Hz: %v", freq, err)
					}
					if len(f) != pcm.FrameBytes(want) {
						t.Fatalf("a frame of %d bytes, want %d", len(f), pcm.FrameBytes(want))
					}
					if got = append(got, f...); level(f, freq, want) < 1500 {
						got = nil
					}
				}
				return got[2*pcm.FrameBytes(want):]
			}
			hear(440)
			go func() {
				// As the app does: at the rate of what it hears.
				voice, r := make([]int16, 3*want), rand.New(rand.NewPCG(1, 2))
				for i := range voice {
					at := 2 * math.Pi * float64(i) / float64(want)
					voice[i] = int16(6000 * math.Sin(1000*at))
					if want >= pcm.Wide {
						voice[i] += int16(6000 * math.Sin(5000*at))
					}
					if want == pcm.Full {
						voice[i] += int16(3000 * (2*r.Float64() - 1))
					}
				}
				p, tick := pcm.Encode(voice), time.NewTicker(20*time.Millisecond)
				defer tick.Stop()
				for i := 0; i < len(p); i += pcm.FrameBytes(want) {
					<-tick.C
					if client.write(ctx, p[i:i+pcm.FrameBytes(want)]) != nil {
						return
					}
				}
			}()
			said := hear(1000)
			low := level(said, 1000, want)
			t.Logf("1000 Hz at %.0f, 5000 Hz at %.0f, 2000 Hz at %.0f, 500 Hz at %.0f", low, level(said, 5000, want), level(said, 2000, want), level(said, 500, want))
			// At a wrong rate the tone comes an octave off.
			if off := max(level(said, 500, want), level(said, 2000, want)); off > low/10 {
				t.Errorf("1000 Hz at %.0f, an octave off at %.0f", low, off)
			}
			if high := level(said, 5000, want); want >= pcm.Wide && high < low/50 {
				t.Errorf("1000 Hz at %.0f, 5000 Hz only at %.0f", low, high)
			}
			if want == pcm.Full {
				high := high(said)
				t.Logf("above 9 kHz %.0f", high)
				// The noise has some 1200 there.
				if quality == hostvoice.EVS && (high < 600 || high > 2400) || quality != hostvoice.EVS && high > 200 {
					t.Errorf("1000 Hz at %.0f, above 9 kHz %.0f", low, high)
				}
			}
			codec, rate := "", pcm.Narrow
			if host {
				codec, rate = "AMR-WB", pcm.Wide
			}
			if quality == hostvoice.EVS {
				codec, rate = "EVS", 2*pcm.Wide
			}
			if c := svc.Snapshot().Calls; len(c) != 1 || c[0].Codec != codec || c[0].Rate != rate {
				t.Errorf("calls %+v, want %s at %d", c, codec, rate)
			}
		})
	}
}
