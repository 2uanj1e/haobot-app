package ims

import (
	"errors"
	"net/netip"
	"strings"
	"testing"
	"time"
)

func TestWaits(t *testing.T) {
	a, b, c := netip.MustParseAddr("fd8a::a"), netip.MustParseAddr("fd8a::b"), netip.MustParseAddr("fd8a::c")
	list := []netip.Addr{a, b, c}
	busy := func(d time.Duration) error { return refusal{code: 503, after: d} }
	want := func(w *Waits, next netip.Addr, wait time.Duration) {
		t.Helper()
		got, free := w.pick(list)
		if d := time.Until(free); got != next || d > wait || (wait > 0 && d < wait-time.Second) {
			t.Fatalf("%v in %v, want %v in %v", got, d, next, wait)
		}
		if d := time.Until(w.Until()); wait > 0 && d < wait-time.Second {
			t.Fatalf("Until in %v", d)
		}
	}
	w := &Waits{}
	want(w, a, 0)
	w.failed(a, errors.New("no answer"))
	want(w, b, 0)
	w.failed(b, busy(2*time.Hour))
	want(w, c, 0)
	w.failed(c, busy(0))
	want(w, a, 0)
	w.failed(a, busy(3*time.Hour))
	want(w, c, 0) // b is still busy
	w.worked()
	want(w, c, 0) // a and b are
	w.failed(c, busy(time.Hour))
	want(w, c, time.Hour) // all are, c for the shortest

	w = &Waits{}
	w.failed(a, refusal{code: 404, after: time.Hour})
	want(w, b, time.Hour)
	w.failed(b, refusal{code: 404, after: time.Minute}) // the longer wait stays
	want(w, c, time.Hour)

	w = &Waits{}
	w.failed(a, errRestart{after: time.Hour})
	want(w, b, time.Hour)

	w = &Waits{last: netip.MustParseAddr("fd8a::d")} // of an earlier connection
	want(w, a, 0)
}

// A second UA on the same SIM keeps to what the network told the first.
func TestWaitsAcrossUAs(t *testing.T) {
	other := netip.MustParseAddr("fd8a:1::99")
	for name, list := range map[string][]netip.Addr{"another": {pcscfAddr, other}, "none": {pcscfAddr}} {
		t.Run(name, func(t *testing.T) {
			w := &Waits{}
			w.failed(pcscfAddr, refusal{code: 503, after: time.Hour})
			w.worked()
			var tr traces
			e := setup(t, options{config: func(c *Config) { c.PCSCF, c.Waits, c.Trace = list, w, tr.add }})
			waitFor(t, 3*time.Second, "an error", func() bool { return e.ua.State().Err != "" })
			if got := e.core.Requests(testNumber); len(got) != 0 {
				t.Fatalf("asked the busy P-CSCF: %q", got)
			}
			if waits := strings.Contains(e.ua.State().Err, "网络要求过一阵再登记"); waits != (len(list) == 1) || tr.has("→ REGISTER") == waits {
				t.Fatalf("%+v\n%s", e.ua.State(), strings.Join(tr.all(), "\n"))
			}
		})
	}
}

func TestSubscriptionOver(t *testing.T) {
	last := subscribeBackoff[len(subscribeBackoff)-1]
	for v, want := range map[string]struct {
		over  bool
		after time.Duration
	}{
		"active;expires=600":          {},
		"pending":                     {},
		"terminated":                  {over: true},
		"Terminated ; reason=timeout": {over: true},
		"terminated;reason=rejected":  {true, last},
		"terminated; reason=NoResource;retry-after=60": {true, last},
		"terminated;reason=probation;retry-after=7200": {true, 2 * time.Hour},
	} {
		if over, after := subscriptionOver(v); over != want.over || after != want.after {
			t.Errorf("%q: %v, %v", v, over, after)
		}
	}
}
