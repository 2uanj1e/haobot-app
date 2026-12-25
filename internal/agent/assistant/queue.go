package assistant

import (
	"context"
	"encoding/base64"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/coder/websocket"

	"github.com/f0rmatting/haobot/internal/agent/pcm"
	"github.com/f0rmatting/haobot/internal/agent/service"
)

// QueueReady checks local configuration only. A user explicitly starts a
// listener on an outbound call independently of incoming auto-answer.
func (a *Agent) QueueReady(ctx context.Context) error {
	_, _, err := a.queueConfig(ctx)
	return err
}

var (
	errQueueConfig  = errors.New("请在 AI 代接中配置百炼实时接口和 API Key")
	errQueueConnect = errors.New("无法连接排队语音识别，请检查百炼接口、密钥和模型权限")
	errQueueStream  = errors.New("排队语音识别已中断，请接手")
	errQueueAudio   = errors.New("收不到排队通话的声音，请接手")
)

func (a *Agent) queueConfig(ctx context.Context) (endpoint, key string, err error) {
	if a == nil || a.Config == nil || a.LLM == nil {
		return "", "", errQueueConfig
	}
	cfg, err := a.Config(ctx)
	if err != nil {
		return "", "", errQueueConfig
	}
	llm, err := a.LLM(ctx)
	if err != nil || strings.TrimSpace(cfg.Key(llm)) == "" {
		return "", "", errQueueConfig
	}
	raw, err := cfg.Endpoint(llm)
	if err != nil {
		return "", "", errQueueConfig
	}
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || u.User != nil || strings.Contains(raw, "{") || (u.Scheme != "wss" && u.Scheme != "ws") {
		return "", "", errQueueConfig
	}
	// A classifier may use any OpenAI-compatible API. Never assume that an
	// unrelated text provider should receive call audio or the assistant key.
	host := strings.ToLower(u.Hostname())
	if cfg.URL == "" && !strings.HasSuffix(host, ".aliyuncs.com") && !strings.HasSuffix(host, ".alibabacloud.com") {
		return "", "", errQueueConfig
	}
	q := u.Query()
	q.Set("model", "qwen3-asr-flash-realtime")
	u.RawQuery = q.Encode()
	return u.String(), cfg.Key(llm), nil
}

// ListenQueue streams only remote mono PCM16 (20 ms frames) to a transcription
// session. There is no speech output, tool execution or persistent transcript.
// Callbacks are serial: ready, waiting, press (single key), human or attention.
// The last two end the listener. Cancel ctx on takeover, hold or hangup.
func (a *Agent) ListenQueue(ctx context.Context, rate int, frames <-chan []byte, onEvent func(service.QueueEvent)) error {
	if (rate != pcm.Narrow && rate != pcm.Wide) || frames == nil || onEvent == nil {
		return errQueueAudio
	}
	endpoint, key, err := a.queueConfig(ctx)
	if err != nil {
		return err
	}
	setup, stopSetup := context.WithTimeout(ctx, 10*time.Second)
	defer stopSetup()
	ws, _, err := websocket.Dial(setup, endpoint, &websocket.DialOptions{
		HTTPClient: &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }},
		HTTPHeader: http.Header{"Authorization": {"Bearer " + key}},
	})
	if err != nil {
		// Neither raw HTTP errors nor ASR responses are safe to log.
		return errQueueConnect
	}
	defer ws.CloseNow()
	ws.SetReadLimit(64 << 10)
	c := &conn{ws: ws}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	events, _ := c.events(ctx)
	if err := c.send(setup, map[string]any{
		"type": "session.update",
		"session": map[string]any{
			"modalities": []string{"text"}, "input_audio_format": "pcm", "sample_rate": rate,
			// Leave language unset for bilingual prompts.
			"turn_detection": map[string]any{"type": "server_vad", "threshold": 0.2, "silence_duration_ms": 400},
		},
	}); err != nil {
		return errQueueConnect
	}
	if _, err := waitFor(setup, events, "session.updated"); err != nil {
		return errQueueConnect
	}
	stopSetup()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	onEvent(service.QueueEvent{Kind: "ready"})
	turns := queueTurns{ctx: ctx, emit: onEvent, reviewer: queueReviewer(endpoint, key)}
	go queueHeartbeat(ctx, ws)
	frameBytes := pcm.FrameBytes(rate)
	buf := make([]byte, 0, frameBytes*sendEvery)
	gap := time.NewTimer(audioGap)
	defer gap.Stop()
	tick := time.NewTicker(40 * time.Millisecond)
	defer tick.Stop()
	for !turns.done {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-gap.C:
			return errQueueAudio
		case <-tick.C:
			if len(events) == 0 && ctx.Err() == nil {
				if err := turns.tick(time.Now()); err != nil {
					return err
				}
			}
		case answer := <-turns.review:
			turns.reviewed(answer)
		case frame, ok := <-frames:
			if !ok || len(frame) != frameBytes {
				return errQueueAudio
			}
			gap.Reset(audioGap)
			buf = append(buf, frame...)
			if len(buf) == cap(buf) {
				if err := c.send(ctx, map[string]any{
					"type": "input_audio_buffer.append", "audio": base64.StdEncoding.EncodeToString(buf),
				}); err != nil {
					return errQueueStream
				}
				turns.sentMS += sendEvery * 20
				buf = buf[:0]
			}
		case event, ok := <-events:
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if !ok {
				return errQueueStream
			}
			if err := turns.event(event, time.Now()); err != nil {
				return err
			}
		}
	}
	return nil
}

// With music or silence, ASR can legitimately produce no messages. Check
// transport liveness without imposing a time limit on a quiet queue.
func queueHeartbeat(ctx context.Context, ws *websocket.Conn) {
	tick := time.NewTicker(10 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			probe, stop := context.WithTimeout(ctx, 4*time.Second)
			err := ws.Ping(probe)
			stop()
			if err != nil {
				ws.CloseNow()
				return
			}
		}
	}
}
