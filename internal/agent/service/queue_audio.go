package service

import (
	"context"
	_ "embed"
	"strings"
	"time"
	"unicode"

	"github.com/f0rmatting/haobot/internal/agent/modem"
	"github.com/f0rmatting/haobot/internal/agent/pcm"
)

// Fixed Mandarin prompt, synthesized locally with the system Tingting voice:
// 您好，我是机主的电话助手，正在通知本人接听，请稍等一下。
// PCM16LE, mono, 16 kHz, padded to whole 20 ms frames. No text or audio from
// the network can select or alter what the agent is allowed to say.
//
//go:embed please_wait.s16le
var pleaseWaitPCM []byte

const (
	replayFrames  = 8 * 50
	prerollFrames = 25 // at most 500 ms, independent of handshake length
)

// queueAudio is accessed under audioMu; only raw downlink frames enter it.
// Old frames are overwritten. Nothing here goes into Library, logs or SQLite.
type queueAudio struct {
	recent       [replayFrames][]byte
	next, count  int
	rate         int
	last         time.Time
	ready, early bool
	over         bool // the listener is done; only the session does not know yet
}

func (q *queueSession) hear(p []byte, now time.Time) (mute bool) {
	if q.ctx.Err() != nil {
		return false
	}
	q.last = now
	if q.over {
		// The owner hears this. Keep the replay of what they missed.
		return false
	}
	q.recent[q.next] = p
	q.next = (q.next + 1) % replayFrames
	q.count = min(q.count+1, replayFrames)
	if !q.ready {
		// Setup can take several seconds. Let the user hear the call;
		// do not queue old instructions for later execution.
		return false
	}
	select {
	case q.frames <- p:
		return !q.early
	default:
		// Once live, falling behind could mean acting on an expired menu.
		q.cancel()
		return false
	}
}

func (q *queueSession) activate(now time.Time) {
	if q.ready {
		return
	}
	q.ready = true
	if now.Sub(q.last) > time.Second {
		return
	}
	n := min(q.count, prerollFrames)
	for i := n; i > 0; i-- {
		q.frames <- q.recent[(q.next+replayFrames-i)%replayFrames]
	}
}

// Freeze the last few seconds on the handoff. Encoding a WAV happens only
// on request, outside audioMu, using the same header as ordinary calls.
func (a *queueAudio) freeze() []byte {
	if a.count == 0 {
		return nil
	}
	audio := make([]byte, 0, a.count*pcm.FrameBytes(a.rate))
	for i := a.count; i > 0; i-- {
		audio = append(audio, a.recent[(a.next+replayFrames-i)%replayFrames]...)
	}
	return audio
}

type queueHandoff struct {
	text     string
	audio    []byte
	rate     int
	greeting *queueGreeting
}

// Private response to the owner of the current audio stream, never status.
type QueueReplay struct {
	Text  string `json:"text"`
	Audio []byte `json:"audio"`
}

func (s *Service) ReplayQueue(ctx context.Context) (QueueReplay, error) {
	a := target(ctx)
	if a.Stream == "" || a.Generation == "" || a.State != "owned" {
		return QueueReplay{}, errStaleCall
	}
	ch := make(chan QueueReplay, 1)
	err := s.Do(ctx, func(ctx context.Context, m *modem.Modem) error {
		if err := s.refreshTarget(ctx, m); err != nil {
			return err
		}
		t := s.mediaTarget()
		if t == nil || t.handoff == nil || t.info.Incoming || !s.allowed(ctx, t, "owned") ||
			!a.sameOwner(t.info.Owner) || !s.soleQueueOwner(t) {
			return errStaleCall
		}
		h := t.handoff
		out := QueueReplay{Text: h.text, Audio: []byte{}}
		if len(h.audio) > 0 {
			out.Audio = append(wavHeader(h.rate, len(h.audio)/2), h.audio...)
		}
		ch <- out
		return nil
	})
	if err != nil {
		return QueueReplay{}, err
	}
	return <-ch, nil
}

func excerpt(text string) string {
	// No markup/control sequences or long histories, even from custom ASR.
	r := []rune(strings.Join(strings.FieldsFunc(text, func(r rune) bool {
		return unicode.IsSpace(r) || unicode.IsControl(r) || unicode.Is(unicode.Cf, r)
	}), " "))
	if len(r) > 180 {
		r = r[:180]
	}
	return string(r)
}

type queueGreeting struct {
	owner      CallTarget
	generation string
	offset     int
	until      time.Time
	convert    rateChange
	finished   bool
}

// Called once per normal uplink tick. The greeting never enters the mic
// queue, the echo monitor, the recognizer or the replay buffer.
func (s *Service) greetingFrameLocked(b *audioBridge) []byte {
	g := b.greeting
	if g == nil {
		return nil
	}
	if s.audio != b || s.ai != nil || s.media.Generation != g.generation || b.generation != g.generation ||
		s.media.Queue == nil || s.speaker == nil || !g.owner.sameOwner(s.speaker.target) ||
		s.speaker.target.Generation != g.generation || s.revoked[g.owner.Phone] || time.Now().After(g.until) {
		b.greeting = nil
		return nil
	}
	end := g.offset + pcm.FrameBytes(pcm.Wide)
	if end > len(pleaseWaitPCM) {
		b.greeting = nil
		return nil
	}
	frame := g.convert.convert(pcm.Wide, b.rate, pleaseWaitPCM[g.offset:end])
	g.offset = end
	return frame
}

// Report completion only after the port accepted the last frame. A failed
// write must not start a second attempt later in the same conversation.
func (s *Service) greetingWritten(b *audioBridge, g *queueGreeting, ok bool) {
	s.audioMu.Lock()
	defer s.audioMu.Unlock()
	if b.greeting != g || g == nil {
		return
	}
	if !ok || g.offset == len(pleaseWaitPCM) {
		g.finished = ok
		b.greeting = nil
	}
}

func (s *Service) soleQueueOwner(t *trackedCall) bool {
	return len(s.calls.tracked) == 1 && t.info.State == modem.CallActive && !t.info.Incoming &&
		!t.byAI && s.ownerListening(t.info)
}

// The ASR session is over before the first greeting frame. All three
// decisions (restore the downlink, allow replay, speak once) are tied to
// the same generation. The local mic stays closed until explicit takeover.
func (s *Service) handoffQueue(t *trackedCall, q *queueSession, event QueueEvent, info *QueueInfo) {
	q.cancel()
	t.queue = nil
	info.State = event.Kind
	info.Greeting = "off"
	h := &queueHandoff{rate: q.rate, text: excerpt(event.Text)}
	s.audioMu.Lock()
	b := s.audio
	if b == nil || b.queue != q || b.generation != t.info.Generation || s.ai != nil ||
		s.speaker == nil || !s.speaker.target.sameOwner(t.info.Owner) || s.revoked[t.info.Owner.Phone] {
		if b != nil && b.queue == q {
			b.queue = nil
		}
		s.audioMu.Unlock()
		info.State = "attention"
		return
	}
	b.queue = nil
	if event.Kind == "human" && event.Confident && q.speak && q.ready && !t.greeted &&
		q.count > 0 && time.Since(q.last) < time.Second && len(pleaseWaitPCM) > 0 {
		g := &queueGreeting{owner: t.info.Owner, generation: t.info.Generation, until: time.Now().Add(8 * time.Second)}
		t.greeted = true
		b.greeting = g
		h.greeting = g
		info.Greeting = "playing"
	}
	s.audioMu.Unlock()
	h.audio = q.freeze()
	info.CanReplay = len(h.audio) > 0 || h.text != ""
	t.handoff = h
}
