package ims

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net/netip"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/emiago/sipgo/sip"

	"github.com/f0rmatting/haobot/internal/agent/media"
	"github.com/f0rmatting/haobot/internal/agent/simims"
)

const caller = "+8613900000002"

// registered sets up a UA and waits for its registration.
func registered(t *testing.T, core simims.Config) *env {
	t.Helper()
	if core.AutoAnswer == 0 {
		core.AutoAnswer = 200 * time.Millisecond
	}
	e := setup(t, options{core: core})
	waitFor(t, 3*time.Second, "registration", func() bool { return e.ua.State().Registered })
	return e
}

func ctxT(t *testing.T) context.Context {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	t.Cleanup(cancel)
	return ctx
}

// inTime tries until nothing was late, five times at most. Some things show
// only when the next step comes within a few SIP timers, as short as they are
// here, and a slow machine misses that now and then. What is wrong in any case
// a try reports by itself.
func inTime(t *testing.T, try func() (late string)) {
	t.Helper()
	var late string
	for range 5 {
		if late = try(); late == "" {
			return
		}
	}
	t.Error("each time: " + late)
}

// callIs waits for the UA's one call to be in state s.
func callIs(t *testing.T, e *env, s CallState) Call {
	t.Helper()
	var c Call
	waitFor(t, 3*time.Second, "call state", func() bool {
		calls := e.ua.Calls()
		if len(calls) == 1 && calls[0].State == s {
			c = calls[0]
			return true
		}
		return false
	})
	return c
}

func noCalls(t *testing.T, e *env) {
	t.Helper()
	waitFor(t, 3*time.Second, "no call", func() bool { return len(e.ua.Calls()) == 0 })
}

// watchStates records each state the UA's call passes through, until stop.
func watchStates(e *env) (states func() []CallState, stop func()) {
	var mu sync.Mutex
	var seen []CallState
	done := make(chan struct{})
	go func() {
		for {
			if calls := e.ua.Calls(); len(calls) == 1 {
				mu.Lock()
				if len(seen) == 0 || seen[len(seen)-1] != calls[0].State {
					seen = append(seen, calls[0].State)
				}
				mu.Unlock()
			}
			select {
			case <-done:
				return
			case <-time.After(200 * time.Microsecond):
			}
		}
	}()
	return func() []CallState {
		mu.Lock()
		defer mu.Unlock()
		return slices.Clone(seen)
	}, func() { close(done) }
}

// dialActive places a call that the core answers.
func dialActive(t *testing.T, e *env) {
	t.Helper()
	acks := func() (n int) {
		for _, r := range e.core.Requests(testNumber) {
			if strings.HasPrefix(r, "ACK ") {
				n++
			}
		}
		return n
	}
	before := acks()
	if err := e.ua.Dial(ctxT(t), "13800009999"); err != nil {
		t.Fatal(err)
	}
	callIs(t, e, Active)
	// Without our ACK the core ends the call later, and a test may cut the line now.
	waitFor(t, 3*time.Second, "core active", func() bool { return e.core.CallState(testNumber) == "active" && acks() > before })
}

// audio is the call's voice, or skips the test in a build without AMR.
func audio(t *testing.T, e *env) interface {
	Read([]byte) (int, error)
} {
	t.Helper()
	a, err := e.ua.Audio()
	if errors.Is(err, media.ErrNoCodec) {
		t.Skip("no AMR codec in this build")
	}
	if err != nil {
		t.Fatal(err)
	}
	return a
}

// tone is how much of a frame's energy is at hz (Goertzel), 0 to about 1.
func tone(frame []byte, hz float64) float64 {
	n := len(frame) / 2
	coeff := 2 * math.Cos(2*math.Pi*hz/media.Rate)
	var s1, s2, energy float64
	for i := range n {
		x := float64(int16(binary.LittleEndian.Uint16(frame[2*i:])))
		energy += x * x
		s1, s2 = x+coeff*s1-s2, s1
	}
	if energy < 1e6 {
		return 0
	}
	power := s1*s1 + s2*s2 - coeff*s1*s2
	return 2 * power / (float64(n) * energy)
}

func TestOutgoingCallBecomesActive(t *testing.T) {
	e := registered(t, simims.Config{AutoAnswer: time.Second}) // for the watcher to see it ring
	states, stop := watchStates(e)
	if err := e.ua.Dial(ctxT(t), "13800009999"); err != nil {
		t.Fatal(err)
	}
	c := callIs(t, e, Active)
	if c.Incoming || c.Number != "13800009999" {
		t.Fatalf("call %+v", c)
	}
	var seen []CallState
	waitFor(t, time.Second, "the watcher to see it active", func() bool { seen = states(); return slices.Contains(seen, Active) })
	stop()
	if !slices.Equal(seen, []CallState{Dialing, Alerting, Active}) && !slices.Equal(seen, []CallState{Alerting, Active}) {
		t.Fatalf("states %v", seen)
	}
	if got, want := e.core.InviteURI(testNumber), "tel:13800009999;phone-context=ims.mnc000.mcc460.3gppnetwork.org"; got != want {
		t.Fatalf("Request-URI %q, want %q", got, want)
	}
	for _, r := range []string{"INVITE esp", "PRACK esp", "ACK esp"} {
		// The ACK goes out before we call it active, but the core may not have taken it in yet.
		waitFor(t, time.Second, "the core to get "+r, func() bool { return slices.Contains(e.core.Requests(testNumber), r) })
	}
	if !slices.Contains(e.core.Responses(testNumber), "200 UPDATE") {
		t.Fatalf("responses %q", e.core.Responses(testNumber))
	}

	a := audio(t, e)
	frame := make([]byte, media.FrameBytes)
	deadline := time.Now().Add(2 * time.Second)
	for {
		if time.Now().After(deadline) {
			t.Fatal("no 440 Hz heard")
		}
		if _, err := readAll(a, frame); err != nil {
			t.Fatal(err)
		}
		if tone(frame, 440) > 0.5 {
			break
		}
	}
	if err := e.ua.Hangup(ctxT(t)); err != nil {
		t.Fatal(err)
	}
	noCalls(t, e)
	waitFor(t, time.Second, "core hung up", func() bool { return e.core.CallState(testNumber) == "" })
	if !slices.Contains(e.core.Requests(testNumber), "BYE esp") {
		t.Fatalf("requests %q", e.core.Requests(testNumber))
	}
}

func readAll(a interface{ Read([]byte) (int, error) }, p []byte) (int, error) {
	n := 0
	for n < len(p) {
		m, err := a.Read(p[n:])
		n += m
		if err != nil {
			return n, err
		}
	}
	return n, nil
}

func TestPlusNumberURI(t *testing.T) {
	e := registered(t, simims.Config{})
	if err := e.ua.Dial(ctxT(t), "+8613800009999"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, 3*time.Second, "INVITE", func() bool { return e.core.InviteURI(testNumber) != "" })
	if got := e.core.InviteURI(testNumber); got != "tel:+8613800009999" {
		t.Fatalf("Request-URI %q", got)
	}
	if err := e.ua.Dial(ctxT(t), "13800009998"); !errors.Is(err, ErrBusy) {
		t.Fatalf("second Dial: %v", err)
	}
	if err := e.ua.Dial(ctxT(t), "12x"); err == nil {
		t.Fatal("dialled a bad number")
	}
}

func TestIncomingWithPreconditions(t *testing.T) {
	for _, need := range []bool{false, true} {
		t.Run(fmt.Sprint("100rel required ", need), func(t *testing.T) { incomingWithPreconditions(t, need) })
	}
}

func incomingWithPreconditions(t *testing.T, need bool) {
	e := registered(t, simims.Config{Need100rel: need})
	ringing := "180 INVITE"
	if need {
		ringing += " rel"
	}
	if err := e.core.Invite(testNumber, caller); err != nil {
		t.Fatal(err)
	}
	c := callIs(t, e, Incoming)
	if !c.Incoming || c.Number != caller {
		t.Fatalf("call %+v", c)
	}
	waitFor(t, 3*time.Second, "183 and UPDATE", func() bool {
		r := e.core.Responses(testNumber)
		return slices.Contains(r, "183 INVITE rel") && slices.Contains(r, "200 UPDATE") && slices.Contains(r, ringing)
	})
	if got := e.core.CallState(testNumber); got != "ringing" {
		t.Fatalf("core state %q", got)
	}
	if err := e.ua.Answer(ctxT(t)); err != nil {
		t.Fatal(err)
	}
	callIs(t, e, Active)
	waitFor(t, time.Second, "core active", func() bool { return e.core.CallState(testNumber) == "active" })
	if e.core.LastResponse(testNumber) != 200 {
		t.Fatalf("last response %d", e.core.LastResponse(testNumber))
	}
	if err := e.core.Hangup(testNumber); err != nil {
		t.Fatal(err)
	}
	noCalls(t, e)
	if !slices.Contains(e.core.Responses(testNumber), "200 BYE") {
		t.Fatalf("responses %q", e.core.Responses(testNumber))
	}
}

func TestIncomingCancelled(t *testing.T) {
	e := registered(t, simims.Config{})
	if err := e.core.Invite(testNumber, caller); err != nil {
		t.Fatal(err)
	}
	callIs(t, e, Incoming)
	if err := e.core.Hangup(testNumber); err != nil {
		t.Fatal(err)
	}
	noCalls(t, e)
	waitFor(t, time.Second, "487", func() bool { return e.core.LastResponse(testNumber) == 487 })
	if !slices.Contains(e.core.Responses(testNumber), "200 CANCEL") {
		t.Fatalf("responses %q", e.core.Responses(testNumber))
	}
}

func TestSecondIncomingBecomesWaitingAndThirdGetsBusy(t *testing.T) {
	var tr traces
	e := tracedCalls(t, simims.Config{}, &tr)
	dialActive(t, e)
	if err := e.core.Invite(testNumber, caller); err != nil {
		t.Fatal(err)
	}
	waitFor(t, 3*time.Second, "waiting call", func() bool {
		calls := e.ua.Calls()
		return len(calls) == 2 && calls[0].State == Active && calls[1].State == Waiting
	})
	waitFor(t, 3*time.Second, "180 with Alert-Info", func() bool {
		return tr.has("Alert-Info")
	})
	// A third incoming call while one is active and one is waiting gets 486.
	if err := e.core.Invite(testNumber, "+8613900000003"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, 3*time.Second, "486", func() bool { return e.core.LastResponse(testNumber) == 486 })
	if calls := e.ua.Calls(); len(calls) != 2 {
		t.Fatalf("calls %+v", calls)
	}
}

func TestHangupBeforeAnswer(t *testing.T) {
	e := registered(t, simims.Config{})
	if err := e.ua.Dial(ctxT(t), "13800000000"); err != nil {
		t.Fatal(err)
	}
	callIs(t, e, Alerting)
	waitFor(t, time.Second, "core dialing", func() bool { return e.core.CallState(testNumber) == "dialing" })
	if err := e.ua.Hangup(ctxT(t)); err != nil {
		t.Fatal(err)
	}
	noCalls(t, e)
	waitFor(t, time.Second, "core hung up", func() bool { return e.core.CallState(testNumber) == "" })
	if !slices.Contains(e.core.Requests(testNumber), "CANCEL esp") {
		t.Fatalf("requests %q", e.core.Requests(testNumber))
	}
}

func TestDeclineIncoming(t *testing.T) {
	e := registered(t, simims.Config{})
	if err := e.core.Invite(testNumber, caller); err != nil {
		t.Fatal(err)
	}
	callIs(t, e, Incoming)
	if err := e.ua.Hangup(ctxT(t)); err != nil {
		t.Fatal(err)
	}
	noCalls(t, e)
	waitFor(t, time.Second, "603", func() bool { return e.core.LastResponse(testNumber) == 603 })
}

func TestDTMF(t *testing.T) {
	e := registered(t, simims.Config{})
	dialActive(t, e)
	audio(t, e)
	for _, k := range []string{"1", "#"} {
		if err := e.ua.SendDTMF(ctxT(t), k); err != nil {
			t.Fatal(err)
		}
	}
	waitFor(t, 3*time.Second, "keys", func() bool { return e.core.DTMF(testNumber) == "1#" })
}

func TestReauthDuringCall(t *testing.T) {
	e := registered(t, simims.Config{Expires: 2})
	dialActive(t, e)
	e.ua.mu.Lock()
	first := e.ua.reg.sec.offer
	e.ua.mu.Unlock()
	before := len(e.core.Requests(testNumber))
	e.core.ForceReauth(testNumber)
	waitFor(t, 4*time.Second, "re-authentication", func() bool {
		return count(e.core.Requests(testNumber)[before:], "REGISTER esp") >= 2
	})
	waitFor(t, time.Second, "registered", func() bool { return e.ua.State().Registered && e.core.Registered(testNumber) })
	waitFor(t, 3*time.Second, "old SAs dropped", func() bool { return e.st.SADB().Len() == 4 })
	e.ua.mu.Lock()
	now := e.ua.reg.sec.offer
	e.ua.mu.Unlock()
	if now.spiC == first.spiC || now.spiS == first.spiS {
		t.Fatalf("SPIs kept: %+v then %+v", first, now)
	}
	callIs(t, e, Active)
	if got := e.core.CallState(testNumber); got != "active" {
		t.Fatalf("core state %q", got)
	}
	if err := e.ua.Hangup(ctxT(t)); err != nil {
		t.Fatal(err)
	}
	noCalls(t, e)
	if !slices.Contains(e.core.Requests(testNumber)[before:], "BYE esp") {
		t.Fatalf("requests %q", e.core.Requests(testNumber))
	}
}

// A call rings while the SAs change, or comes right after: the network still
// sends over the old ones, and what began over them must end over them.
func TestRingingAcrossSAs(t *testing.T) {
	was := pendingFor
	pendingFor = time.Second // what is under way over the old SAs comes in before they go
	t.Cleanup(func() { pendingFor = was })
	for name, core := range map[string]simims.Config{
		"UDP": {}, "UDP, rport": {Rport: true}, "TCP": {TCP: true},
	} {
		core.Expires, core.SubscribeExpires = 2, 3600
		for _, early := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s, ringing before %v", name, early), func(t *testing.T) {
				e := registered(t, core)
				waitFor(t, 3*time.Second, "the subscription", e.subscribed)
				if !early {
					newSAs(t, e)
				}
				if err := e.core.Invite(testNumber, caller); err != nil {
					t.Fatal(err)
				}
				callIs(t, e, Incoming)
				waitFor(t, 3*time.Second, "180", func() bool { return slices.Contains(e.core.Responses(testNumber), "180 INVITE") })
				if early {
					newSAs(t, e)
				}
				e.ua.mu.Lock()
				old := e.ua.reg.stale[0].server.portC
				e.ua.mu.Unlock()
				if err := e.ua.Answer(ctxT(t)); err != nil {
					t.Fatal(err)
				}
				waitFor(t, 3*time.Second, "core active", func() bool { return e.core.CallState(testNumber) == "active" })
				if err := e.core.Hangup(testNumber); err != nil {
					t.Fatal(err)
				}
				noCalls(t, e)
				waitFor(t, 5*time.Second, "old SAs dropped", func() bool { return e.st.SADB().Len() == 4 })
				time.Sleep(500 * time.Millisecond) // for the connection's reader
				if e.ua.ep.HangUp(netip.AddrPortFrom(pcscfAddr, old)) {
					t.Fatal("still connected over the old SAs")
				}
				if d := e.st.Drops(); len(d) != 0 {
					t.Fatalf("dropped %v", d)
				}
			})
		}
	}
	t.Run("outgoing", func(t *testing.T) {
		pendingFor = 4 * time.Second
		e := registered(t, simims.Config{Expires: 2, SubscribeExpires: 3600, AutoAnswer: 1500 * time.Millisecond})
		if err := e.ua.Dial(ctxT(t), "13800009999"); err != nil {
			t.Fatal(err)
		}
		callIs(t, e, Alerting)
		newSAs(t, e)
		callIs(t, e, Alerting) // not yet answered: that comes over the old ones
		callIs(t, e, Active)
		waitFor(t, 3*time.Second, "core active", func() bool { return e.core.CallState(testNumber) == "active" })
	})
}

// Calls while the network decides on the answer to a new challenge stay on
// the SAs before (TS 33.203 7.4.1a), and do not get in its way.
func TestCallsDuringReauth(t *testing.T) {
	var deciding atomic.Bool
	during := func(t *testing.T, e *env) {
		t.Helper()
		deciding.Store(true)
		e.core.ForceReauth(testNumber)
		refreshNow(e)
		waitFor(t, 3*time.Second, "the answer to the challenge", func() bool { return next(e) })
	}
	for _, tcp := range []bool{false, true} {
		for name, do := range map[string]func(*testing.T, *env){
			"call out": func(t *testing.T, e *env) {
				during(t, e)
				if err := e.ua.Dial(ctxT(t), "13800009999"); err != nil {
					t.Fatal(err)
				}
			},
			"call in": func(t *testing.T, e *env) {
				during(t, e)
				if err := e.core.Invite(testNumber, caller); err != nil {
					t.Fatal(err)
				}
				callIs(t, e, Incoming)
				if err := e.ua.Answer(ctxT(t)); err != nil {
					t.Fatal(err)
				}
			},
			"answer": func(t *testing.T, e *env) {
				if err := e.core.Invite(testNumber, caller); err != nil {
					t.Fatal(err)
				}
				callIs(t, e, Incoming)
				during(t, e)
				if err := e.ua.Answer(ctxT(t)); err != nil {
					t.Fatal(err)
				}
			},
		} {
			t.Run(fmt.Sprintf("%s, TCP %v", name, tcp), func(t *testing.T) {
				inTime(t, func() (late string) {
					deciding.Store(false)
					done := make(chan struct{})
					e := registered(t, simims.Config{TCP: tcp, Bindings: func(contact string, expires int) []string {
						if deciding.Load() {
							select {
							case <-done:
							case <-time.After(50 * sip.T1): // the UA waits for 64*T1
							}
						}
						return []string{fmt.Sprintf("<%s>;expires=%d", contact, expires)}
					}})
					waitFor(t, 3*time.Second, "the subscription", e.subscribed)
					do(t, e)
					if !next(e) {
						late = "the network decided before the call was through"
					}
					close(done)
					callIs(t, e, Active)
					waitFor(t, 3*time.Second, "core active", func() bool { return e.core.CallState(testNumber) == "active" })
					waitFor(t, 3*time.Second, "the new SAs", func() bool { return !next(e) })
					if err := e.ua.Hangup(ctxT(t)); err != nil {
						t.Fatal(err)
					}
					noCalls(t, e)
					if got := e.core.Requests(testNumber); count(got, "REGISTER plain") != 1 || !slices.Contains(got, "BYE esp") {
						t.Fatalf("requests %q", got)
					}
					return late
				})
			})
		}
	}
}

func TestSessionRefresh(t *testing.T) {
	e := registered(t, simims.Config{SessionExpires: 60})
	dialActive(t, e)
	before := count(e.core.Responses(testNumber), "200 UPDATE")
	e.core.RefreshSession(testNumber)
	if got := count(e.core.Responses(testNumber), "200 UPDATE"); got != before+1 {
		t.Fatalf("200 UPDATE %d times, want %d: %q", got, before+1, e.core.Responses(testNumber))
	}
	callIs(t, e, Active)
}

func TestUERefreshesSession(t *testing.T) {
	e := registered(t, simims.Config{SessionExpires: 2})
	dialed := time.Now()
	dialActive(t, e)
	start := time.Now()
	waitFor(t, 3*time.Second, "UE's UPDATE", func() bool { return slices.Contains(e.core.Requests(testNumber), "UPDATE esp") })
	if time.Since(dialed) < time.Second || time.Since(start) > 1900*time.Millisecond { // it is over after 2 s
		t.Fatalf("UPDATE %v after the call began, want about 1 s", time.Since(start))
	}
	callIs(t, e, Active)
	if got := e.core.CallState(testNumber); got != "active" {
		t.Fatalf("core state %q", got)
	}
}

func TestIncomingWithoutSDPGets488(t *testing.T) {
	e := registered(t, simims.Config{})
	if err := e.core.InviteNoSDP(testNumber, caller); err != nil {
		t.Fatal(err)
	}
	waitFor(t, 3*time.Second, "488", func() bool { return e.core.LastResponse(testNumber) == 488 })
	if calls := e.ua.Calls(); len(calls) != 0 {
		t.Fatalf("calls %+v", calls)
	}
}

func TestCallURIs(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		{"13800009999", "tel:13800009999;phone-context=ims.mnc000.mcc460.3gppnetwork.org"},
		{"+86 138-0000-9999", "tel:+8613800009999"},
		{"*21#", "tel:*21#;phone-context=ims.mnc000.mcc460.3gppnetwork.org"},
	} {
		u, err := dialURI(tc.in, "ims.mnc000.mcc460.3gppnetwork.org")
		if err != nil || u.String() != tc.want {
			t.Fatalf("%q: %v %v", tc.in, u.String(), err)
		}
	}
	for _, bad := range []string{"", "+", "12a"} {
		if _, err := dialURI(bad, "x"); err == nil {
			t.Fatalf("%q accepted", bad)
		}
	}
}

// incomingAnswered rings the UE from the core and answers.
// incomingAnswered takes a call and returns it as it rang.
func incomingAnswered(t *testing.T, e *env) Call {
	t.Helper()
	if err := e.core.Invite(testNumber, caller); err != nil {
		t.Fatal(err)
	}
	rang := callIs(t, e, Incoming)
	if err := e.ua.Answer(ctxT(t)); err != nil {
		t.Fatal(err)
	}
	callIs(t, e, Active)
	return rang
}

// The 200 answering a call is resent until its ACK comes (RFC 3261
// 13.3.1.4), and the call then stays up.
func TestAnswerResentUntilACK(t *testing.T) {
	for name, core := range map[string]simims.Config{"UDP": {DropACKs: 2}, "TCP": {DropACKs: 2, TCP: true}} {
		t.Run(name, func(t *testing.T) {
			var tr traces
			e := tracedCalls(t, core, &tr)
			incomingAnswered(t, e)
			time.Sleep(64*sip.T1 + 300*time.Millisecond)
			if tr.has("×") {
				t.Errorf("could not send:\n%s", strings.Join(tr.all(), "\n"))
			}
			if n := e.core.DroppedACKs(); n != 2 {
				t.Fatalf("core left out %d ACKs: the 200 was not resent", n)
			}
			callIs(t, e, Active)
			if got := e.core.CallState(testNumber); got != "active" {
				t.Fatalf("core state %q", got)
			}
			if slices.Contains(e.core.Requests(testNumber), "BYE esp") {
				t.Fatalf("hung up although the ACK came: %q", e.core.Requests(testNumber))
			}
		})
	}
}

// The other side holds the call and takes it back, by UPDATE or re-INVITE.
// Our answer mirrors its direction (RFC 3264 6.1), and we send no voice
// while it takes none. A re-INVITE without an offer gets one that ends the
// hold.
func TestHold(t *testing.T) {
	e := registered(t, simims.Config{})
	incomingAnswered(t, e)
	waitFor(t, 3*time.Second, "core active", func() bool { return e.core.CallState(testNumber) == "active" })
	mute := func() bool {
		e.ua.mu.Lock()
		defer e.ua.mu.Unlock()
		return e.ua.calls[0].format.Mute
	}
	var version uint64
	for _, c := range []struct {
		method          sip.RequestMethod
		offered, answer string
		mute            bool
	}{
		{sip.INVITE, "sendonly", "recvonly", true},
		{sip.INVITE, "sendrecv", "", false},
		{sip.UPDATE, "inactive", "inactive", true},
		{sip.UPDATE, "recvonly", "sendonly", false},
		{sip.UPDATE, "sendonly", "recvonly", true},
		{sip.INVITE, "ask", "", false},
		{sip.INVITE, "ask inactive", "", true},
	} {
		res, err := e.core.Reoffer(testNumber, c.method, c.offered)
		if err != nil || res.StatusCode != 200 {
			t.Fatalf("%s %s: %v %v", c.method, c.offered, res, err)
		}
		s, err := media.ParseSDP(res.Body(), false)
		if err != nil {
			t.Fatal(err)
		}
		if s.Direction != c.answer || s.Version <= version {
			t.Errorf("%s %s: answered %q, version %d after %d", c.method, c.offered, s.Direction, s.Version, version)
		}
		version = s.Version
		waitFor(t, time.Second, fmt.Sprintf("mute %v after %s %s", c.mute, c.method, c.offered), func() bool { return mute() == c.mute })
	}
	callIs(t, e, Active)
	if err := e.core.Hangup(testNumber); err != nil {
		t.Fatal(err)
	}
	noCalls(t, e)
}

// An ACK of our 200 with the INVITE's own branch, which sipgo keeps for the
// transaction, counts as well: the call stays up.
func TestACKWithInviteBranch(t *testing.T) {
	for name, core := range map[string]simims.Config{"UDP": {SameBranch: true}, "TCP": {SameBranch: true, TCP: true}} {
		t.Run(name, func(t *testing.T) {
			var tr traces
			e := tracedCalls(t, core, &tr)
			incomingAnswered(t, e)
			time.Sleep(64*sip.T1 + 300*time.Millisecond)
			callIs(t, e, Active)
			if !tr.has("← ACK") || slices.Contains(e.core.Requests(testNumber), "BYE esp") {
				t.Fatalf("requests %q, trace\n%s", e.core.Requests(testNumber), strings.Join(tr.all(), "\n"))
			}
		})
	}
}

// SDP in the ACK of a 200 that was itself the answer changes nothing.
func TestACKWithOffer(t *testing.T) {
	var tr traces
	e := tracedCalls(t, simims.Config{ACKOffer: true}, &tr)
	incomingAnswered(t, e)
	waitFor(t, 3*time.Second, "the ACK", func() bool { return tr.inOrder("← ACK + SDP") == "" })
	time.Sleep(50 * time.Millisecond)
	e.ua.mu.Lock()
	f := e.ua.calls[0].format
	e.ua.mu.Unlock()
	if !f.Wideband || f.PT != 104 {
		t.Fatalf("now sending %+v", f)
	}
}

// The end of a call says what became of its sound.
func TestCallEndCountsRTP(t *testing.T) {
	var logs lockedBuffer
	e := setup(t, options{config: func(c *Config) { c.Log = slog.New(slog.NewTextHandler(&logs, nil)) }})
	waitFor(t, 3*time.Second, "registration", func() bool { return e.ua.State().Registered })
	incomingAnswered(t, e)
	audio(t, e)
	e.ua.mu.Lock()
	stream := e.ua.calls[0].stream
	e.ua.mu.Unlock()
	waitFor(t, 3*time.Second, "their voice", func() bool { return stream.Counts().Voice > 0 })
	if err := e.ua.Hangup(ctxT(t)); err != nil {
		t.Fatal(err)
	}
	noCalls(t, e)
	waitFor(t, 3*time.Second, "the count", func() bool { return strings.Contains(logs.String(), "msg=通话结束") })
	m := regexp.MustCompile(`msg=通话结束 id=\d+ rtp="?收到语音 (\d+) 包`).FindStringSubmatch(logs.String())
	if m == nil || m[1] == "0" {
		t.Fatalf("log:\n%s", logs.String())
	}
}

// A call's voice goes up to 23.85 kbit/s, and with SteadyVoice stays at
// 12.65; the log says so.
func TestVoiceRate(t *testing.T) {
	for _, c := range []struct {
		steady bool
		core   simims.Config
		want   string
	}{
		{false, simims.Config{}, "发出的码率 AMR-WB 12.65×30、AMR-WB 14.25×30、AMR-WB 15.85×30、AMR-WB 18.25×30、AMR-WB 19.85×30、AMR-WB 23.05×30、AMR-WB 23.85×20"},
		{true, simims.Config{}, "发出的码率 AMR-WB 12.65×200"},
		{false, simims.Config{ModeSet: "0,1,2"}, "发出的码率 AMR-WB 12.65×200"},
	} {
		var logs lockedBuffer
		e := setup(t, options{core: c.core, config: func(cfg *Config) {
			cfg.SteadyVoice = c.steady
			cfg.Log = slog.New(slog.NewTextHandler(&logs, nil))
		}})
		waitFor(t, 3*time.Second, "registration", func() bool { return e.ua.State().Registered })
		incomingAnswered(t, e)
		audio(t, e)
		a, err := e.ua.Audio()
		if err != nil {
			t.Fatal(err)
		}
		if _, err := e.core.Reoffer(testNumber, sip.UPDATE, ""); err != nil {
			t.Fatal(err)
		}
		for range 200 {
			if _, err := a.Write(make([]byte, media.FrameBytes)); err != nil {
				t.Fatal(err)
			}
		}
		if err := e.ua.Hangup(ctxT(t)); err != nil {
			t.Fatal(err)
		}
		noCalls(t, e)
		waitFor(t, time.Second, "the count", func() bool { return strings.Contains(logs.String(), "msg=通话结束") })
		if !strings.Contains(logs.String(), c.want) {
			t.Fatalf("steady %v, modes %q, log:\n%s", c.steady, c.core.ModeSet, logs.String())
		}
	}
}

// Our ACK is sent again each time the network resends its 200.
func TestACKResentForRepeated200(t *testing.T) {
	e := registered(t, simims.Config{IgnoreACKs: 2})
	dialActive(t, e)
	time.Sleep(64*sip.T1 + 300*time.Millisecond)
	if n := e.core.IgnoredACKs(); n != 2 {
		t.Fatalf("core ignored %d ACKs: ours was not resent", n)
	}
	callIs(t, e, Active)
	if got := e.core.CallState(testNumber); got != "active" {
		t.Fatalf("core state %q", got)
	}
}

// With no ACK at all the call ends with a BYE after 64*T1.
func TestNoACKEndsCall(t *testing.T) {
	e := registered(t, simims.Config{DropACKs: 1 << 20})
	incomingAnswered(t, e)
	noCalls(t, e)
	waitFor(t, time.Second, "BYE", func() bool { return slices.Contains(e.core.Requests(testNumber), "BYE esp") })
}

// Declining while the caller's resources are not yet up answers 603 at
// once, with no ringing first.
func TestDeclineWhileWaitingForResources(t *testing.T) {
	inTime(t, func() (late string) {
		e := registered(t, simims.Config{HoldQoS: true})
		invited := time.Now()
		if err := e.core.Invite(testNumber, caller); err != nil {
			t.Fatal(err)
		}
		callIs(t, e, Incoming)
		waitFor(t, 3*time.Second, "183", func() bool { return slices.Contains(e.core.Responses(testNumber), "183 INVITE rel") })
		if err := e.ua.Hangup(ctxT(t)); err != nil {
			t.Fatal(err)
		}
		if d := time.Since(invited); d >= 8*sip.T1 { // it rings after that, resources or not
			late = fmt.Sprintf("declined %v after the INVITE", d)
		}
		noCalls(t, e)
		waitFor(t, 3*time.Second, "603", func() bool { return e.core.LastResponse(testNumber) == 603 })
		if got := e.core.Responses(testNumber); late == "" && slices.ContainsFunc(got, func(r string) bool { return strings.HasPrefix(r, "180 ") }) {
			t.Errorf("rang before declining: %q", got)
		}
		return late
	})
}

// A CANCEL that finds the call already answered sends a BYE instead.
func TestCancelAfterAnswerSendsBye(t *testing.T) {
	e := registered(t, simims.Config{})
	dialActive(t, e)
	e.ua.mu.Lock()
	c := e.ua.calls[0]
	e.ua.mu.Unlock()
	e.ua.cancel(ctxT(t), c)
	noCalls(t, e)
	waitFor(t, time.Second, "core hung up", func() bool { return e.core.CallState(testNumber) == "" })
	if !slices.Contains(e.core.Requests(testNumber), "BYE esp") {
		t.Fatalf("requests %q", e.core.Requests(testNumber))
	}
}

// A hang-up with the network gone gives up when its context ends.
func TestHangupHonoursContext(t *testing.T) {
	e := registered(t, simims.Config{})
	dialActive(t, e)
	e.tap.cut.Store(true)
	defer e.tap.cut.Store(false)
	ctx, cancel := context.WithTimeout(context.Background(), 10*sip.T1)
	defer cancel()
	start := time.Now()
	e.ua.Hangup(ctx)
	if d := time.Since(start); d > 60*sip.T1 { // it would last 64*T1
		t.Fatalf("Hangup took %v", d)
	}
	noCalls(t, e)
}

// The answer to an UPDATE, and our own UPDATE, carry our Contact: both
// are target refreshes (RFC 3311).
func TestTargetRefreshCarriesContact(t *testing.T) {
	e := registered(t, simims.Config{SessionExpires: 2})
	dialActive(t, e)
	res := e.core.RefreshSession(testNumber)
	if res == nil || res.Contact() == nil || !strings.Contains(res.Contact().Value(), "+g.3gpp.icsi-ref") {
		t.Fatalf("200 to UPDATE: %v", res)
	}
	waitFor(t, 3*time.Second, "UE's UPDATE", func() bool { return e.core.UpdateContact(testNumber) != "" })
	if got := e.core.UpdateContact(testNumber); !strings.Contains(got, "+g.3gpp.icsi-ref") {
		t.Fatalf("Contact of the UE's UPDATE %q", got)
	}
}

// A refresh that gets no answer is tried again while the registration
// lasts, and the call stays up meanwhile.
func TestRefreshRetriedWhenUnanswered(t *testing.T) {
	old := refreshRetry
	refreshRetry = 100 * time.Millisecond
	t.Cleanup(func() { refreshRetry = old })
	e := registered(t, simims.Config{})
	dialActive(t, e)
	before := count(e.core.Requests(testNumber), "REGISTER esp")
	e.tap.cut.Store(true)
	e.ua.mu.Lock()
	r := e.ua.reg
	r.refreshAt = time.Now()
	e.ua.mu.Unlock()
	e.ua.trigger(kick{r: r})
	time.Sleep(64*sip.T1 + 300*time.Millisecond) // the first refresh times out
	if !e.ua.State().Registered {
		t.Fatal("registration dropped after one unanswered refresh")
	}
	callIs(t, e, Active)
	e.tap.cut.Store(false)
	waitFor(t, 5*time.Second, "refresh", func() bool {
		return count(e.core.Requests(testNumber), "REGISTER esp") > before && e.ua.State().Registered
	})
	callIs(t, e, Active)
}

// The network forgets the connection without a word. The UE notices when it
// has been idle for a while, and calls go on; before that, one call is lost.
func TestCallAfterForgottenConnection(t *testing.T) {
	core := simims.Config{NullEnc: true, AutoAnswer: 200 * time.Millisecond}
	t.Run("noticed", func(t *testing.T) {
		e := setup(t, options{core: core, alive: 600 * time.Millisecond})
		waitFor(t, 3*time.Second, "the subscription", e.subscribed)
		e.tap.lost.Store(true)
		time.Sleep(2 * time.Second)
		dialActive(t, e)
	})
	for _, hangup := range []bool{false, true} {
		t.Run(fmt.Sprintf("not yet, hung up %v", hangup), func(t *testing.T) {
			e := registered(t, core)
			waitFor(t, 3*time.Second, "the subscription", e.subscribed)
			e.tap.lost.Store(true)
			if err := e.ua.Dial(ctxT(t), "13800009999"); err != nil {
				t.Fatal(err)
			}
			if hangup { // does not wait for the transaction's end
				ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
				defer cancel()
				e.ua.Hangup(ctx)
			}
			noCalls(t, e)
			time.Sleep(50 * time.Millisecond)
			dialActive(t, e)
		})
	}
}

// A refresh that gets no answer during a call makes a new connection as
// well, or neither would outlast the registration.
func TestRefreshOverForgottenConnectionDuringCall(t *testing.T) {
	old := refreshRetry
	refreshRetry = 100 * time.Millisecond
	t.Cleanup(func() { refreshRetry = old })
	e := registered(t, simims.Config{NullEnc: true})
	dialActive(t, e)
	until := e.ua.State().Until
	e.tap.lost.Store(true)
	refreshNow(e)
	waitFor(t, 5*time.Second, "the refresh", func() bool { return e.ua.State().Until.After(until) })
	callIs(t, e, Active)
	if got := count(e.core.Requests(testNumber), "REGISTER plain"); got != 1 {
		t.Fatalf("%d registrations", got)
	}
}

// The connection a refresh went over dies, and a call makes a new one: the
// refresh giving up must not end that, or the call never hears its answer.
func TestLateRefreshLeavesNewConnection(t *testing.T) {
	e := registered(t, simims.Config{NullEnc: true, AutoAnswer: 64*sip.T1 + 400*time.Millisecond})
	waitFor(t, 3*time.Second, "the subscription", e.subscribed)
	e.tap.lost.Store(true)
	refreshNow(e)
	time.Sleep(50 * time.Millisecond)
	if !e.core.HangUp(testNumber) {
		t.Fatal("no connection to close")
	}
	time.Sleep(500 * time.Millisecond) // our own FIN is lost: the port must be free all the same
	dialActive(t, e)
}

// A UA that stops while an INVITE of its own has had no answer at all
// deregisters over a new connection.
func TestStopWithUnansweredCall(t *testing.T) {
	e := setup(t, options{core: simims.Config{NullEnc: true}, noRun: true})
	ctx, cancel := context.WithCancel(e.ctx)
	go func() { e.done <- e.ua.Run(ctx) }()
	waitFor(t, 3*time.Second, "the subscription", e.subscribed)
	e.tap.lost.Store(true)
	if err := e.ua.Dial(ctxT(t), "13800009999"); err != nil {
		t.Fatal(err)
	}
	cancel()
	err := <-e.done
	e.done <- err
	if err != nil || e.ua.Ending() != Deregistered || e.core.Registered(testNumber) {
		t.Fatalf("Run = %v, ending %v, registered at the core %v", err, e.ua.Ending(), e.core.Registered(testNumber))
	}
}

// A call that comes in over UDP, INVITE and all, in fragments.
func TestIncomingOverUDP(t *testing.T) {
	e := registered(t, simims.Config{LongUDP: true})
	if err := e.core.Invite(testNumber, caller); err != nil {
		t.Fatal(err)
	}
	waitFor(t, 3*time.Second, "180", func() bool { return slices.Contains(e.core.Responses(testNumber), "180 INVITE") })
	if err := e.ua.Answer(ctxT(t)); err != nil {
		t.Fatal(err)
	}
	callIs(t, e, Active)
	waitFor(t, time.Second, "core active", func() bool { return e.core.CallState(testNumber) == "active" })
	if err := e.core.Hangup(testNumber); err != nil {
		t.Fatal(err)
	}
	noCalls(t, e)
	if d := e.st.Drops(); len(d) != 0 {
		t.Fatalf("dropped %v", d)
	}
}
