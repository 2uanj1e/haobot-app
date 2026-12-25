package simims

import (
	"net/netip"
	"testing"
	"time"
)

// After a new authentication the core goes on over the old SAs, but for the
// answer to the REGISTER itself.
func TestClientPorts(t *testing.T) {
	ue := netip.MustParseAddr("fd8a:2::1")
	set := func(theirs, ours uint16) *saSet { return &saSet{ue: ue, mech: ueMech{portC: theirs}, portC: ours} }
	s := &subscriber{old: set(31100, 5100), current: set(31104, 5103), from: 31104, saEnd: time.Now().Add(time.Hour)}
	c := &Core{subs: map[string]*subscriber{"": s}}
	check := func(what string, want, answer uint16) {
		t.Helper()
		got, ok := c.registerPort(ue)
		if port := c.clientPort(ue); port != want || got != answer || !ok {
			t.Fatalf("%s: port %d, answer to REGISTER from %d (%v)", what, port, got, ok)
		}
	}
	check("before the UE uses them", 5100, 5103)
	s.saEnd = time.Now().Add(time.Second)
	check("when the old ones are about to end", 5103, 5103)
	s.saEnd, s.moved = time.Now().Add(time.Hour), true
	check("once the UE uses them", 5103, 5103)
	s.from, s.pending = 31108, &pendingAuth{sas: set(31108, 5104)}
	check("refused", 5103, 5104)
}
