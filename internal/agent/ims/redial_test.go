package ims

import (
	"testing"

	"github.com/emiago/sipgo/sip"
)

func TestCanRedial(t *testing.T) {
	for _, tc := range []struct {
		code      int
		after     bool
		cancelled bool
		want      bool
	}{
		{486, false, false, true}, {480, false, false, true}, {600, false, false, true}, {408, false, false, true},
		{486, true, false, false}, {487, false, true, false}, {403, false, false, false}, {404, false, false, false},
		{429, false, false, false}, {503, true, false, false}, {603, false, false, false}, {200, false, false, false},
	} {
		c := newCall(1, false, Alerting, "12368")
		c.cancelled = tc.cancelled
		u := &UA{calls: []*call{c}, callSeq: 1}
		resp := sip.NewResponse(tc.code, "reply")
		if tc.after {
			resp.AppendHeader(sip.NewHeader("Retry-After", "60"))
		}
		u.unansweredInvite(c, resp)
		if u.CanRedial() {
			t.Error("retried with a live leg")
		}
		u.calls = nil
		if u.CanRedial() != tc.want {
			t.Errorf("response %+v", tc)
		}
		u.callSeq++
		if u.CanRedial() {
			t.Error("reused old result")
		}
	}
}
