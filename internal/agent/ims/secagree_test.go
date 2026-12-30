package ims

import (
	"net"
	"net/netip"
	"slices"
	"testing"
	"time"

	"github.com/f0rmatting/haobot/internal/agent/simims"
)

// Where the answers to UDP requests at port-us go, by the Via of the
// request and where sipgo would send them.
func TestAnswersLeaveFrom(t *testing.T) {
	sec := &secSet{offer: offer{uc: 31000, us: 31100}, server: mechanism{portC: 5100, portS: 5102}, pcscf: pcscfAddr}
	at := func(port uint16) netip.AddrPort { return netip.AddrPortFrom(pcscfAddr, port) }
	host := "[" + pcscfAddr.String() + "]"
	other := netip.AddrPortFrom(netip.MustParseAddr("fd8a:1::9"), 5102)
	for name, c := range map[string]struct {
		via  string // without the branch
		to   netip.AddrPort
		from uint16 // 0 for port-us itself
		dest netip.AddrPort
	}{
		"port-s in the Via":             {host + ":5102", at(5102), 31000, at(5102)},
		"sipgo's own 200 to a CANCEL":   {host + ":5102", at(5100), 31000, at(5102)},
		"no port in the Via":            {host, at(5060), 31000, at(5102)},
		"5060 in the Via":               {host + ":5060", at(5060), 31000, at(5102)},
		"rport":                         {host + ":5102;rport=5100;received=" + pcscfAddr.String(), at(5100), 0, at(5100)},
		"rport without a value":         {host + ":5102;rport", at(5100), 0, at(5100)},
		"port-c in the Via":             {host + ":5100", at(5100), 0, at(5100)},
		"a name in the Via":             {"pcscf.example:5102", at(5102), 31000, at(5102)},
		"somebody other than our proxy": {host + ":5102", other, 0, other},
	} {
		t.Run(name, func(t *testing.T) {
			msg := "SIP/2.0 200 OK\r\nVia: SIP/2.0/UDP " + c.via + ";branch=z9hG4bK1\r\n" +
				"From: <sip:a@example>;tag=1\r\nTo: <sip:b@example>;tag=2\r\nCall-ID: 1\r\nCSeq: 1 CANCEL\r\nContent-Length: 0\r\n\r\n"
			if from, dest := sec.answers()([]byte(msg), c.to); from != c.from || dest != c.dest {
				t.Fatalf("from %d to %v, want from %d to %v", from, dest, c.from, c.dest)
			}
		})
	}
}

// When superseded SAs go: those nothing was accepted over at once, others at
// the end of their registration, or soon after the P-CSCF uses the new ones.
func TestSupersededSAsGo(t *testing.T) {
	old := pendingFor
	pendingFor = 2 * time.Second // half of it is what a slow machine may be late
	t.Cleanup(func() { pendingFor = old })
	e := setup(t, options{core: simims.Config{TCP: true}})
	waitFor(t, 3*time.Second, "the subscription", e.subscribed)
	u := e.ua
	u.mu.Lock()
	r := u.reg
	u.mu.Unlock()
	stale := func(worked bool, uc, pc uint16, until time.Duration) *secSet {
		s := &secSet{offer: offer{uc: uc, us: r.sec.us}, server: mechanism{portC: pc, portS: 5102}, pcscf: pcscfAddr, worked: worked}
		u.mu.Lock()
		defer u.mu.Unlock()
		if err := u.ep.Listen(uc); err != nil {
			t.Fatal(err)
		}
		r.stale = append(r.stale, s)
		r.saEnd = time.Now().Add(until)
		u.supersede(r)
		return s
	}
	there := func(s *secSet) bool {
		u.mu.Lock()
		defer u.mu.Unlock()
		in := slices.Contains(r.stale, s)
		if err := u.ep.Divert(s.uc, nil); (err == nil) != in {
			t.Fatalf("listed %v, but its port: %v", in, err)
		}
		return in
	}
	if there(stale(false, 41000, 5190, time.Hour)) {
		t.Fatal("SAs nothing was accepted over stay")
	}
	s := stale(true, 41001, 5190, pendingFor/2)
	if !there(s) {
		t.Fatal("gone before their time")
	}
	waitFor(t, 2*pendingFor, "their end", func() bool { return !there(s) })

	s = stale(true, 41002, 5190, time.Hour)
	from := func(port uint16) net.Addr { return net.UDPAddrFromAddrPort(netip.AddrPortFrom(pcscfAddr, port)) }
	us := net.UDPAddrFromAddrPort(netip.AddrPortFrom(ueAddr, r.sec.us))
	u.heard(us, from(5190))
	time.Sleep(3 * pendingFor / 2)
	if !there(s) {
		t.Fatal("gone while the P-CSCF uses them")
	}
	u.heard(us, from(r.sec.server.portC))
	time.Sleep(pendingFor / 2)
	u.heard(us, from(r.sec.server.portC)) // does not put it off
	if !there(s) {
		t.Fatal("gone with transactions under way")
	}
	waitFor(t, 19*pendingFor/20, "the end of what was under way", func() bool { return !there(s) })

	// What really comes in counts. And a P-CSCF that keeps its client port
	// keeps its connection from it.
	s = stale(true, 41004, 5190, time.Hour)
	if err := e.core.Invite(testNumber, caller); err != nil {
		t.Fatal(err)
	}
	callIs(t, e, Incoming)
	waitFor(t, 3*pendingFor, "the end after a real message", func() bool { return !there(s) })
	pc := r.sec.server.portC
	gone := stale(false, 41003, pc, 0)
	time.Sleep(500 * time.Millisecond) // for the connection's reader
	if there(gone) || !u.ep.HangUp(netip.AddrPortFrom(pcscfAddr, pc)) {
		t.Fatal("the connection over the SAs in use was closed")
	}
}
