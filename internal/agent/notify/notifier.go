package notify

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"sync"
	"time"

	"github.com/f0rmatting/haobot/internal/agent/service"
	"github.com/f0rmatting/haobot/internal/agent/store"
)

const (
	// classifyWait is how long a new SMS waits for its category before it
	// is pushed without one.
	classifyWait = 20 * time.Second
	queueSize    = 200
)

// Notifier turns new messages and call events into notes and sends them to
// every enabled channel. Each channel has its own queue, so one that is
// down does not hold up the others, and retries through network trouble.
type Notifier struct {
	Config func(context.Context) (Config, error)
	Store  *store.Store
	// ClassifierReady reports whether new SMS get a category soon, worth
	// waiting for.
	ClassifierReady func(context.Context) bool
	Log             *slog.Logger
	// Note records an event in the log the UI shows.
	Note func(ctx context.Context, level, text string)
	// Name gives the phone book's name for a number, or "".
	Name func(number string) string

	Telegram Telegram
	Bots     Bots
	// Bark sends notifications to a Bark device.
	Bark Bark
	// Apple sends to the 号码托管 app and rings its call screen; nil when
	// not wired up.
	Apple *Apple

	once   sync.Once
	queues map[Kind]chan Note

	mu      sync.Mutex
	failing map[Kind]bool // the last send failed; logged once until it recovers
}

func (n *Notifier) init() {
	n.once.Do(func() {
		n.queues = map[Kind]chan Note{}
		for _, k := range Kinds {
			n.queues[k] = make(chan Note, queueSize)
		}
		n.failing = map[Kind]bool{}
	})
}

// Run sends queued notes until ctx ends.
func (n *Notifier) Run(ctx context.Context) {
	n.init()
	var wg sync.WaitGroup
	for kind, queue := range n.queues {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-ctx.Done():
					return
				case note := <-queue:
					n.deliver(ctx, kind, note)
				}
			}
		}()
	}
	wg.Wait()
}

// enqueue queues a note for every channel that is ready.
func (n *Notifier) enqueue(cfg Config, note Note) {
	n.init()
	for _, k := range Kinds {
		if !cfg.Ready(k) {
			continue
		}
		select {
		case n.queues[k] <- note:
		default:
			n.Log.Warn("push queue full, message dropped", "channel", k)
		}
	}
}

// Send delivers a note to one channel now, without retrying; the settings
// page's test button uses it.
func (n *Notifier) Send(ctx context.Context, kind Kind, cfg Config, note Note) error {
	switch kind {
	case KindTelegram:
		return n.Telegram.Send(ctx, cfg.Telegram, note.HTML())
	case KindBark:
		return n.Bark.Send(ctx, cfg.Bark, note)
	case KindApple:
		if n.Apple == nil {
			return &appleError{text: "苹果推送没有接好"}
		}
		return n.Apple.Send(ctx, note)
	}
	return n.Bots.Send(ctx, kind, cfg.Webhook(kind), note)
}

// retryable tells how long to wait before retrying err, or false when
// retrying cannot help.
func retryable(err error, attempt int) (time.Duration, bool) {
	delays := []time.Duration{2 * time.Second, 5 * time.Second, 15 * time.Second, time.Minute, 3 * time.Minute}
	if attempt >= len(delays) {
		return 0, false
	}
	wait := delays[attempt]
	var api *apiError
	if errors.As(err, &api) {
		if api.permanent() {
			return 0, false
		}
		if api.RetryAfter > 0 {
			wait = api.RetryAfter
		}
	}
	var bot *botError
	if errors.As(err, &bot) {
		if bot.permanent {
			return 0, false
		}
		if bot.limited && wait < time.Minute {
			wait = time.Minute // the group bots count per minute
		}
	}
	var apple *appleError
	if errors.As(err, &apple) {
		if !apple.retry {
			return 0, false
		}
		wait = max(wait, apple.wait)
	}
	return wait, true
}

// deliver sends one note, retrying transient failures for a few minutes.
func (n *Notifier) deliver(ctx context.Context, kind Kind, note Note) {
	var err error
	for attempt := 0; ; attempt++ {
		cfg, cerr := n.Config(ctx)
		if cerr != nil || !cfg.Ready(kind) {
			return // turned off meanwhile
		}
		if err = n.Send(ctx, kind, cfg, note); err == nil {
			n.setFailing(ctx, kind, nil)
			return
		}
		wait, ok := retryable(err, attempt)
		if !ok {
			break
		}
		if attempt == 0 {
			n.setFailing(ctx, kind, err)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
	}
	n.setFailing(ctx, kind, err)
}

// setFailing logs the first failure of an outage and its recovery.
func (n *Notifier) setFailing(ctx context.Context, kind Kind, err error) {
	n.init()
	n.mu.Lock()
	was := n.failing[kind]
	n.failing[kind] = err != nil
	n.mu.Unlock()
	switch {
	case err != nil && !was:
		n.note(ctx, "warn", kind.Label()+" 推送失败，会自动重试："+err.Error())
	case err == nil && was:
		n.note(ctx, "info", kind.Label()+" 推送已恢复")
	}
}

func (n *Notifier) note(ctx context.Context, level, text string) {
	if n.Note != nil {
		n.Note(ctx, level, text)
	} else {
		n.Log.Warn(text)
	}
}

// Messages queues incoming text messages for the enabled channels.
func (n *Notifier) Messages(msgs []store.Message) {
	ctx := context.Background()
	cfg, err := n.Config(ctx)
	if err != nil || !cfg.Any() || !cfg.Rules.SMS {
		return
	}
	for _, m := range msgs {
		if m.Direction == store.DirectionOut || m.Binary {
			continue
		}
		go n.pushMessage(ctx, m.ID)
	}
}

func (n *Notifier) pushMessage(ctx context.Context, id int64) {
	m, err := n.Store.GetMessage(ctx, id)
	if err != nil {
		return
	}
	barkQueued := false
	if m.Category == "" && n.ClassifierReady != nil && n.ClassifierReady(ctx) {
		cfg, err := n.Config(ctx)
		if err != nil || !cfg.Rules.SMS {
			return
		}
		// Bark and Apple can offer a code immediately unless category filters
		// decide whether this SMS may be pushed. Other channels keep their
		// usual tags.
		if m.Kind == store.KindSMS && (cfg.Bark.Ready() || cfg.Apple.Ready()) && len(cfg.Rules.SkipCategories) == 0 {
			n.enqueue(Config{Bark: cfg.Bark, Apple: cfg.Apple}, n.messageNote(ctx, m, cfg.Rules.MaskCodes))
			barkQueued = true
			cfg.Bark.Enabled, cfg.Apple = false, AppleConfig{}
			if !cfg.Any() {
				return
			}
		}
		deadline := time.Now().Add(classifyWait)
		for m.Category == "" && time.Now().Before(deadline) {
			time.Sleep(time.Second)
			m, err = n.Store.GetMessage(ctx, id)
			if err != nil {
				return
			}
		}
	}
	cfg, err := n.Config(ctx)
	if err != nil || !cfg.Rules.wantsSMS(m.Category) {
		return
	}
	if barkQueued {
		cfg.Bark.Enabled, cfg.Apple = false, AppleConfig{}
	}
	n.enqueue(cfg, n.messageNote(ctx, m, cfg.Rules.MaskCodes))
}

func (n *Notifier) messageNote(ctx context.Context, m store.Message, maskCodes bool) Note {
	return MessageNote(m, n.name(m.Peer), n.deviceName(ctx, m.DeviceID), maskCodes)
}

// Call pushes a call event when the rules ask for it.
func (n *Notifier) Call(e service.CallEvent) {
	cfg, err := n.Config(context.Background())
	if err != nil {
		return
	}
	switch e.Kind {
	case service.CallEventAssistant:
		n.assistantNote(cfg, e)
		return
	case service.CallEventRinging:
		if !e.Quiet {
			// The phones' call screen rings whatever the rules say; the
			// notification queue would only repeat it.
			n.ring(cfg, e)
			cfg.Apple = AppleConfig{}
		}
		if !cfg.Rules.Ringing {
			return
		}
		if e.Quiet {
			// Only Bark and Apple get a passive alert. Other channels stay silent.
			cfg = Config{Bark: cfg.Bark, Apple: cfg.Apple}
		}
	case service.CallEventMissed:
		if !cfg.Rules.Missed {
			return
		}
	case service.CallEventNote:
		var s summary
		json.Unmarshal([]byte(e.Record.Summary), &s)
		if !cfg.Rules.wantsSummary(s.Category, s.Urgency) {
			return
		}
	default:
		return
	}
	n.enqueue(cfg, CallNote(e, n.name(e.Record.Peer)))
}

func (n *Notifier) name(number string) string {
	if n.Name == nil {
		return ""
	}
	return n.Name(number)
}

func (n *Notifier) deviceName(ctx context.Context, id string) string {
	if dev, err := n.Store.GetDevice(ctx, id); err == nil {
		return dev.Name
	}
	return ""
}
