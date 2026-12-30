package ims

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/emiago/sipgo/sip"

	"github.com/f0rmatting/haobot/internal/agent/media"
	"github.com/f0rmatting/haobot/internal/agent/pcm"
	"github.com/f0rmatting/haobot/internal/agent/quality"
	"github.com/f0rmatting/haobot/internal/agent/simims"
	"github.com/f0rmatting/haobot/internal/agent/sipnet"
)

// A 2xx to a re-INVITE refreshes only the remote target: the route set stays
// what the first INVITE made it (RFC 3261 12.2.1.2), or no request after a
// hold finds its way back through the network.
func TestHoldKeepsRouteSet(t *testing.T) {
	e := registered(t, simims.Config{})
	c := incomingAnswered(t, e)
	for _, held := range []bool{true, false} {
		if err := e.ua.HoldCall(ctxT(t), c.ID, held); err != nil {
			t.Fatal(err)
		}
	}
	if err := e.ua.HangupCall(ctxT(t), c.ID); err != nil {
		t.Fatal(err)
	}
	noCalls(t, e)
	if got := e.core.Strayed(testNumber); len(got) > 0 {
		t.Fatalf("without the call's route set: %q", got)
	}
}

// As with the first INVITE, our ACK goes again each time the 200 to a
// re-INVITE does (RFC 3261 13.2.2.4). Without it the network ends the call.
func TestHoldACKResentForRepeated200(t *testing.T) {
	e := registered(t, simims.Config{IgnoreACKs: 2})
	c := incomingAnswered(t, e)
	if err := e.ua.HoldCall(ctxT(t), c.ID, true); err != nil {
		t.Fatal(err)
	}
	time.Sleep(64*sip.T1 + 300*time.Millisecond)
	if n := e.core.IgnoredACKs(); n != 2 {
		t.Fatalf("core ignored %d ACKs: ours was not resent", n)
	}
	callIs(t, e, Held)
	if got := e.core.CallState(testNumber); got != "active" {
		t.Fatalf("core state %q", got)
	}
}

// A re-INVITE cannot be taken back when whoever asked for it stops waiting:
// it goes on, is acknowledged, and the call's state follows what was agreed.
func TestHoldOutlivesItsCaller(t *testing.T) {
	e := registered(t, simims.Config{SlowReinvite: 300 * time.Millisecond})
	c := incomingAnswered(t, e)
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if err := e.ua.HoldCall(ctx, c.ID, true); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("got %v, want the caller's deadline", err)
	}
	callIs(t, e, Held)
	time.Sleep(64*sip.T1 + 300*time.Millisecond)
	callIs(t, e, Held)
	if !e.core.CallHeld(testNumber, 0) || slices.Contains(e.core.Requests(testNumber), "BYE esp") {
		t.Fatalf("the network does not agree: held %t, requests %q", e.core.CallHeld(testNumber, 0), e.core.Requests(testNumber))
	}
	if err := e.ua.HoldCall(ctxT(t), c.ID, false); err != nil {
		t.Fatal(err)
	}
	callIs(t, e, Active)
}

// While our offer waits for its answer, the other side's is refused with 491
// (RFC 3261 14.2), so the two cannot settle on different things.
func TestReinviteDuringOursIsPending(t *testing.T) {
	asked := make(chan struct{})
	answer := sync.OnceFunc(func() { close(asked) })
	defer answer()
	e := registered(t, simims.Config{SlowReinvite: time.Millisecond, RefuseReinvite: func(*sip.Request) int { <-asked; return 0 }})
	c := incomingAnswered(t, e)
	done := make(chan error, 1)
	go func() { done <- e.ua.HoldCall(ctxT(t), c.ID, true) }()
	waitFor(t, 3*time.Second, "our re-INVITE", func() bool { return slices.Contains(e.core.Requests(testNumber), "INVITE esp") })
	for _, method := range []sip.RequestMethod{sip.INVITE, sip.UPDATE} {
		if res, err := e.core.Reoffer(testNumber, method, "sendrecv"); err != nil || res.StatusCode != 491 {
			t.Fatalf("%s: %v %v, want 491", method, res, err)
		}
	}
	answer()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	callIs(t, e, Held)
	if res, err := e.core.Reoffer(testNumber, sip.UPDATE, "sendrecv"); err != nil || res.StatusCode != 200 {
		t.Fatalf("after ours: %v %v, want 200", res, err)
	}
}

// Between our re-INVITE that met theirs and the next try, theirs comes and is
// answered. The next try says what goes for the call by then, as a later version
// than that answer, or whoever compares versions takes it for the same (RFC 3264 8).
func TestReinviteAfterGlareIsNew(t *testing.T) {
	version := regexp.MustCompile(`(?m)^o=\S+ \d+ (\d+)`)
	about := func(b []byte) (v int, dir string) {
		if m := version.FindSubmatch(b); m != nil {
			v, _ = strconv.Atoi(string(m[1]))
		}
		s, err := media.ParseSDP(b, false)
		if err != nil {
			t.Error(err)
			return v, ""
		}
		return v, s.Direction
	}
	for _, tc := range []struct {
		name         string
		held         bool
		theirs, want string
	}{
		{"resume", false, "sendrecv", ""},
		{"hold", true, "sendonly", "inactive"}, // they hold us as well
		{"hold while they go on", true, "sendrecv", "sendonly"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			offers, answer := make(chan []byte, 10), make(chan bool, 10)
			e := registered(t, simims.Config{RefuseReinvite: func(req *sip.Request) int {
				offers <- req.Body()
				if <-answer {
					return 0
				}
				return 491
			}})
			c := incomingAnswered(t, e)
			if !tc.held {
				answer <- true
				if err := e.ua.HoldCall(ctxT(t), c.ID, true); err != nil {
					t.Fatal(err)
				}
				<-offers
			}
			done := make(chan error, 1)
			go func() { done <- e.ua.HoldCall(ctxT(t), c.ID, tc.held) }()
			<-offers
			answer <- false
			var ours int
			waitFor(t, 4*time.Second, "their re-INVITE to be taken", func() bool {
				select {
				case <-offers: // our next try was faster: it is refused as well
					answer <- false
				default:
				}
				res, err := e.core.Reoffer(testNumber, sip.INVITE, tc.theirs)
				if err != nil || res.StatusCode != 200 {
					return false
				}
				ours, _ = about(res.Body())
				return true
			})
			next := <-offers
			if tc.held {
				e.ua.mu.Lock()
				stream := e.ua.callByID(c.ID).stream
				e.ua.mu.Unlock()
				before := stream.Counts().Sent
				if _, err := stream.Write(make([]byte, pcm.FrameBytes(media.Rate))); err != nil || stream.Counts().Sent != before {
					t.Error("the microphone is heard until they agree", err)
				}
			}
			answer <- true
			if err := <-done; err != nil {
				t.Fatal(err)
			}
			if v, dir := about(next); v != ours+1 || dir != tc.want {
				t.Errorf("the next try is version %d, %q; want %d, %q", v, dir, ours+1, tc.want)
			}
		})
	}
}

// The other side may move in the middle of a call. Its re-INVITE or UPDATE then
// says where requests go from now on (RFC 3261 12.2.2), by the same route.
func TestReofferMovesRemoteTarget(t *testing.T) {
	for _, method := range []sip.RequestMethod{sip.INVITE, sip.UPDATE} {
		t.Run(string(method), func(t *testing.T) {
			e := registered(t, simims.Config{})
			c := incomingAnswered(t, e)
			res, err := e.core.Reoffer(testNumber, method, "sendrecv", [2]string{"Contact", "<sip:moved@[fd8a:9::9]:5999>"})
			if err != nil || res.StatusCode != 200 {
				t.Fatal(res, err)
			}
			if err := e.ua.HangupCall(ctxT(t), c.ID); err != nil {
				t.Fatal(err)
			}
			if got := e.core.ByeURI(testNumber); !strings.HasPrefix(got, "sip:moved@") {
				t.Errorf("the BYE went to %q", got)
			}
			if got := e.core.Strayed(testNumber); len(got) > 0 {
				t.Errorf("without the call's route set: %q", got)
			}
		})
	}
}

// Asked to refresh the session from now on, we do, in the interval last asked
// for and only once however often we are asked.
func TestSessionRefreshTakenOver(t *testing.T) {
	for _, method := range []sip.RequestMethod{sip.INVITE, sip.UPDATE} {
		t.Run(string(method), func(t *testing.T) {
			e := registered(t, simims.Config{})
			incomingAnswered(t, e)
			before := count(e.core.Requests(testNumber), "UPDATE esp")
			start := time.Now()
			for _, secs := range []string{"60", "2", "2"} {
				res, err := e.core.Reoffer(testNumber, method, "sendrecv", [2]string{"Session-Expires", secs + ";refresher=uas"}, [2]string{"Supported", "timer"})
				if err != nil || res.StatusCode != 200 {
					t.Fatal(res, err)
				}
			}
			waitFor(t, 5*time.Second, "two refreshes", func() bool { return count(e.core.Requests(testNumber), "UPDATE esp")-before >= 2 })
			if d := time.Since(start); d < 1900*time.Millisecond {
				t.Errorf("two refreshes in %v, want one each second", d)
			}
			if got := e.core.UpdateRefresher(testNumber); got != "uac" {
				t.Errorf("our refresh leaves the next one to %q", got)
			}
			callIs(t, e, Active)
		})
	}
}

// When the next refresh goes, and for how long it asks, is up to the answer to
// the one before. Refused, it goes again before the session is over, but not at
// once (RFC 4028 7.2, 7.3, 10).
func TestRefreshFollowsItsAnswer(t *testing.T) {
	const half = time.Second // of the interval of 2 s it begins with
	says := func(res *sip.Response, header, value string) *sip.Response {
		res.RemoveHeader(header)
		res.AppendHeader(sip.NewHeader(header, value))
		return res
	}
	for _, tc := range []struct {
		name   string
		answer func(n int, req *sip.Request, res *sip.Response) *sip.Response // to the nth
		gaps   []time.Duration
		asks   string // the last one
	}{
		{"shorter", func(_ int, _ *sip.Request, res *sip.Response) *sip.Response {
			return says(res, "Session-Expires", "1;refresher=uac")
		}, []time.Duration{half / 2, half / 2}, "1;refresher=uac"},
		{"no timer", func(_ int, _ *sip.Request, res *sip.Response) *sip.Response {
			res.RemoveHeader("Session-Expires")
			return res
		}, []time.Duration{half}, "2;refresher=uac"},
		{"refused", func(n int, req *sip.Request, res *sip.Response) *sip.Response {
			if n <= 2 {
				return sip.NewResponseFromRequest(req, 500, "Server Internal Error", nil)
			}
			return res
		}, []time.Duration{half / 4, half / 4, half}, "2;refresher=uac"},
		{"too short", func(n int, req *sip.Request, res *sip.Response) *sip.Response {
			if n == 1 {
				return says(sip.NewResponseFromRequest(req, 422, "Session Interval Too Small", nil), "Min-SE", "3")
			}
			return res
		}, []time.Duration{half / 4, 3 * half / 2}, "3;refresher=uac min 3"},
	} {
		run := func(t *testing.T) (late string) {
			type refresh struct {
				at   time.Time
				asks string
			}
			came, n := make(chan refresh, 100), 0
			e := registered(t, simims.Config{AnswerUpdate: func(req *sip.Request, res *sip.Response) *sip.Response {
				asks := sipnet.Value(req, "Session-Expires")
				if asks == "" {
					return res
				}
				if least := sipnet.Value(req, "Min-SE"); least != "" {
					asks += " min " + least
				}
				came <- refresh{time.Now(), asks}
				n++
				return tc.answer(n, req, res)
			}})
			incomingAnswered(t, e)
			if res, err := e.core.Reoffer(testNumber, sip.UPDATE, "sendrecv", [2]string{"Session-Expires", "2;refresher=uas"}, [2]string{"Supported", "timer"}); err != nil || res.StatusCode != 200 {
				t.Fatal(res, err)
			}
			last := <-came
			for i, want := range tc.gaps {
				next := <-came
				if gap := next.at.Sub(last.at); gap < want-50*time.Millisecond {
					t.Errorf("refresh %d came after %v, want %v", i+2, gap, want)
				} else if gap > want+300*time.Millisecond {
					late = fmt.Sprintf("refresh %d came after %v, want %v", i+2, gap, want)
				}
				last = next
			}
			if last.asks != tc.asks {
				t.Errorf("the last one asks for %q, want %q", last.asks, tc.asks)
			}
			callIs(t, e, Active)
			return late
		}
		t.Run(tc.name, func(t *testing.T) {
			inTime(t, func() string { return run(t) }) // a gap may get longer, but never shorter
		})
	}
}

// The other side takes the refreshing over by its answer, and gives it back later.
func TestRefreshLeftToTheOtherSide(t *testing.T) {
	var refreshes atomic.Int32
	e := registered(t, simims.Config{AnswerUpdate: func(req *sip.Request, res *sip.Response) *sip.Response {
		if sipnet.Value(req, "Session-Expires") != "" {
			refreshes.Add(1)
			res.RemoveHeader("Session-Expires")
			res.AppendHeader(sip.NewHeader("Session-Expires", "2;refresher=uas"))
		}
		return res
	}})
	incomingAnswered(t, e)
	for want := range int32(2) {
		if res, err := e.core.Reoffer(testNumber, sip.UPDATE, "sendrecv", [2]string{"Session-Expires", "2;refresher=uas"}, [2]string{"Supported", "timer"}); err != nil || res.StatusCode != 200 {
			t.Fatal(res, err)
		}
		time.Sleep(2300 * time.Millisecond)
		if got := refreshes.Load(); got != want+1 {
			t.Errorf("%d refreshes, want %d", got, want+1)
		}
	}
	callIs(t, e, Active)
}

// A request we refuse changes nothing.
func TestRefusedReofferChangesNothing(t *testing.T) {
	asked := make(chan struct{})
	answer := sync.OnceFunc(func() { close(asked) })
	defer answer()
	e := registered(t, simims.Config{SlowReinvite: time.Millisecond, RefuseReinvite: func(*sip.Request) int { <-asked; return 0 }})
	c := incomingAnswered(t, e)
	done := make(chan error, 1)
	go func() { done <- e.ua.HoldCall(ctxT(t), c.ID, true) }()
	waitFor(t, 3*time.Second, "our re-INVITE", func() bool { return slices.Contains(e.core.Requests(testNumber), "INVITE esp") })
	for _, method := range []sip.RequestMethod{sip.INVITE, sip.UPDATE} {
		res, err := e.core.Reoffer(testNumber, method, "sendrecv", [2]string{"Contact", "<sip:moved@[fd8a:9::9]:5999>"},
			[2]string{"Session-Expires", "2;refresher=uas"}, [2]string{"Supported", "timer"})
		if err != nil || res.StatusCode != 491 {
			t.Fatalf("%s: %v %v, want 491", method, res, err)
		}
	}
	e.ua.mu.Lock()
	to, refreshing := e.ua.calls[0].dlg.Target.String(), e.ua.calls[0].refresh != nil
	e.ua.mu.Unlock()
	if strings.Contains(to, "moved") || refreshing {
		t.Errorf("requests go to %q, refreshing %t", to, refreshing)
	}
	answer()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

// Losing the registration ends the calls, but not what the next one can do:
// redialling, early audio and taking the held call back work again.
func TestCallsWorkAfterRegisteringAgain(t *testing.T) {
	e := registered(t, simims.Config{})
	dialActive(t, e)
	e.ua.dropCall() // as Run does each time a registration ends
	noCalls(t, e)
	old := e.ua.reg
	e.ua.trigger(kick{r: old, full: true})
	waitFor(t, 3*time.Second, "a new registration", func() bool {
		e.ua.mu.Lock()
		defer e.ua.mu.Unlock()
		r := e.ua.reg // the state is the old one's until this one is through
		return r != nil && r != old && !r.until.IsZero() && e.ua.state.Registered
	})
	if err := e.core.BusyFor(testNumber, 1); err != nil {
		t.Fatal(err)
	}
	if err := e.ua.Dial(ctxT(t), "13800009999"); err != nil {
		t.Fatal(err)
	}
	noCalls(t, e)
	if !e.ua.CanRedial() {
		t.Error("a busy line is no longer redialled")
	}
	if err := e.ua.Dial(ctxT(t), "13800000000"); err != nil {
		t.Fatal(err)
	}
	c := callIs(t, e, Alerting)
	if _, _, live := e.ua.ProgressFor(c.ID); !live {
		t.Error("no early audio any more")
	}
}

// Nothing is said about the voice of a call on hold, whoever put it there, and
// after it the judgement begins anew.
func TestQualityOnHold(t *testing.T) {
	e := setup(t, options{})
	waitFor(t, 3*time.Second, "registration", func() bool { return e.ua.State().Registered })
	incomingAnswered(t, e)
	audio(t, e)
	is := func(what string, want media.Quality) {
		t.Helper()
		waitFor(t, 30*time.Second, what, func() bool { c := e.ua.Calls(); return len(c) == 1 && c[0].Quality == want })
	}
	good := media.Quality{Level: quality.Good}
	is("a good line", good)
	id := e.ua.Calls()[0].ID
	if err := e.ua.HoldCall(ctxT(t), id, true); err != nil {
		t.Fatal(err)
	}
	if q := e.ua.Calls()[0].Quality; q != (media.Quality{}) {
		t.Fatalf("on hold: %+v", q)
	}
	if err := e.ua.HoldCall(ctxT(t), id, false); err != nil {
		t.Fatal(err)
	}
	if q := e.ua.Calls()[0].Quality; q != (media.Quality{}) {
		t.Fatalf("just back: %+v", q)
	}
	is("good again", good)
	for _, held := range []string{"sendonly", "inactive"} {
		if res, err := e.core.Reoffer(testNumber, sip.INVITE, held); err != nil || res.StatusCode != 200 {
			t.Fatal(res, err)
		}
		if q := e.ua.Calls()[0].Quality; q != (media.Quality{}) {
			t.Fatalf("%s: %+v", held, q)
		}
	}
	if res, err := e.core.Reoffer(testNumber, sip.INVITE, "sendrecv"); err != nil || res.StatusCode != 200 {
		t.Fatal(res, err)
	}
	is("good after their hold", good)
}
