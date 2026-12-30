package assistant

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/f0rmatting/haobot/internal/agent/classify"
	"github.com/f0rmatting/haobot/internal/agent/service"
)

func TestEndpoint(t *testing.T) {
	cfg := DefaultConfig()
	llm := classify.Config{Provider: classify.ProviderOpenAI, BaseURL: "https://ws-abc.ap-southeast-1.maas.aliyuncs.com/compatible-mode/v1"}
	got, err := cfg.Endpoint(llm)
	want := "wss://ws-abc.ap-southeast-1.maas.aliyuncs.com/api-ws/v1/realtime?model=qwen3.8-omni-flash-realtime"
	if err != nil || got != want {
		t.Fatalf("Endpoint = %q, %v; want %q", got, err, want)
	}
	cfg.URL = "wss://example.com/rt?model=x"
	if got, _ := cfg.Endpoint(llm); got != "wss://example.com/rt?model=x" {
		t.Fatalf("explicit URL = %q", got)
	}
	if _, err := DefaultConfig().Endpoint(classify.Config{Provider: classify.ProviderAnthropic}); err == nil {
		t.Fatal("no error without a Bailian base URL")
	}
}

func sine(rate, freq int, d time.Duration, amp float64) []byte {
	n := int(float64(rate) * d.Seconds())
	out := make([]byte, 0, 2*n)
	for i := range n {
		v := int16(amp * math.Sin(2*math.Pi*float64(freq)*float64(i)/float64(rate)))
		out = append(out, byte(v), byte(uint16(v)>>8))
	}
	return out
}

func rms(pcm []byte) float64 {
	sum := 0.0
	for i := 0; i+1 < len(pcm); i += 2 {
		v := float64(int16(uint16(pcm[i]) | uint16(pcm[i+1])<<8))
		sum += v * v
	}
	return math.Sqrt(sum / float64(len(pcm)/2))
}

// The calls there are: a module's, a host line's, and one in EVS.
var narrow, wide, evs = service.AssistantRates{Hears: 8000, Speaks: 8000}, service.AssistantRates{Hears: 16000, Speaks: 16000}, service.AssistantRates{Hears: 16000, Speaks: 24000}

// fakeLine is a call end for the session.
type fakeLine struct {
	rates service.AssistantRates
	in    chan []byte
	done  chan struct{}
	once  sync.Once

	mu      sync.Mutex
	played  []byte
	flushes int
	hungUp  bool
	phases  []string
	errs    []string
	lines   []string
}

func newFakeLine(rates service.AssistantRates) *fakeLine {
	return &fakeLine{rates: rates, in: make(chan []byte, 200), done: make(chan struct{})}
}

func (l *fakeLine) Rates() service.AssistantRates { return l.rates }
func (l *fakeLine) Frames() <-chan []byte         { return l.in }
func (l *fakeLine) Done() <-chan struct{}         { return l.done }
func (l *fakeLine) Play(p []byte)                 { l.mu.Lock(); l.played = append(l.played, p...); l.mu.Unlock() }
func (l *fakeLine) Flush()                        { l.mu.Lock(); l.flushes++; l.mu.Unlock() }
func (l *fakeLine) EndSpeech()                    {}
func (l *fakeLine) Queued() time.Duration         { return 0 }
func (l *fakeLine) Hangup(context.Context) error {
	l.mu.Lock()
	l.hungUp = true
	l.mu.Unlock()
	l.once.Do(func() { close(l.done) })
	return nil
}
func (l *fakeLine) SetPhase(p string) { l.mu.Lock(); l.phases = append(l.phases, p); l.mu.Unlock() }
func (l *fakeLine) SetError(e string) { l.mu.Lock(); l.errs = append(l.errs, e); l.mu.Unlock() }
func (l *fakeLine) Transcript(role, text string, final bool) {
	if !final {
		return
	}
	l.mu.Lock()
	l.lines = append(l.lines, role+":"+text)
	l.mu.Unlock()
}

// fakeRealtime plays the server side of one call: it greets, waits for a
// second of caller audio, "hears" the caller, says goodbye and calls
// end_call. One that echoes confirms the sample rates it is asked for; the
// other leaves the session at the classic ones.
func fakeRealtime(t *testing.T, echoes bool, gotAuth *string, gotAudio *[]byte, update *map[string]any) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		*gotAuth = r.Header.Get("Authorization")
		ws, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer ws.CloseNow()
		ctx := r.Context()
		ws.SetReadLimit(1 << 22)
		send := func(e map[string]any) {
			data, _ := json.Marshal(e)
			ws.Write(ctx, websocket.MessageText, data)
		}
		in, out := 16000, 24000
		speak := func(text string, endCall bool) {
			send(map[string]any{"type": "response.created"})
			send(map[string]any{"type": "response.audio.delta", "delta": base64.StdEncoding.EncodeToString(sine(out, 500, 300*time.Millisecond, 8000))})
			send(map[string]any{"type": "response.audio_transcript.delta", "delta": text})
			send(map[string]any{"type": "response.audio_transcript.done", "transcript": text})
			if endCall {
				send(map[string]any{"type": "response.function_call_arguments.done", "name": "end_call", "call_id": "call_1", "arguments": "{}"})
			}
			send(map[string]any{"type": "response.done", "response": map[string]any{"usage": map[string]any{"input_tokens": 10, "output_tokens": 5}}})
		}
		heard, hasInput := false, false
		for {
			_, data, err := ws.Read(ctx)
			if err != nil {
				return
			}
			var e map[string]any
			json.Unmarshal(data, &e)
			switch e["type"] {
			case "session.update":
				fakeMu.Lock()
				*update = e
				fakeMu.Unlock()
				session := map[string]any{}
				if echoes {
					in, out = formatOf(e)
					session["audio"] = e["session"].(map[string]any)["audio"]
				}
				send(map[string]any{"type": "session.updated", "session": session})
			case "conversation.item.create":
				item := e["item"].(map[string]any)
				if item["type"] == "message" {
					content := item["content"].([]any)[0].(map[string]any)
					hasInput = content["type"] == "input_text" && content["text"] != ""
				}
			case "response.create":
				if !hasInput {
					send(map[string]any{"type": "error", "error": map[string]any{"code": "invalid_request_error", "message": "Cannot create response without input, history, or instructions"}})
					continue
				}
				speak("您好，我是机主的 AI 助理", false)
			case "input_audio_buffer.append":
				audio, _ := base64.StdEncoding.DecodeString(e["audio"].(string))
				fakeMu.Lock()
				*gotAudio = append(*gotAudio, audio...)
				enough := len(*gotAudio) >= 2*in
				fakeMu.Unlock()
				if enough && !heard {
					heard = true
					send(map[string]any{"type": "input_audio_buffer.speech_started"})
					send(map[string]any{"type": "conversation.item.input_audio_transcription.completed", "transcript": "我是快递，放门口可以吗"})
					speak("好的，我会转告机主，再见", true)
				}
			}
		}
	}))
}

// fakeMu guards what fakeRealtime records, read by the test while the
// server may still be handling the last messages.
var fakeMu sync.Mutex

// formatOf reads the sample rates a session.update asks for.
func formatOf(update map[string]any) (in, out int) {
	audio := update["session"].(map[string]any)["audio"].(map[string]any)
	rate := func(way string) int {
		return int(audio[way].(map[string]any)["format"].(map[string]any)["sample_rate"].(float64))
	}
	return rate("input"), rate("output")
}

func TestTalk(t *testing.T) {
	for _, tc := range []struct {
		line    service.AssistantRates
		echoes  bool
		in, out int
	}{
		{narrow, true, 8000, 8000},
		{narrow, false, 16000, 24000},
		{wide, true, 16000, 16000},
		{wide, false, 16000, 24000},
		{evs, true, 16000, 24000},
		{evs, false, 16000, 24000},
	} {
		t.Run(fmt.Sprintf("%d Hz, model %d and %d", tc.line, tc.in, tc.out), func(t *testing.T) {
			testTalk(t, tc.line, tc.echoes, tc.in, tc.out)
		})
	}
}

func testTalk(t *testing.T, rates service.AssistantRates, echoes bool, in, out int) {
	var auth string
	var audio []byte
	var update map[string]any
	srv := fakeRealtime(t, echoes, &auth, &audio, &update)
	defer srv.Close()
	line := newFakeLine(rates)
	go func() {
		// 1.2 s of caller audio in 20 ms frames.
		voice := sine(rates.Hears, 500, 1200*time.Millisecond, 8000)
		for f := range slices.Chunk(voice, len(voice)/60) {
			line.in <- f
		}
	}()
	cfg := DefaultConfig()
	cfg.Instructions = "快递放门口"
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	ss, err := open(ctx, cfg, "ws"+strings.TrimPrefix(srv.URL, "http")+"/api-ws/v1/realtime?model=m", "sk-test", rates)
	if err != nil {
		t.Fatal(err)
	}
	usage, err := talk(ctx, cfg, ss, line)
	if err != nil {
		t.Fatal(err)
	}
	fakeMu.Lock()
	defer fakeMu.Unlock()
	if auth != "Bearer sk-test" {
		t.Fatalf("Authorization = %q", auth)
	}
	session := update["session"].(map[string]any)
	output := session["audio"].(map[string]any)["output"].(map[string]any)
	if session["voice"] != cfg.Voice || output["voice"] != cfg.Voice {
		t.Fatalf("voice not sent both ways: session.voice=%v audio.output.voice=%v", session["voice"], output["voice"])
	}
	if !strings.Contains(session["instructions"].(string), "快递放门口") || !strings.Contains(session["instructions"].(string), cfg.Greeting) {
		t.Fatal("instructions lack the greeting or the owner's notes")
	}
	if want := (audioFormat{in, out}).String(); usage.Format != want {
		t.Fatalf("format %q, want %q", usage.Format, want)
	}
	// 100 ms a time, at the rate the model was told, with the caller's pitch.
	if len(audio) < 2*in || len(audio)%(in/5) != 0 {
		t.Fatalf("sent %d bytes of %d Hz audio", len(audio), in)
	}
	checkPitch(t, "caller", audio, in, 500)
	line.mu.Lock()
	defer line.mu.Unlock()
	if !line.hungUp {
		t.Fatal("did not hang up after end_call")
	}
	// Two 300 ms responses at the line's rate.
	if got := float64(len(line.played)) / float64(2*rates.Speaks); got < 0.56 || got > 0.61 {
		t.Fatalf("played %.2f s", got)
	}
	checkPitch(t, "assistant", line.played, rates.Speaks, 500)
	if line.flushes != 1 {
		t.Fatalf("flushes = %d, want 1 (barge-in)", line.flushes)
	}
	want := []string{"assistant:您好，我是机主的 AI 助理", "caller:我是快递，放门口可以吗", "assistant:好的，我会转告机主，再见"}
	if strings.Join(line.lines, "|") != strings.Join(want, "|") {
		t.Fatalf("transcript = %q", line.lines)
	}
	if usage.InputTokens != 20 || usage.OutputTokens != 10 {
		t.Fatalf("usage = %+v", usage)
	}
	if len(line.errs) > 0 {
		t.Fatalf("errors: %v", line.errs)
	}
}

// checkPitch checks that a tone is still freq when p plays at rate.
func checkPitch(t *testing.T, who string, p []byte, rate, freq int) {
	t.Helper()
	perSecond := float64(zeroCrossings(p)) / (float64(len(p)) / float64(2*rate))
	if got := perSecond / 2; got < 0.95*float64(freq) || got > 1.05*float64(freq) {
		t.Errorf("%s: %d Hz came out as %.0f Hz", who, freq, got)
	}
}

func TestTalkReportsServerErrors(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer ws.CloseNow()
		ws.Read(r.Context())
		ws.Write(r.Context(), websocket.MessageText, []byte(`{"type":"error","error":{"code":"invalid_api_key","message":"bad key"}}`))
		time.Sleep(100 * time.Millisecond)
	}))
	defer srv.Close()
	_, _, err := Test(context.Background(), DefaultConfig(), "ws"+strings.TrimPrefix(srv.URL, "http"), "x", narrow)
	if err == nil || !strings.Contains(err.Error(), "invalid_api_key") {
		t.Fatalf("err = %v", err)
	}
}

func TestValidateRejectsNonConversationModels(t *testing.T) {
	for _, m := range []string{"qwen3-tts-flash-realtime", "qwen3-asr-flash-realtime", "qwen3.8-livetranslate-flash-realtime"} {
		cfg := DefaultConfig()
		cfg.Model = m
		if err := cfg.Validate(); err == nil {
			t.Errorf("%s accepted", m)
		}
	}
	for _, m := range []string{"qwen3.8-omni-flash-realtime", "qwen3.5-omni-flash-realtime-2025-12-01"} {
		cfg := DefaultConfig()
		cfg.Model = m
		if err := cfg.Validate(); err != nil {
			t.Errorf("%s rejected: %v", m, err)
		}
	}
}

// zeroCrossings counts sign changes, a rough frequency measure.
func zeroCrossings(pcm []byte) int {
	n, prev := 0, 0.0
	for i := 0; i+1 < len(pcm); i += 2 {
		v := float64(int16(uint16(pcm[i]) | uint16(pcm[i+1])<<8))
		if (v >= 0) != (prev >= 0) {
			n++
		}
		prev = v
	}
	return n
}

func TestStretcherKeepsPitch(t *testing.T) {
	for _, rate := range []int{8000, 16000, 24000} {
		in := sine(rate, 300, 2*time.Second, 8000)
		s := newStretcher(1.25, rate)
		var out []byte
		for chunk := range slices.Chunk(in, rate/25*2) { // 40 ms, as the model streams
			out = append(out, s.process(chunk)...)
		}
		body := len(out)
		out = append(out, s.flush()...)
		// 2 s at 1.25x is 1.6 s, plus the unstretched remainder from flush.
		if got := float64(body) / float64(2*rate); got < 1.5 || got > 1.65 {
			t.Fatalf("%d Hz: stretched part lasts %.2f s, want about 1.6", rate, got)
		}
		checkPitch(t, fmt.Sprintf("%d Hz", rate), out[:body], rate, 300)
		// Smooth: no clicks where frames join.
		if r := rms(out[rate/4 : body]); r < 5300 || r > 6000 {
			t.Fatalf("%d Hz: level %.0f, want about 5657", rate, r)
		}
		if p := newStretcher(1, rate); string(p.process(in[:100])) != string(in[:100]) || p.flush() != nil {
			t.Fatal("speed 1 should pass audio through")
		}
	}
}

// formatServer answers session.update like Bailian: it echoes the rates it
// takes and rejects the ones it does not.
func formatServer(t *testing.T, accepts func(in, out float64) bool) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer ws.CloseNow()
		for {
			_, data, err := ws.Read(r.Context())
			if err != nil {
				return
			}
			var e map[string]any
			json.Unmarshal(data, &e)
			if e["type"] != "session.update" {
				continue
			}
			audio := e["session"].(map[string]any)["audio"].(map[string]any)
			in := audio["input"].(map[string]any)["format"].(map[string]any)["sample_rate"].(float64)
			out := audio["output"].(map[string]any)["format"].(map[string]any)["sample_rate"].(float64)
			reply := `{"type":"error","error":{"code":"invalid_value","message":"unsupported sample_rate"}}`
			if accepts(in, out) {
				b, _ := json.Marshal(map[string]any{"type": "session.updated", "session": map[string]any{"audio": audio}})
				reply = string(b)
			}
			ws.Write(r.Context(), websocket.MessageText, []byte(reply))
		}
	}))
}

func TestConfigurePrefersTheCallsRate(t *testing.T) {
	every := func(in, out float64) bool { return true }
	classic := func(in, out float64) bool { return in == 16000 && out == 24000 }
	not24 := func(in, out float64) bool { return out != 24000 }
	for _, tc := range []struct {
		name    string
		rates   service.AssistantRates
		accepts func(in, out float64) bool
		want    audioFormat
	}{
		{"8 kHz call, any rate", narrow, every, audioFormat{8000, 8000}},
		{"8 kHz call, only the classic rates", narrow, classic, audioFormat{16000, 24000}},
		{"16 kHz call, any rate", wide, every, audioFormat{16000, 16000}},
		{"16 kHz call, only the classic rates", wide, classic, audioFormat{16000, 24000}},
		{"EVS call, any rate", evs, every, audioFormat{16000, 24000}},
		{"EVS call, no 24 kHz", evs, not24, audioFormat{16000, 16000}},
	} {
		srv := formatServer(t, tc.accepts)
		c, err := dial(context.Background(), "ws"+strings.TrimPrefix(srv.URL, "http"), "k")
		if err != nil {
			t.Fatal(err)
		}
		events, _ := c.events(context.Background())
		got, _, err := configure(context.Background(), c, events, DefaultConfig(), "p", formatsFor(tc.rates))
		c.close()
		srv.Close()
		if err != nil || got != tc.want {
			t.Errorf("%s: format %v, %v; want %v", tc.name, got, err, tc.want)
		}
	}
}

// A server that hangs up over a format, with or without saying why, is asked
// for the classic one on a new connection.
func TestOpenAsksAgainWhenTheServerHangsUp(t *testing.T) {
	for _, says := range []bool{true, false} {
		for _, takes := range []bool{true, false} {
			t.Run(fmt.Sprintf("says why %v, takes the classic format %v", says, takes), func(t *testing.T) {
				var asked []audioFormat
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					ws, err := websocket.Accept(w, r, nil)
					if err != nil {
						return
					}
					defer ws.CloseNow()
					_, data, err := ws.Read(r.Context())
					if err != nil {
						return
					}
					var e map[string]any
					json.Unmarshal(data, &e)
					in, out := formatOf(e)
					fakeMu.Lock()
					asked = append(asked, audioFormat{in, out})
					fakeMu.Unlock()
					if takes && out == 24000 {
						ws.Write(r.Context(), websocket.MessageText, []byte(`{"type":"session.updated","session":{}}`))
						ws.Read(r.Context())
						return
					}
					if says {
						ws.Write(r.Context(), websocket.MessageText, []byte(`{"type":"error","error":{"code":"invalid_value","message":"unsupported sample_rate"}}`))
					}
				}))
				defer srv.Close()
				ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
				defer cancel()
				ss, err := open(ctx, DefaultConfig(), "ws"+strings.TrimPrefix(srv.URL, "http"), "k", wide)
				if (err == nil) != takes {
					t.Fatalf("err = %v", err)
				}
				if takes {
					defer ss.close()
					if ss.format != (audioFormat{16000, 24000}) {
						t.Fatalf("format %v", ss.format)
					}
				} else if says && !strings.Contains(err.Error(), "unsupported sample_rate") {
					t.Fatalf("err = %v", err)
				}
				fakeMu.Lock()
				defer fakeMu.Unlock()
				if want := []audioFormat{{16000, 16000}, {16000, 24000}}; !slices.Equal(asked, want) {
					t.Fatalf("asked for %v, want %v", asked, want)
				}
			})
		}
	}
}

// The answer to the first format may come when the second is already asked for.
// It must not be taken for the answer to that.
func TestOpenDoesNotMixUpLateReplies(t *testing.T) {
	defer func(d time.Duration) { replyLimit = d }(replyLimit)
	replyLimit = 1500 * time.Millisecond
	for _, rates := range []service.AssistantRates{narrow, wide, evs} {
		var dials atomic.Int64
		at := make(chan audioFormat, 10) // what each connection's server is at in the end
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ws, err := websocket.Accept(w, r, nil)
			if err != nil {
				return
			}
			defer ws.CloseNow()
			late := dials.Add(1) == 1
			var last audioFormat
			for {
				_, data, err := ws.Read(r.Context())
				if err != nil {
					at <- last
					return
				}
				var e map[string]any
				json.Unmarshal(data, &e)
				if e["type"] != "session.update" {
					continue
				}
				if late { // once it is asked again: over this connection, or a second
					for end := time.Now().Add(2 * replyLimit); dials.Load() < 2 && time.Now().Before(end); {
						time.Sleep(5 * time.Millisecond)
					}
				}
				last.in, last.out = formatOf(e)
				e["type"] = "session.updated"
				data, _ = json.Marshal(e)
				ws.Write(r.Context(), websocket.MessageText, data)
			}
		}))
		ss, err := open(t.Context(), DefaultConfig(), "ws"+strings.TrimPrefix(srv.URL, "http"), "k", rates)
		if err != nil {
			t.Fatal(err)
		}
		if ss.format != formatsFor(rates)[1] || dials.Load() != 2 {
			t.Fatalf("%v: %v after %d connections", rates, ss.format, dials.Load())
		}
		<-at // the first connection's
		ss.close()
		if got := <-at; got != ss.format {
			t.Errorf("%v: the server is at %v, the session at %v", rates, got, ss.format)
		}
		srv.Close()
	}
}

// A server that did not answer has refused nothing: the format that every model
// has is asked for again when the others do not do.
func TestOpenAsksAgainAfterSilence(t *testing.T) {
	was := replyLimit
	t.Cleanup(func() { replyLimit = was })
	replyLimit = 1500 * time.Millisecond
	own := func(r service.AssistantRates) audioFormat { return audioFormat{r.Hears, r.Speaks} }
	plain := audioFormat{16000, 16000}
	for _, server := range []struct {
		name string
		// What it does, from the second connection on, about a format other
		// than classic, and about classic.
		other   string
		classic bool // answers
		// The formats asked for after the first, in an EVS call.
		evs   []audioFormat
		dials int64
	}{
		{"reports an error", "error", true, []audioFormat{plain, classic}, 2},
		{"hangs up", "close", true, []audioFormat{plain, classic}, 3},
		{"does not say what it took", "bare", true, []audioFormat{plain, classic}, 2},
		{"never answers", "", false, []audioFormat{plain}, 2},
		{"reports an error, never takes classic", "error", false, []audioFormat{plain, classic}, 2},
	} {
		for _, rates := range []service.AssistantRates{narrow, wide, evs} {
			t.Run(fmt.Sprintf("%s, %v", server.name, rates), func(t *testing.T) {
				t.Parallel() // they mostly wait
				var dials atomic.Int64
				var asked []audioFormat
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					ws, err := websocket.Accept(w, r, nil)
					if err != nil {
						return
					}
					defer ws.CloseNow()
					n := dials.Add(1)
					for {
						_, data, err := ws.Read(r.Context())
						if err != nil {
							return
						}
						var e map[string]any
						json.Unmarshal(data, &e)
						in, out := formatOf(e)
						f := audioFormat{in, out}
						fakeMu.Lock()
						asked = append(asked, f)
						fakeMu.Unlock()
						reply := `{"type":"session.updated","session":{}}`
						switch {
						case n == 1 || server.other == "" || f == classic && !server.classic:
							continue
						case f == classic || server.other == "bare":
						case server.other == "close":
							return
						default:
							reply = `{"type":"error","error":{"code":"invalid_value","message":"unsupported sample_rate"}}`
						}
						ws.Write(r.Context(), websocket.MessageText, []byte(reply))
					}
				}))
				defer srv.Close()
				ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
				defer cancel()
				ss, err := open(ctx, DefaultConfig(), "ws"+strings.TrimPrefix(srv.URL, "http"), "k", rates)
				if err == nil {
					defer ss.close()
				}
				want, connections := []audioFormat{own(rates), classic}, int64(2)
				if rates == evs {
					want, connections = append([]audioFormat{classic}, server.evs...), server.dials
				}
				fakeMu.Lock()
				defer fakeMu.Unlock()
				if !slices.Equal(asked, want) || dials.Load() != connections {
					t.Errorf("asked for %v on %d connections, want %v on %d", asked, dials.Load(), want, connections)
				}
				switch {
				case !server.classic && err != errSilent:
					t.Errorf("err = %v", err)
				case server.classic && err != nil:
					t.Error(err)
				case err == nil && ss.format != classic:
					t.Errorf("format %v", ss.format)
				}
			})
		}
	}
}

// Whichever way the server refuses, the owner is told what it said.
func TestOpenTellsWhy(t *testing.T) {
	type socket = *websocket.Conn
	const reported = `{"type":"error","error":{"code":"invalid_value","message":"told why"}}`
	report := func(ctx context.Context, ws socket) { ws.Write(ctx, websocket.MessageText, []byte(reported)) }
	drop := func(ctx context.Context, ws socket) { ws.Read(ctx) }
	for name, connections := range map[string][]func(context.Context, socket){
		"as it closes":                  {func(ctx context.Context, ws socket) { ws.Read(ctx); ws.Close(1007, "told why") }},
		"as it closes, at once":         {func(ctx context.Context, ws socket) { ws.Close(1011, "told why") }},
		"before it closes":              {func(ctx context.Context, ws socket) { ws.Read(ctx); report(ctx, ws) }},
		"before it closes, at once":     {report},
		"on the second connection only": {drop, func(ctx context.Context, ws socket) { ws.Read(ctx); report(ctx, ws); ws.Read(ctx) }},
		"by refusing the second":        {drop, nil},
	} {
		t.Run(name, func(t *testing.T) {
			var dials atomic.Int64
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				play := connections[min(int(dials.Add(1)), len(connections))-1]
				if play == nil {
					http.Error(w, "told why", http.StatusTooManyRequests)
					return
				}
				ws, err := websocket.Accept(w, r, nil)
				if err != nil {
					return
				}
				defer ws.CloseNow()
				play(r.Context(), ws)
			}))
			defer srv.Close()
			ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
			defer cancel()
			if _, err := open(ctx, DefaultConfig(), "ws"+strings.TrimPrefix(srv.URL, "http"), "k", wide); err == nil || !strings.Contains(err.Error(), "told why") {
				t.Fatalf("err = %v", err)
			}
			if n := dials.Load(); n != 2 {
				t.Fatalf("%d connections", n)
			}
		})
	}
}

// The rate given while the phone rings reaches the model, and so does that of
// a call handed over by hand.
func TestAgentAsksForTheCallsRate(t *testing.T) {
	srv := formatServer(t, func(in, out float64) bool { return true })
	defer srv.Close()
	cfg := DefaultConfig()
	cfg.Enabled = true
	cfg.URL = "ws" + strings.TrimPrefix(srv.URL, "http")
	a := &Agent{
		Config: func(context.Context) (Config, error) { return cfg, nil },
		LLM: func(context.Context) (classify.Config, error) {
			return classify.Config{Provider: classify.ProviderOpenAI, APIKey: "sk-test"}, nil
		},
		Log: slog.New(slog.DiscardHandler),
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	for _, rates := range []service.AssistantRates{narrow, wide, evs} {
		if _, ok := a.AnswerAfter(ctx, "dev1", "100", rates); !ok {
			t.Fatal("does not answer")
		}
		for _, way := range []string{"while it rings", "by hand"} {
			// The session opened while it rang is used once, whatever rate is said here.
			said := service.AssistantRates{Hears: 24000, Speaks: 8000}
			if way == "by hand" {
				said = rates
			}
			ss, err := a.session(ctx, "dev1", cfg, cfg.URL, "sk-test", said)
			if err != nil {
				t.Fatal(err)
			}
			if ss.format != (audioFormat{rates.Hears, rates.Speaks}) {
				t.Errorf("%v call, %s: %v", rates, way, ss.format)
			}
			ss.close()
		}
		if _, format, err := a.Test(ctx, cfg, rates); err != nil || format != (audioFormat{rates.Hears, rates.Speaks}).String() {
			t.Errorf("test for %v: %s, %v", rates, format, err)
		}
	}
}

func TestInstructionsUseOwnerName(t *testing.T) {
	cfg := DefaultConfig()
	cfg.OwnerName, cfg.Style, cfg.Instructions = "张先生", StyleFormal, "快递放门口"
	p := instructions(cfg)
	for _, want := range []string{"你正在替张先生接一通电话", "我帮张先生接一下电话", "谢谢您来电", "张先生的补充说明", "快递放门口", "认真地问你是不是真人", cfg.Greeting} {
		if !strings.Contains(p, want) {
			t.Errorf("prompt lacks %q", want)
		}
	}
	if strings.Contains(p, "%!") {
		t.Fatal("format verbs left in the prompt")
	}
	// Without a name the prompt never tells the model to say 机主.
	cfg.OwnerName = ""
	if p := instructions(cfg); strings.Count(p, "机主") != 1 { // only in “don't say 机主”
		t.Fatalf("机主 appears %d times", strings.Count(p, "机主"))
	}
}

func TestWarmupFailureLeavesCallToOwner(t *testing.T) {
	down := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "service unavailable", http.StatusServiceUnavailable)
	}))
	defer down.Close()
	a := &Agent{
		LLM: func(context.Context) (classify.Config, error) {
			return classify.Config{Provider: classify.ProviderOpenAI, APIKey: "sk-test"}, nil
		},
		Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
	}
	cfg := DefaultConfig()
	cfg.URL = "ws" + strings.TrimPrefix(down.URL, "http") + "/api-ws/v1/realtime"
	a.prepare(context.Background(), "dev1", cfg, narrow)

	var err error
	deadline := time.Now().Add(5 * time.Second)
	for ready := false; err == nil && !ready; {
		if time.Now().After(deadline) {
			t.Fatal("warmup never finished")
		}
		ready, err = a.Ready("dev1")
		if ready {
			t.Fatal("ready with the model down")
		}
		time.Sleep(20 * time.Millisecond)
	}
	if !strings.Contains(err.Error(), "503") {
		t.Fatalf("err = %v", err)
	}
	// The failed session is dropped: a later manual hand-over opens anew.
	if ready, err := a.Ready("dev1"); !ready || err != nil {
		t.Fatalf("after failure Ready = %v, %v", ready, err)
	}
}

// TestTalkAsksForAMissingReply: the server hears the caller out but never
// starts a reply on its own.
func TestTalkAsksForAMissingReply(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer ws.CloseNow()
		ctx := r.Context()
		ws.SetReadLimit(1 << 22)
		send := func(e map[string]any) {
			data, _ := json.Marshal(e)
			ws.Write(ctx, websocket.MessageText, data)
		}
		creates, audio, heard := 0, 0, false
		for {
			_, data, err := ws.Read(ctx)
			if err != nil {
				return
			}
			var e map[string]any
			json.Unmarshal(data, &e)
			switch e["type"] {
			case "session.update":
				send(map[string]any{"type": "session.updated", "session": map[string]any{}})
			case "response.create":
				creates++
				send(map[string]any{"type": "response.created"})
				if creates == 2 {
					send(map[string]any{"type": "response.function_call_arguments.done", "name": "end_call", "call_id": "c", "arguments": "{}"})
				}
				send(map[string]any{"type": "response.done", "response": map[string]any{}})
			case "input_audio_buffer.append":
				b, _ := base64.StdEncoding.DecodeString(e["audio"].(string))
				if audio += len(b); audio >= 16000 && !heard {
					heard = true
					send(map[string]any{"type": "input_audio_buffer.speech_started"})
					send(map[string]any{"type": "input_audio_buffer.speech_stopped"})
					send(map[string]any{"type": "conversation.item.input_audio_transcription.completed", "transcript": "喂，有人吗"})
				}
			}
		}
	}))
	defer srv.Close()
	line := newFakeLine(narrow)
	go func() {
		for {
			select {
			case line.in <- make([]byte, 320):
				time.Sleep(20 * time.Millisecond)
			case <-line.done:
				return
			}
		}
	}()
	cfg := DefaultConfig()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	ss, err := open(ctx, cfg, "ws"+strings.TrimPrefix(srv.URL, "http")+"/api-ws/v1/realtime?model=m", "sk-test", narrow)
	if err != nil {
		t.Fatal(err)
	}
	usage, err := talk(ctx, cfg, ss, line)
	if err != nil {
		t.Fatal(err)
	}
	if usage.Nudged != 1 || usage.Replies != 2 || usage.Heard != 1 || usage.SpeechTurns != 1 {
		t.Fatalf("usage = %+v; want one reply asked for", usage)
	}
	if usage.CallerSec == 0 || usage.TalkSec == 0 {
		t.Fatalf("call flow not measured: %+v", usage)
	}
	line.mu.Lock()
	defer line.mu.Unlock()
	if !line.hungUp {
		t.Fatal("the asked-for reply did not end the call")
	}
}

func TestInstructionsDiscloseAIWhenAsked(t *testing.T) {
	cfg := DefaultConfig()
	cfg.OwnerName = "张先生"
	if p := instructions(cfg); strings.Contains(p, "紧接着用一句话说明") || !strings.Contains(p, "不要主动介绍自己") {
		t.Fatal("by default the assistant should not announce itself")
	}
	cfg.DiscloseAI = true
	if p := instructions(cfg); !strings.Contains(p, "我是帮张先生接电话的 AI 助手") || strings.Contains(p, "不要主动介绍自己") {
		t.Fatal("DiscloseAI does not make the assistant say it is an AI")
	}
}

// The caller can talk the summary model into anything; what steers the
// push only takes known values.
func TestSummaryFieldsAreChecked(t *testing.T) {
	s := Summary{Urgency: "紧急！！", Category: "妈妈", Brief: strings.Repeat("长", 500)}.checked()
	if s.Urgency != "中" || s.Category != "其他" || len([]rune(s.Brief)) > 80 {
		t.Fatalf("checked = %+v", s)
	}
	if s := (Summary{Urgency: "高", Category: "工作"}).checked(); s.Urgency != "高" || s.Category != "工作" {
		t.Fatalf("valid values changed: %+v", s)
	}
}
