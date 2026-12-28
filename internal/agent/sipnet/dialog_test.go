package sipnet

import (
	"strconv"
	"testing"
	"time"

	"github.com/emiago/sipgo/sip"
)

func TestOptionTags(t *testing.T) {
	m := sip.NewRequest(sip.INVITE, sip.Uri{Scheme: "sip", Host: "h"})
	m.AppendHeader(sip.NewHeader("k", "100rel, Precondition"))
	m.AppendHeader(sip.NewHeader("Require", "timer"))
	for token, want := range map[string]bool{"100rel": true, "precondition": true, "timer": true, "path": false} {
		if Uses(m, token) != want {
			t.Errorf("Uses(%q) is %v", token, !want)
		}
	}
	if HasOption(m, "Require", "100rel") {
		t.Error("supported is taken for required")
	}
	res := sip.NewResponse(200, "OK")
	Require(res, "precondition")
	res.AppendHeader(sip.NewHeader("Require", "timer"))
	Require(res, "100rel")
	if h := res.GetHeaders("Require"); len(h) != 1 || h[0].Value() != "precondition, timer, 100rel" {
		t.Errorf("Require %v", h)
	}
}

// answered is a server transaction that only takes responses.
type answered struct {
	sip.ServerTransaction
	got chan *sip.Response
}

func (a answered) Respond(res *sip.Response) error { a.got <- res; return nil }
func (answered) Done() <-chan struct{}             { return nil }

// Send waits not only for its PRACK but for the PRACK to be answered.
func TestReliableWaitsForRelease(t *testing.T) {
	var r Reliable
	tx := answered{got: make(chan *sip.Response, 20)}
	sent := make(chan bool, 1)
	go func() { sent <- r.Send(tx, sip.NewResponse(183, "Session Progress"), nil) }()
	n, ok := RSeq(<-tx.got)
	if !ok {
		t.Fatal("no RSeq")
	}
	prack := func(rack string) (func(), bool) {
		req := sip.NewRequest(sip.PRACK, sip.Uri{Scheme: "sip", Host: "h"})
		req.AppendHeader(sip.NewHeader("RAck", rack))
		return r.PRACK(req)
	}
	if _, ok := prack("1 1 INVITE"); ok {
		t.Fatal("a PRACK of something else matches")
	}
	release, ok := prack(strconv.FormatUint(uint64(n), 10) + " 1 INVITE")
	if !ok {
		t.Fatal("the PRACK does not match")
	}
	if _, again := prack(strconv.FormatUint(uint64(n), 10) + " 1 INVITE"); again {
		t.Fatal("the PRACK matches twice")
	}
	select {
	case <-sent:
		t.Fatal("went on before the PRACK was answered")
	case <-time.After(20 * time.Millisecond):
	}
	release()
	if !<-sent {
		t.Fatal("not acknowledged")
	}
}

// Start sends at once, before anything the caller sends next, and the PRACK
// may come after waiting for it has stopped.
func TestReliableStart(t *testing.T) {
	var r Reliable
	tx := answered{got: make(chan *sip.Response, 20)}
	wait := r.Start(tx, sip.NewResponse(180, "Ringing"))
	n, ok := RSeq(<-tx.got)
	if !ok {
		t.Fatal("no RSeq")
	}
	stop := make(chan struct{})
	close(stop)
	if wait(stop) {
		t.Fatal("acknowledged")
	}
	req := sip.NewRequest(sip.PRACK, sip.Uri{Scheme: "sip", Host: "h"})
	req.AppendHeader(sip.NewHeader("RAck", strconv.FormatUint(uint64(n), 10)+" 1 INVITE"))
	release, ok := r.PRACK(req)
	if !ok {
		t.Fatal("a late PRACK does not match")
	}
	release()
	if _, again := r.PRACK(req); again {
		t.Fatal("the PRACK matches twice")
	}
}

func TestSessionExpires(t *testing.T) {
	for v, want := range map[string]int{"1800;refresher=UAC": 1800, " 90 ;refresher=uac": 90, "0;refresher=uac": 0, "-5;refresher=uac": 0,
		"soon": 0, "10000000000;refresher=uac": 0} { // as a time.Duration, the last one is negative
		res := sip.NewResponse(200, "OK")
		res.AppendHeader(sip.NewHeader("Session-Expires", v))
		if secs, refresher := SessionExpires(res); secs != want || (secs > 0) != (refresher == "uac") {
			t.Errorf("%q: %d %q", v, secs, refresher)
		}
	}
}
