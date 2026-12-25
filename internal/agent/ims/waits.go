package ims

import (
	"errors"
	"net/netip"
	"slices"
	"sync"
	"time"
)

// Waits is what a SIM's network has asked for: until when it wants no
// REGISTER, at one P-CSCF or at any, and where one failed last. It outlives
// the UAs that share it, so a new one on a new data connection neither asks
// a P-CSCF too early nor begins again with the one that just failed. The
// zero value is ready to use.
type Waits struct {
	mu   sync.Mutex
	all  time.Time                // no REGISTER anywhere before this
	each map[netip.Addr]time.Time // nor at this P-CSCF before this
	last netip.Addr               // where a REGISTER failed last; zero after one that worked
}

// Until is when the next REGISTER may go; now, if past or zero.
func (w *Waits) Until() time.Time {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.all
}

// pick is the P-CSCF of list to ask next, and not before when: the first
// after the one that failed last that may be asked now, or else the one that
// may be asked soonest. In that case Until says when from then on.
func (w *Waits) pick(list []netip.Addr) (next netip.Addr, free time.Time) {
	w.mu.Lock()
	defer w.mu.Unlock()
	now, first := time.Now(), slices.Index(list, w.last)+1
	for i := range list {
		a := list[(first+i)%len(list)]
		at := w.each[a]
		if !now.Before(at) {
			return a, w.all
		}
		if i == 0 || at.Before(free) {
			next, free = a, at
		}
	}
	if w.all.Before(free) {
		w.all = free
	}
	return next, w.all
}

// failed takes in why a registration at a P-CSCF failed. How long to stay
// away is the network's to say (TS 24.229 5.1.1.2.1). A 503 speaks for its
// P-CSCF alone, so another may be asked. Any other refusal mostly comes from
// behind the P-CSCF; the specification lets us ask the next one all the
// same, but that would only repeat it, so we stay away from all.
func (w *Waits) failed(at netip.Addr, err error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.last = at
	var no refusal
	var ended errRestart // by a NOTIFY that may name a wait too
	if errors.As(err, &ended) {
		no.after = ended.after
	} else {
		errors.As(err, &no)
	}
	if no.after <= 0 {
		return
	}
	until := time.Now().Add(no.after)
	switch {
	case no.code != 503:
		if w.all.Before(until) {
			w.all = until
		}
	case w.each[at].Before(until):
		if w.each == nil {
			w.each = map[netip.Addr]time.Time{}
		}
		w.each[at] = until
	}
}

// worked takes in that a REGISTER was accepted.
func (w *Waits) worked() {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.last = netip.Addr{}
}
