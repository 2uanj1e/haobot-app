package service

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/f0rmatting/haobot/internal/agent/modem"
)

// QueueListener transcribes only the remote party. It has no microphone,
// line or call-control access. All decisions are rechecked on the service queue.
type QueueListener interface {
	QueueReady(context.Context) error
	ListenQueue(context.Context, int, <-chan []byte, func(QueueEvent)) error
}

// QueueEvent carries one decision for a final ASR item. ItemID stays in
// memory and is never included in the client snapshot or call history.
type QueueEvent struct {
	Expires   time.Time // absolute deadline for a decision that can act on the line
	Kind      string
	Key       string
	ItemID    string
	Text      string // short handoff excerpt, never serialized into status
	Confident bool   // a clear human greeting; only relevant to explicit speakOnHuman
	Early     bool   // "speech": let the owner hear a likely human before the final result
}

// QueueInfo is replaced, never mutated, after a snapshot has been published.
// A non-nil value always means that the microphone is blocked, including
// while waiting for the caller to acknowledge an alert.
type QueueInfo struct {
	State     string `json:"state"`
	Presses   int    `json:"presses"`
	LastKey   string `json:"lastKey,omitempty"`
	CanReplay bool   `json:"canReplay,omitempty"`
	Greeting  string `json:"greeting,omitempty"`
}

type queueSession struct {
	queueAudio // audioMu
	speak      bool
	ctx        context.Context
	cancel     context.CancelFunc
	frames     chan []byte
	pressed    map[string]bool // only the service goroutine sends keys
}

var errQueueBusy = errors.New("请先接手排队中的通话")

func (s *Service) SetQueue(ctx context.Context, enable bool) error {
	return s.ConfigureQueue(ctx, enable, QueueOptions{})
}

type QueueOptions struct {
	SpeakOnHuman        bool   `json:"speakOnHuman"`
	InitialKey          string `json:"initialKey"`
	InitialKeyExpiresAt int64  `json:"initialKeyExpiresAt"` // UTC milliseconds
	Revision            *int   `json:"queueRevision"`
}

var errExpiredKey = errors.New("按键提示已过期，请听清最新提示后再操作")

// initialKey comes from an explicit, local confirmation, never an inferred
// choice at the gateway. The normal start action leaves it empty.
func (s *Service) ConfigureQueue(ctx context.Context, enable bool, options QueueOptions) error {
	speak, initialKey := options.SpeakOnHuman, options.InitialKey
	deadline := time.UnixMilli(options.InitialKeyExpiresAt)
	if (initialKey != "" || speak) && options.Revision == nil {
		return errStaleCall
	}
	if initialKey != "" && (time.Until(deadline) <= 0 || time.Until(deadline) > 6*time.Second) {
		return errExpiredKey
	}
	started := time.Now()
	if initialKey != "" && (!enable || len(initialKey) != 1 || !strings.Contains("0123456789*#", initialKey)) {
		return errors.New("开始等候时只能确认一个数字、星号或井号")
	}
	a := target(ctx)
	if a.Generation == "" || a.Stream == "" || a.State != "owned" {
		return errStaleCall
	}
	return s.Do(ctx, func(ctx context.Context, m *modem.Modem) error {
		if err := s.refreshTarget(ctx, m); err != nil {
			return err
		}
		t := s.mediaTarget()
		if t == nil || t.info.Incoming || t.info.State != modem.CallActive ||
			!s.allowed(ctx, t, "owned") || !a.sameOwner(t.info.Owner) {
			return errStaleCall
		}
		if options.Revision != nil && *options.Revision != t.info.QueueRevision {
			return errStaleCall
		}
		if !enable {
			t.info.QueueRevision++
			s.stopQueue(t)
			s.setQueueState(t, nil)
			return nil
		}
		if t.info.Queue != nil {
			if t.queue != nil {
				return nil
			}
			return errQueueBusy
		}
		if !s.soleQueueOwner(t) {
			return errors.New("请在单通外呼接通声音后使用 AI 帮我等")
		}
		if s.opts.Queue == nil {
			return errors.New("未配置排队语音识别")
		}
		if err := s.opts.Queue.QueueReady(ctx); err != nil {
			return err
		}
		if initialKey != "" {
			if err := s.refreshTarget(ctx, m); err != nil {
				return err
			}
			if s.mediaTarget() != t || !s.soleQueueOwner(t) || !s.allowed(ctx, t, "owned") {
				return errStaleCall
			}
			if !time.Now().Before(deadline) || time.Since(started) > 2*time.Second {
				return errExpiredKey
			}
		}
		if err := ctx.Err(); err != nil {
			return err
		}

		s.audioMu.Lock()
		b := s.audio
		if b == nil || b.generation != t.info.Generation || s.ai != nil || s.revoked[a.Phone] {
			s.audioMu.Unlock()
			return errors.New("通话声音未就绪，请稍后重试")
		}
		listen, cancel := context.WithCancel(context.WithoutCancel(ctx))
		q := &queueSession{ctx: listen, cancel: cancel, frames: make(chan []byte, 75),
			queueAudio: queueAudio{rate: plainRate(b.rate)}, speak: speak && !t.greeted}
		b.queue = q
		// Discard buffered speech as well as blocking new writes. The
		// microphone must not play old samples when the caller returns.
		for len(b.up) > 0 {
			select {
			case <-b.up:
			default:
			}
		}
		s.audioMu.Unlock()
		t.queue = q
		info := &QueueInfo{State: "starting", Greeting: "off"}
		if q.speak {
			info.Greeting = "armed"
		}
		if initialKey != "" {
			if !s.soleQueueOwner(t) || ctx.Err() != nil {
				s.stopQueue(t)
				return errStaleCall
			}
			if !time.Now().Before(deadline) {
				s.stopQueue(t)
				return errExpiredKey
			}
			if err := sendQueueKey(ctx, s.line(m), t.info.ID, initialKey); err != nil {
				s.stopQueue(t)
				return friendly(err)
			}
			info.LastKey, info.Presses = initialKey, 1
		}
		s.setQueueState(t, info)
		go s.runQueue(q, q.rate)
		return nil
	})
}

// Called only on the session goroutine, never from the audio or ASR threads.
func (s *Service) stopQueue(t *trackedCall) {
	if t.queue == nil && t.handoff == nil {
		return
	}
	if t.queue != nil {
		t.queue.cancel()
	}
	s.audioMu.Lock()
	if b := s.audio; b != nil && b.generation == t.info.Generation {
		if b.queue == t.queue {
			b.queue = nil
		}
		b.greeting = nil
	}
	s.audioMu.Unlock()
	t.queue = nil
	t.handoff = nil
}

func (s *Service) stopQueues() {
	for _, t := range s.calls.tracked {
		s.stopQueue(t)
	}
}

func (s *Service) setQueueState(t *trackedCall, info *QueueInfo) {
	if info == nil || info.State == "error" {
		s.stopQueue(t)
	}
	t.info.Queue = info
	s.audioMu.Lock()
	if s.media.Generation == t.info.Generation {
		s.media.Queue = info
		s.media.QueueRevision = t.info.QueueRevision
	}
	s.audioMu.Unlock()
	s.update(func(v *Snapshot) {
		v.Calls = slices.Clone(v.Calls)
		for i := range v.Calls {
			if v.Calls[i].Generation == t.info.Generation {
				v.Calls[i].Queue = info
				v.Calls[i].QueueRevision = t.info.QueueRevision
			}
		}
	})
}

// A change of leg must stop transcription before the audio bridge can move.
// Keep the microphone locked even on resume until an explicit takeover.
func (s *Service) checkQueue(t *trackedCall) {
	if t.queue == nil && t.handoff == nil {
		return
	}
	info := *t.info.Queue
	switch {
	case !s.soleQueueOwner(t):
		info.State, info.CanReplay = "attention", false
		if info.Greeting == "playing" {
			info.Greeting = "interrupted"
		} else {
			info.Greeting = "off"
		}
		s.stopQueue(t)
	case t.queue != nil && t.queue.ctx.Err() != nil:
		info.State, info.Greeting = "error", "off"
		s.stopQueue(t)
	case t.handoff != nil && info.Greeting == "playing":
		s.audioMu.Lock()
		g := t.handoff.greeting
		switch {
		case g != nil && g.finished:
			info.Greeting = "played"
		case g == nil || s.audio == nil || s.audio.greeting != g || time.Now().After(g.until):
			info.Greeting = "interrupted"
			if s.audio != nil && s.audio.greeting == g {
				s.audio.greeting = nil
			}
		}
		s.audioMu.Unlock()
	}
	if info != *t.info.Queue {
		t.info.Queue = &info
	}
}

func (s *Service) runQueue(q *queueSession, rate int) {
	// Even a normal EOF needs attention unless the final event already
	// stopped this exact session. No transcript or provider error is logged.
	_ = s.opts.Queue.ListenQueue(q.ctx, rate, q.frames, func(event QueueEvent) {
		if q.ctx.Err() != nil {
			return
		}
		if event.Kind == "waiting" || event.Kind == "speech" {
			// Neither changes the call. The session may be busy for seconds,
			// while the sound to listen to piles up behind this callback.
			s.audioMu.Lock()
			q.early = event.Kind == "speech" && event.Early
			s.audioMu.Unlock()
			return
		}
		if event.Kind == "human" || event.Kind == "attention" {
			s.unmuteQueue(q)
		}
		s.queueEvent(q, event)
	})
	if q.ctx.Err() == nil {
		s.unmuteQueue(q)
		s.queueEvent(q, QueueEvent{Kind: "error"})
	}
}

// The owner is needed now. A busy session may take the event only seconds
// later, while the other party already speaks and nobody listens to the feed.
func (s *Service) unmuteQueue(q *queueSession) {
	s.audioMu.Lock()
	q.over = true
	s.audioMu.Unlock()
}

func (s *Service) queueEvent(q *queueSession, event QueueEvent) {
	kind, key := event.Kind, event.Key
	start := time.Now()
	limit := 5 * time.Second
	if kind == "human" || kind == "attention" {
		limit = time.Minute // giving up would lose the replay
	}
	ctx, cancel := context.WithTimeout(q.ctx, limit)
	defer cancel()
	err := s.Do(ctx, func(ctx context.Context, m *modem.Modem) error {
		t := s.mediaTarget()
		if t == nil || t.queue != q || q.ctx.Err() != nil {
			return nil
		}
		if kind == "press" && q.pressed[event.ItemID] {
			return nil
		}
		if kind == "press" || kind == "human" || kind == "attention" {
			// Re-check the physical call just before a key or announcement.
			if err := s.updateCalls(ctx, m); err != nil {
				kind = "error"
			}
			if t.queue != q || s.mediaTarget() != t {
				return nil
			}
		}
		info := *t.info.Queue
		switch kind {
		case "ready":
			s.audioMu.Lock()
			q.activate(time.Now())
			q.early = false
			s.audioMu.Unlock()
			if info.State == "waiting" {
				return nil
			}
			info.State = "waiting"
		case "press":
			s.audioMu.Lock()
			q.early = false
			s.audioMu.Unlock()
			switch {
			case event.ItemID == "" || len(key) != 1 || !strings.Contains("0123456789*#", key) ||
				info.State != "waiting" || ctx.Err() != nil || !s.soleQueueOwner(t) || time.Since(start) > time.Second ||
				!event.Expires.IsZero() && !time.Now().Before(event.Expires):
				info.State = "attention"
				info.Greeting = "off"
				s.stopQueue(t)
			case sendQueueKey(ctx, s.line(m), t.info.ID, key) != nil:
				info.State = "error"
			default:
				if q.pressed == nil {
					q.pressed = make(map[string]bool)
				}
				q.pressed[event.ItemID] = true
				info.Presses++
				info.LastKey = key
			}
		case "human", "attention":
			if !s.soleQueueOwner(t) || ctx.Err() != nil {
				info.State, info.Greeting = "attention", "off"
				s.stopQueue(t)
			} else {
				if time.Since(start) > time.Second || !event.Expires.IsZero() && !time.Now().Before(event.Expires) {
					event.Confident = false
				}
				s.handoffQueue(t, q, event, &info)
			}
		default:
			info.State = "error"
		}
		if info.State == "error" {
			info.Greeting = "off"
		}
		s.setQueueState(t, &info)
		return nil
	})
	if err != nil {
		q.cancel()
	}
}

func sendQueueKey(ctx context.Context, line VoiceLine, id int, key string) error {
	if targeted, ok := line.(interface {
		SendDTMFFor(context.Context, int, string) error
	}); ok {
		return targeted.SendDTMFFor(ctx, id, key)
	}
	// AT+VTS addresses the active call. The latest CLCC poll above must
	// show just this one call before we reach this point.
	return line.SendDTMF(ctx, key)
}
