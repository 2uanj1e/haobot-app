package service

// handoff: tells the owner when calls cannot come in on a card for some
// minutes, and when they can again. Without it such a card just stays
// silent: the callers hear that it is out of reach, and nothing is recorded.

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"sync"
	"time"

	"github.com/f0rmatting/haobot/internal/agent/modem"
	"github.com/f0rmatting/haobot/internal/agent/store"
)

// Outage is a time during which calls could not come in on a card.
type Outage struct {
	// ID is the same in the notices of one outage and says nothing of the
	// card.
	ID       string    `json:"id"`
	DeviceID string    `json:"-"`
	Device   string    `json:"-"` // the card's name
	Since    time.Time `json:"since"`
	Until    time.Time `json:"-"` // zero while it lasts
	Reason   string    `json:"reason"`
	// CanSwitch is set when the module works, so the calls could go through
	// its own VoLTE instead of the host; CanRetry when they should already,
	// and choosing that again may bring them back.
	CanSwitch bool `json:"-"`
	CanRetry  bool `json:"-"`
	// Left is what is still not as it should be once the outage is over.
	Left string `json:"-"`
}

// OutageTimes are how long an outage has to last before it is told, how
// long calls have to work before it is over, and how often to look.
type OutageTimes struct{ Grace, Steady, Every time.Duration }

// DefaultOutageTimes leaves room for a start: a module that reboots and a
// host line that registers take 2 to 3 minutes.
var DefaultOutageTimes = OutageTimes{Grace: 5 * time.Minute, Steady: time.Minute, Every: 10 * time.Second}

// outageKey keeps the watched cards and the outages told, so one told before
// a restart is not told again, and its end is.
const outageKey = "outages"

type outages struct {
	mu    sync.Mutex
	cards map[string]*outageCard // by device id
}

// outageCard is a watched card. A card is watched once its SIM was on the
// network, or once its calls should go through the host; a spare module
// without a SIM is not.
type outageCard struct {
	since time.Time // calls cannot come in since; zero while they can
	up    time.Time // they can again since, but not for long enough yet
	why   string
	told  *Outage
}

// WatchOutages looks after the cards until ctx ends and tells of each outage
// twice: when it has lasted for t.Grace, and when it is over.
func (m *Manager) WatchOutages(ctx context.Context, t OutageTimes, tell func(Outage)) {
	m.loadOutages(ctx)
	ticker := time.NewTicker(t.Every)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		for _, o := range m.checkOutages(ctx, time.Now(), t) {
			if ctx.Err() != nil {
				return
			}
			tell(o)
		}
	}
}

// Outage returns since when calls cannot come in on a card; zero if they
// can.
func (m *Manager) Outage(deviceID string) time.Time {
	m.outages.mu.Lock()
	defer m.outages.mu.Unlock()
	if c := m.outages.cards[deviceID]; c != nil {
		return c.since
	}
	return time.Time{}
}

func (m *Manager) loadOutages(ctx context.Context) {
	told := map[string]*Outage{}
	raw, err := m.store.Setting(ctx, outageKey)
	if err == nil && raw != "" {
		err = json.Unmarshal([]byte(raw), &told)
	}
	if err != nil {
		m.log.Warn("read the outages", "error", err)
	}
	m.outages.mu.Lock()
	defer m.outages.mu.Unlock()
	m.outages.cards = map[string]*outageCard{}
	for id, o := range told {
		c := &outageCard{}
		if o != nil {
			c.since, c.why, c.told = o.Since, o.Reason, o
		}
		m.outages.cards[id] = c
	}
}

// checkOutages looks at every card and returns the outages to tell.
func (m *Manager) checkOutages(ctx context.Context, now time.Time, t OutageTimes) []Outage {
	live := map[string]Snapshot{}
	for _, s := range m.Services() {
		if snap := s.Snapshot(); snap.Device.ID != "" {
			live[snap.Device.ID] = snap
		}
	}
	m.outages.mu.Lock()
	defer m.outages.mu.Unlock()
	cards := m.outages.cards
	changed := false
	for id, snap := range live {
		if cards[id] == nil && (snap.Voice.Choice.Host || snap.Modem.SIM == modem.SIMReady && snap.Modem.Registered) {
			cards[id], changed = &outageCard{}, true
		}
	}
	var out []Outage
	for id, c := range cards {
		snap, on := live[id]
		// While a module does not answer, its session does not hear of a new
		// name or that the owner disabled the card.
		d, err := m.store.GetDevice(ctx, id)
		switch {
		case err == nil:
			snap.Device = d
		case on:
		case errors.Is(err, store.ErrNotFound): // the owner removed it
			delete(cards, id)
			changed = true
			continue
		default:
			continue
		}
		line := snap.CallLine()
		if !on && line.State == LineDown { // unplugged, or not back from a restart
			line.Reason = "找不到模组，可能是没通电或 USB 松了"
		}
		was := c.told
		if o := c.look(now, t, line); o != nil {
			o.DeviceID, o.Device = id, snap.Device.Name
			if o.Until.IsZero() {
				o.CanSwitch = line.Host && snap.CanRetry()
				o.CanRetry = !line.Host && snap.CanRetry()
			} else {
				o.Left = line.Reason
			}
			out = append(out, *o)
		}
		changed = changed || c.told != was
	}
	if changed {
		m.saveOutages(ctx)
	}
	return out
}

// look takes in the state of the card's calls and returns the outage to
// tell, if any.
func (c *outageCard) look(now time.Time, t OutageTimes, line CallLine) *Outage {
	switch line.State {
	case LineOff:
		*c = outageCard{}
	case LineOK:
		if c.since.IsZero() {
			return nil
		}
		if c.up.IsZero() {
			c.up = now
		}
		if now.Sub(c.up) < t.Steady {
			return nil // it may drop again at once
		}
		var over *Outage
		if c.told != nil {
			o := *c.told
			o.Until = c.up
			over = &o
		}
		*c = outageCard{}
		return over
	default:
		c.up = time.Time{}
		if c.since.IsZero() {
			c.since = now
		}
		// The last failure says more than the try that follows it.
		if line.State == LineDown || c.why == "" {
			c.why = line.Reason
		}
		if c.told == nil && now.Sub(c.since) >= t.Grace {
			c.told = &Outage{ID: rand.Text()[:12], Since: c.since, Reason: c.why}
			o := *c.told
			return &o
		}
	}
	return nil
}

// saveOutages stores the watched cards. m.outages.mu is held.
func (m *Manager) saveOutages(ctx context.Context) {
	told := map[string]*Outage{}
	for id, c := range m.outages.cards {
		told[id] = c.told
	}
	raw, err := json.Marshal(told)
	if err == nil {
		err = m.store.SetSetting(ctx, outageKey, string(raw))
	}
	if err != nil {
		m.log.Warn("store the outages", "error", err)
	}
}
