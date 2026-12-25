package ims

import (
	"testing"

	"github.com/emiago/sipgo/sip"
)

func TestOutboundProgress(t *testing.T) {
	c := newCall(1, false, Dialing, "1230000")
	c.dlg.RemoteTag = "dialog"
	u := &UA{calls: []*call{c}}
	check := func(wantRing, wantLive bool) {
		t.Helper()
		_, ring, live := u.ProgressFor(c.ID)
		if ring != wantRing || live != wantLive {
			t.Fatalf("state %v: got ring=%t live=%t, want %t %t", c.State, ring, live, wantRing, wantLive)
		}
	}
	check(false, false)
	u.inviteResponse(c, sip.NewResponse(183, "Session Progress"))
	check(false, true)
	u.inviteResponse(c, sip.NewResponse(180, "Ringing"))
	check(true, true)
	c.cancelled = true
	check(false, false)
	c.cancelled, c.Incoming = false, true
	check(false, false)
	c.Incoming, c.acked = false, true
	check(false, false)
	c.acked = false
	announcement := sip.NewResponse(183, "Session Progress")
	announcement.AppendHeader(sip.NewHeader("Reason", "Q.850;cause=21,SIP;cause=603"))
	u.inviteResponse(c, announcement)
	check(false, true)
	c.State = Active
	check(false, false)
	u.calls = nil
	check(false, false)
}
