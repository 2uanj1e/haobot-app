// Package quality grades a call's voice by how much of it goes missing. The
// grades are meant to be shown, so they are coarse and do not flicker.
package quality

import "time"

// Level is how well a voice comes through. The zero value is that nobody
// knows yet.
type Level int

const (
	Unknown Level = iota
	Poor          // words are lost
	Fair          // short gaps
	Good
)

var names = [...]string{"", "poor", "fair", "good"}

func (l Level) String() string { return names[l] }

// Worse is the lower of two levels; one that is not known does not count.
func Worse(a, b Level) Level {
	if a == Unknown || b != Unknown && b < a {
		return b
	}
	return a
}

// Limits are the shares of the voice that have to be missing for a level, and
// the lower ones at which it is over again.
type Limits struct{ Fair, FairOver, Poor, PoorOver float64 }

// AMR loses quality from about 3% on (TS 26.114 tables C.4 and X.1), EVS
// stands twice as much (TR 26.952 annex D).
var (
	AMR = Limits{Fair: 0.03, FairOver: 0.01, Poor: 0.08, PoorOver: 0.05}
	EVS = Limits{Fair: 0.06, FairOver: 0.02, Poor: 0.15, PoorOver: 0.10}
)

// level grades a share, given the level so far.
func (l Limits) level(missing float64, now Level) Level {
	fair, poor := l.Fair, l.Poor
	if now == Poor {
		poor = l.PoorOver
	}
	if now == Poor || now == Fair {
		fair = l.FairOver
	}
	// At the limit itself it is worse on the way down, and better on the way up.
	over := func(limit, enter float64) bool { return missing > limit || missing == limit && limit == enter }
	switch {
	case over(poor, l.Poor):
		return Poor
	case over(fair, l.Fair):
		return Fair
	}
	return Good
}

const (
	step = time.Second
	// A level is about the last 5 s. Somebody who is silent sends little, so it
	// may take up to 20 s to have enough packets for one.
	shortest, longest = 5, 20
	enough            = 100 // packets
	// It takes 2 s to get worse and 10 s to get better. One bad moment does not
	// show at all: the worst second is left out, though no more than a second of
	// voice. What was missing for longer comes to light with the next packet and
	// counts all in one second.
	sinking, rising = 2, 10
	forgiven        = 50 // packets
)

type second struct{ due, missing int }

// Meter grades one flow of 20 ms packets. The zero value, with its Limits set,
// is ready. All times must come from one clock that does not go back.
type Meter struct {
	Limits Limits

	level         Level
	last          [longest]second // whole seconds, the newest first
	now           second          // the one that goes on
	since         time.Time       // when it began
	seconds       int             // whole ones, since nothing was known
	worse, better int             // seconds in a row
	worst         float64
}

// Add takes in that due more packets should have come, of which missing did
// not. A packet that comes after all makes missing negative.
func (m *Meter) Add(now time.Time, due, missing int) {
	m.at(now)
	m.now.due += due
	m.now.missing += missing
}

// Level is the grade at present.
func (m *Meter) Level(now time.Time) Level {
	m.at(now)
	return m.level
}

// Worst is the largest share that was missing in any 5 s so far.
func (m *Meter) Worst() float64 { return m.worst }

// Restart forgets what the level is about, but not Worst.
func (m *Meter) Restart(now time.Time) {
	*m = Meter{Limits: m.Limits, since: now, worst: m.worst}
}

// at closes the seconds that are over.
func (m *Meter) at(now time.Time) {
	if m.since.IsZero() {
		m.since = now
	}
	if now.Sub(m.since) > longest*step { // nothing of what we have is recent
		m.Restart(now)
		return
	}
	for now.Sub(m.since) >= step {
		copy(m.last[1:], m.last[:])
		m.last[0], m.now = m.now, second{}
		m.since = m.since.Add(step)
		m.judge()
	}
}

func (m *Meter) judge() {
	m.seconds++
	var sum, most second
	parts := 0
	for i, s := range m.last {
		if s.due > 0 {
			parts++
		}
		sum.due += s.due
		sum.missing += s.missing
		if s.missing > most.missing {
			most = s
		}
		if i+1 >= shortest && sum.due >= enough && parts >= 2 {
			break
		}
	}
	if sum.due == 0 {
		m.level, m.seconds, m.worse, m.better = Unknown, 0, 0, 0
		return
	}
	if sum.due < enough || parts < 2 { // reports tell of 5 s at once
		return // too few to tell: it stays as it was
	}
	m.worst = max(m.worst, float64(sum.missing)/float64(sum.due))
	over := max(0, most.missing-forgiven)
	sum.due, sum.missing = sum.due-most.due+over, sum.missing-most.missing+over
	next := m.Limits.level(max(0, float64(sum.missing)/float64(max(1, sum.due))), m.level)
	switch {
	case m.level == Unknown:
		if next == Good || m.seconds >= shortest {
			m.level = next
		}
	case next < m.level:
		m.better = 0
		if m.worse++; m.worse >= sinking {
			m.level, m.worse = next, 0
		}
	case next > m.level:
		m.worse = 0
		if m.better++; m.better >= rising {
			m.level, m.better = next, 0
		}
	default:
		m.worse, m.better = 0, 0
	}
}
