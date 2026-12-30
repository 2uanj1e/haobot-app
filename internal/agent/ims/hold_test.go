package ims

import (
	"context"
	"errors"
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

const caller2 = "+8613900000003"

func waitCalls(t *testing.T, e *env, check func([]Call) bool, what string) []Call {
	t.Helper()
	var got []Call
	waitFor(t, 4*time.Second, what, func() bool {
		got = e.ua.Calls()
		return check(got)
	})
	return got
}

func hearsTone(t *testing.T, s *media.Stream, hz float64) {
	t.Helper()
	frame := make([]byte, media.FrameBytes)
	deadline := time.Now().Add(2 * time.Second)
	for {
		if time.Now().After(deadline) {
			t.Fatalf("did not hear %.0f Hz", hz)
		}
		if _, err := readAll(s, frame); err != nil {
			t.Fatal(err)
		}
		if tone(frame, hz) > 0.5 {
			return
		}
	}
}

func TestWaitingCallDeclineLeavesActive(t *testing.T) {
	e := registered(t, simims.Config{})
	first := incomingAnswered(t, e)
	if err := e.core.Invite(testNumber, caller2); err != nil {
		t.Fatal(err)
	}
	calls := waitCalls(t, e, func(c []Call) bool { return len(c) == 2 && c[1].State == Waiting }, "waiting")
	second := calls[1]
	if err := e.ua.HangupCall(ctxT(t), second.ID); err != nil {
		t.Fatal(err)
	}
	waitCalls(t, e, func(c []Call) bool { return len(c) == 1 && c[0].ID == first.ID && c[0].State == Active }, "active intact")
	waitFor(t, time.Second, "603", func() bool { return e.core.LastResponse(testNumber) == 603 })
	if err := e.ua.HangupCall(ctxT(t), first.ID); err != nil {
		t.Fatal(err)
	}
	noCalls(t, e)
}

func TestWaitingCallCancelledByCallerLeavesActive(t *testing.T) {
	e := registered(t, simims.Config{})
	first := incomingAnswered(t, e)
	if err := e.core.Invite(testNumber, caller2); err != nil {
		t.Fatal(err)
	}
	waitCalls(t, e, func(c []Call) bool { return len(c) == 2 && c[1].State == Waiting }, "waiting")
	if err := e.core.HangupFrom(testNumber, caller2); err != nil {
		t.Fatal(err)
	}
	waitCalls(t, e, func(c []Call) bool { return len(c) == 1 && c[0].ID == first.ID && c[0].State == Active }, "active intact")
	waitFor(t, time.Second, "487", func() bool { return e.core.LastResponse(testNumber) == 487 })
}

func TestHoldAndAcceptSwapAndAutoResume(t *testing.T) {
	e := registered(t, simims.Config{})
	first := incomingAnswered(t, e)
	// Ensure media codec is available before audio checks; still test signalling if not.
	s1, s1Err := e.ua.AudioFor(first.ID)
	hasAudio := s1Err == nil
	if hasAudio {
		hearsTone(t, s1, 440)
	}

	if err := e.core.Invite(testNumber, caller2); err != nil {
		t.Fatal(err)
	}
	calls := waitCalls(t, e, func(c []Call) bool { return len(c) == 2 && c[1].State == Waiting }, "waiting")
	second := calls[1]

	// Hold call 1 and accept call 2.
	if err := e.ua.AnswerCall(ctxT(t), second.ID, true); err != nil {
		t.Fatal(err)
	}
	waitCalls(t, e, func(c []Call) bool {
		return len(c) == 2 && c[0].ID == first.ID && c[0].State == Held && c[1].ID == second.ID && c[1].State == Active
	}, "first held, second active")
	waitFor(t, time.Second, "core sees first held", func() bool { return e.core.CallHeld(testNumber, 0) })
	if e.core.CallHeld(testNumber, 1) {
		t.Fatal("second call should not be held")
	}
	if hasAudio {
		s2, err := e.ua.AudioFor(second.ID)
		if err != nil {
			t.Fatal(err)
		}
		hearsTone(t, s2, 440)
	}

	// Swap back to call 1.
	if err := e.ua.HoldCall(ctxT(t), first.ID, false); err != nil {
		t.Fatal(err)
	}
	waitCalls(t, e, func(c []Call) bool {
		return len(c) == 2 && c[0].ID == first.ID && c[0].State == Active && c[1].ID == second.ID && c[1].State == Held
	}, "first active, second held")
	waitFor(t, time.Second, "core sees second held", func() bool { return !e.core.CallHeld(testNumber, 0) && e.core.CallHeld(testNumber, 1) })
	if hasAudio {
		s1.Drain()
		// Write and verify call 1 stream stays open.
		if _, err := s1.Write(make([]byte, media.FrameBytes)); err != nil {
			t.Fatal(err)
		}
	}

	// Remote hangs up the active call (first); held call (second) auto-resumes.
	if err := e.core.HangupFrom(testNumber, caller); err != nil {
		t.Fatal(err)
	}
	waitCalls(t, e, func(c []Call) bool {
		return len(c) == 1 && c[0].ID == second.ID && c[0].State == Active
	}, "second auto-resumed")
	waitFor(t, 2*time.Second, "core sees second unheld", func() bool { return !e.core.CallHeld(testNumber, 0) })

	if err := e.ua.HangupCall(ctxT(t), second.ID); err != nil {
		t.Fatal(err)
	}
	noCalls(t, e)
}

func TestEndAndAccept(t *testing.T) {
	e := registered(t, simims.Config{})
	first := incomingAnswered(t, e)
	if err := e.core.Invite(testNumber, caller2); err != nil {
		t.Fatal(err)
	}
	calls := waitCalls(t, e, func(c []Call) bool { return len(c) == 2 && c[1].State == Waiting }, "waiting")
	second := calls[1]

	if err := e.ua.AnswerCall(ctxT(t), second.ID, false); err != nil {
		t.Fatal(err)
	}
	waitCalls(t, e, func(c []Call) bool {
		return len(c) == 1 && c[0].ID == second.ID && c[0].State == Active
	}, "only second active")
	waitFor(t, 3*time.Second, "the core to have one call", func() bool { return e.core.CallCount(testNumber) == 1 })
	_ = first
}

func TestLocalHangupActiveAutoResumesHeld(t *testing.T) {
	e := registered(t, simims.Config{})
	first := incomingAnswered(t, e)
	if err := e.core.Invite(testNumber, caller2); err != nil {
		t.Fatal(err)
	}
	calls := waitCalls(t, e, func(c []Call) bool { return len(c) == 2 && c[1].State == Waiting }, "waiting")
	second := calls[1]
	if err := e.ua.AnswerCall(ctxT(t), second.ID, true); err != nil {
		t.Fatal(err)
	}
	waitCalls(t, e, func(c []Call) bool { return len(c) == 2 && c[0].State == Held && c[1].State == Active }, "held/active")

	if err := e.ua.HangupCall(ctxT(t), second.ID); err != nil {
		t.Fatal(err)
	}
	waitCalls(t, e, func(c []Call) bool { return len(c) == 1 && c[0].ID == first.ID && c[0].State == Active }, "first auto-resumed")
	waitFor(t, 2*time.Second, "core unheld", func() bool { return !e.core.CallHeld(testNumber, 0) })
}

func TestRemoteByeHeldLeavesActive(t *testing.T) {
	e := registered(t, simims.Config{})
	first := incomingAnswered(t, e)
	if err := e.core.Invite(testNumber, caller2); err != nil {
		t.Fatal(err)
	}
	calls := waitCalls(t, e, func(c []Call) bool { return len(c) == 2 && c[1].State == Waiting }, "waiting")
	second := calls[1]
	if err := e.ua.AnswerCall(ctxT(t), second.ID, true); err != nil {
		t.Fatal(err)
	}
	waitCalls(t, e, func(c []Call) bool { return len(c) == 2 && c[0].State == Held && c[1].State == Active }, "held/active")

	if err := e.core.HangupFrom(testNumber, caller); err != nil {
		t.Fatal(err)
	}
	waitCalls(t, e, func(c []Call) bool { return len(c) == 1 && c[0].ID == second.ID && c[0].State == Active }, "second stays active")
	_ = first
}

func TestLoneHoldResumeAndIncomingReinvite(t *testing.T) {
	e := registered(t, simims.Config{})
	c := incomingAnswered(t, e)
	if err := e.ua.HoldCall(ctxT(t), c.ID, true); err != nil {
		t.Fatal(err)
	}
	waitCalls(t, e, func(calls []Call) bool { return len(calls) == 1 && calls[0].State == Held }, "held")
	waitFor(t, time.Second, "core held", func() bool { return e.core.CallHeld(testNumber, 0) })

	// Incoming re-INVITE with sendrecv while we locally hold must keep sendonly.
	res, err := e.core.Reoffer(testNumber, sip.INVITE, "sendrecv")
	if err != nil || res.StatusCode != 200 {
		t.Fatalf("re-INVITE: %v %v", res, err)
	}
	s, err := media.ParseSDP(res.Body(), false)
	if err != nil {
		t.Fatal(err)
	}
	if s.Direction != "sendonly" {
		t.Fatalf("expected sendonly while locally held, got %q", s.Direction)
	}

	// Offerless re-INVITE while locally held must keep sendonly.
	res, err = e.core.Reoffer(testNumber, sip.INVITE, "ask")
	if err != nil || res.StatusCode != 200 {
		t.Fatalf("offerless re-INVITE: %v %v", res, err)
	}
	if !strings.Contains(string(res.Body()), "a=sendonly") {
		t.Fatalf("expected sendonly in offerless re-INVITE answer:\n%s", res.Body())
	}

	if err := e.ua.HoldCall(ctxT(t), c.ID, false); err != nil {
		t.Fatal(err)
	}
	waitCalls(t, e, func(calls []Call) bool { return len(calls) == 1 && calls[0].State == Active }, "resumed")
	waitFor(t, time.Second, "core unheld", func() bool { return !e.core.CallHeld(testNumber, 0) })
}

func TestHoldAndAcceptRollbackOnEarlyCancel(t *testing.T) {
	// The second caller hangs up before the first call's hold is agreed on:
	// only then does AnswerCall turn to the second.
	var e *env
	var hold sync.Once
	e = registered(t, simims.Config{RefuseReinvite: func(req *sip.Request) int {
		if strings.Contains(string(req.Body()), "a=sendonly") {
			hold.Do(func() {
				if err := e.core.HangupFrom(testNumber, caller2); err != nil {
					t.Error(err)
				}
			})
		}
		return 0
	}})
	first := incomingAnswered(t, e)
	e.core.SetHoldQoS(true)
	if err := e.core.Invite(testNumber, caller2); err != nil {
		t.Fatal(err)
	}
	calls := waitCalls(t, e, func(c []Call) bool { return len(c) == 2 && c[1].State == Waiting }, "waiting")
	second := calls[1]
	if err := e.ua.AnswerCall(ctxT(t), second.ID, true); err == nil {
		t.Fatal("expected error when waiting call cancelled during answer")
	}
	waitCalls(t, e, func(c []Call) bool { return len(c) == 1 && c[0].ID == first.ID && c[0].State == Active }, "first resumed after rollback")
	waitFor(t, 2*time.Second, "core sees first unheld", func() bool { return !e.core.CallHeld(testNumber, 0) })
}

// heldAndActive has the first of two calls on hold and the second active.
func heldAndActive(t *testing.T, e *env) (first, second Call) {
	t.Helper()
	first = incomingAnswered(t, e)
	if err := e.core.Invite(testNumber, caller2); err != nil {
		t.Fatal(err)
	}
	second = waitCalls(t, e, func(c []Call) bool { return len(c) == 2 && c[1].State == Waiting }, "waiting")[1]
	if err := e.ua.AnswerCall(ctxT(t), second.ID, true); err != nil {
		t.Fatal(err)
	}
	waitCalls(t, e, func(c []Call) bool { return len(c) == 2 && c[0].State == Held && c[1].State == Active }, "held/active")
	return first, second
}

// Whoever is on hold hangs up during the swap: the call the user talked on
// comes back.
func TestSwapUndoneWhenTheHeldCallEnds(t *testing.T) {
	for _, during := range []string{"hold", "resume"} {
		t.Run(during, func(t *testing.T) {
			var left atomic.Int32 // re-INVITEs until the one that waits for the hangup
			came, gone := make(chan struct{}), make(chan struct{})
			e := registered(t, simims.Config{SlowReinvite: time.Millisecond, RefuseReinvite: func(*sip.Request) int {
				if left.Add(-1) == 0 {
					close(came)
					<-gone
				}
				return 0
			}})
			first, second := heldAndActive(t, e)
			left.Store(1)
			if during == "resume" {
				left.Store(2)
			}
			swapped := make(chan error, 1)
			go func() { swapped <- e.ua.HoldCall(ctxT(t), first.ID, false) }()
			<-came
			err := e.core.HangupFrom(testNumber, caller)
			close(gone)
			if err != nil {
				t.Fatal(err)
			}
			if err := <-swapped; !errors.Is(err, ErrNoCall) {
				t.Errorf("got %v, want %v", err, ErrNoCall)
			}
			waitCalls(t, e, func(c []Call) bool { return len(c) == 1 && c[0].ID == second.ID && c[0].State == Active }, "the call before the swap")
			if e.core.CallHeld(testNumber, 0) {
				t.Error("the network still has it on hold")
			}
		})
	}
}

// The held side refuses to come back, or does not answer. The error is that
// one's, however the undo goes and whether or not the caller waits for it.
func TestSwapUndoneWhenRefused(t *testing.T) {
	refusing := func(refuse *atomic.Int32) simims.Config {
		return simims.Config{SlowReinvite: 100 * time.Millisecond, RefuseReinvite: func(req *sip.Request) int {
			if strings.Contains(string(req.Body()), "a=sendonly") || refuse.Add(-1) < 0 {
				return 0
			}
			return 500
		}}
	}
	t.Run("refused", func(t *testing.T) {
		var refuse atomic.Int32
		e := registered(t, refusing(&refuse))
		first, second := heldAndActive(t, e)
		refuse.Store(1)
		if err := e.ua.HoldCall(ctxT(t), first.ID, false); err == nil || !strings.Contains(err.Error(), "500") {
			t.Errorf("got %v, want the refusal", err)
		}
		waitCalls(t, e, func(c []Call) bool {
			return len(c) == 2 && c[0].State == Held && c[1].ID == second.ID && c[1].State == Active
		}, "as before the swap")
	})
	t.Run("without its caller", func(t *testing.T) {
		var refuse atomic.Int32
		e := registered(t, refusing(&refuse))
		first, second := heldAndActive(t, e)
		refuse.Store(1)
		ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
		defer cancel()
		if err := e.ua.HoldCall(ctx, first.ID, false); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("got %v, want the caller's deadline", err)
		}
		waitFor(t, 2*time.Second, "the refusal", func() bool { return refuse.Load() <= 0 })
		waitCalls(t, e, func(c []Call) bool {
			return len(c) == 2 && c[0].State == Held && c[1].ID == second.ID && c[1].State == Active
		}, "as before the swap")
	})
	t.Run("the undo too", func(t *testing.T) {
		var refuse atomic.Int32
		e := registered(t, refusing(&refuse))
		first, second := heldAndActive(t, e)
		refuse.Store(2)
		if err := e.ua.HoldCall(ctxT(t), first.ID, false); err == nil || !strings.Contains(err.Error(), "500") {
			t.Errorf("got %v, want the refusal", err)
		}
		if refuse.Load() != 0 {
			t.Error("the undo was not tried")
		}
		if err := e.ua.HoldCall(ctxT(t), second.ID, false); err != nil {
			t.Error("not even by hand:", err)
		}
	})
	t.Run("no longer there", func(t *testing.T) {
		e := registered(t, simims.Config{})
		first, second := heldAndActive(t, e)
		if err := e.core.Forget(testNumber, caller); err != nil {
			t.Fatal(err)
		}
		if err := e.ua.HoldCall(ctxT(t), first.ID, false); !errors.Is(err, ErrNoCall) || !strings.Contains(err.Error(), "481") {
			t.Errorf("got %v, want the 481", err)
		}
		waitCalls(t, e, func(c []Call) bool { return len(c) == 1 && c[0].ID == second.ID && c[0].State == Active }, "the call before the swap")
	})
	t.Run("no answer to anything", func(t *testing.T) {
		var e *env
		var cut atomic.Bool
		e = registered(t, simims.Config{SlowReinvite: 100 * time.Millisecond, RefuseReinvite: func(*sip.Request) int {
			if cut.Load() { // the hold came, and nothing gets through from here on
				e.tap.cut.Store(true)
			}
			return 0
		}})
		first, _ := heldAndActive(t, e)
		cut.Store(true)
		swapped := make(chan error, 1)
		go func() { swapped <- e.ua.HoldCall(ctxT(t), first.ID, false) }()
		if err := <-swapped; !errors.Is(err, ErrNoCall) || !strings.Contains(err.Error(), "没有回应") {
			t.Errorf("got %v, want that nobody answered", err)
		}
		noCalls(t, e)
	})
}

// The first caller is gone and the BYE got lost: nothing is in the way of
// answering the second.
func TestAnswerWaitingWhenTheFirstIsGone(t *testing.T) {
	e := registered(t, simims.Config{})
	incomingAnswered(t, e)
	if err := e.core.Invite(testNumber, caller2); err != nil {
		t.Fatal(err)
	}
	second := waitCalls(t, e, func(c []Call) bool { return len(c) == 2 && c[1].State == Waiting }, "waiting")[1]
	if err := e.core.Forget(testNumber, caller); err != nil {
		t.Fatal(err)
	}
	if err := e.ua.AnswerCall(ctxT(t), second.ID, true); err != nil {
		t.Fatal(err)
	}
	waitCalls(t, e, func(c []Call) bool { return len(c) == 1 && c[0].ID == second.ID && c[0].State == Active }, "the second answered")
}

func TestWaitingDuringOutgoingAlerting(t *testing.T) {
	e := registered(t, simims.Config{})
	// Ending 0000 stays alerting without auto-answer.
	if err := e.ua.Dial(ctxT(t), "13800000000"); err != nil {
		t.Fatal(err)
	}
	callIs(t, e, Alerting)
	if err := e.core.Invite(testNumber, caller2); err != nil {
		t.Fatal(err)
	}
	calls := waitCalls(t, e, func(c []Call) bool { return len(c) == 2 && c[0].State == Alerting && c[1].State == Waiting }, "waiting during alerting")
	if err := e.ua.AnswerCall(ctxT(t), calls[1].ID, true); err != nil {
		t.Fatal(err)
	}
	waitCalls(t, e, func(c []Call) bool { return len(c) == 1 && c[0].ID == calls[1].ID && c[0].State == Active }, "waiting answered, outgoing cancelled")
	if !slices.Contains(e.core.Requests(testNumber), "CANCEL esp") {
		t.Fatalf("requests %q", e.core.Requests(testNumber))
	}
}

func TestSDPBodyExtraction(t *testing.T) {
	const sampleSDP = "v=0\r\no=- 1 1 IN IP6 ::1\r\ns=-\r\nc=IN IP6 ::1\r\nt=0 0\r\nm=audio 4000 RTP/AVP 104\r\na=rtpmap:104 AMR-WB/16000\r\n"
	cwXML := "<?xml version=\"1.0\" encoding=\"UTF-8\"?><cw-info/>"

	makeMultipart := func(boundary string, parts [][2]string) []byte {
		var b strings.Builder
		for _, p := range parts {
			b.WriteString("--" + boundary + "\r\n")
			b.WriteString("Content-Type: " + p[0] + "\r\n\r\n")
			b.WriteString(p[1] + "\r\n")
		}
		b.WriteString("--" + boundary + "--\r\n")
		return []byte(b.String())
	}

	makeReq := func(ctHeaderName, ctVal string, body []byte) *sip.Request {
		req := sip.NewRequest(sip.INVITE, sip.Uri{Scheme: "sip", User: "test", Host: "ims"})
		if ctVal != "" {
			req.AppendHeader(sip.NewHeader(ctHeaderName, ctVal))
		}
		req.SetBody(body)
		return req
	}

	// 1. Plain application/sdp
	got := sdpBody(makeReq("Content-Type", "application/sdp", []byte(sampleSDP)))
	if string(got) != sampleSDP {
		t.Fatalf("plain SDP mismatch: %q", got)
	}

	// 2. multipart/mixed with SDP first
	mp1 := makeMultipart("zte-cw", [][2]string{
		{"application/sdp", sampleSDP},
		{"application/vnd.3gpp.cw+xml", cwXML},
	})
	req1 := makeReq("Content-Type", `multipart/mixed; boundary="zte-cw"`, mp1)
	if got := sdpBody(req1); !strings.Contains(string(got), "m=audio 4000") {
		t.Fatalf("multipart SDP-first failed: %q", got)
	}
	if parts := multipartParts(req1); !slices.Equal(parts, []string{"application/sdp", "application/vnd.3gpp.cw+xml"}) {
		t.Fatalf("multipartParts = %v", parts)
	}

	// 3. multipart/mixed with cw+xml first, SDP second
	mp2 := makeMultipart("cw-rev", [][2]string{
		{"application/vnd.3gpp.cw+xml", cwXML},
		{"application/sdp; charset=utf-8", sampleSDP},
	})
	if got := sdpBody(makeReq("Content-Type", "multipart/mixed; boundary=cw-rev", mp2)); !strings.Contains(string(got), "m=audio 4000") {
		t.Fatalf("multipart SDP-second failed: %q", got)
	}

	// 4. Nested multipart
	inner := makeMultipart("inner-b", [][2]string{{"application/sdp", sampleSDP}})
	outer := makeMultipart("outer-b", [][2]string{
		{"application/vnd.3gpp.cw+xml", cwXML},
		{"multipart/alternative; boundary=inner-b", string(inner)},
	})
	if got := sdpBody(makeReq("Content-Type", "multipart/mixed; boundary=outer-b", outer)); !strings.Contains(string(got), "m=audio 4000") {
		t.Fatalf("nested multipart failed: %q", got)
	}

	// 5. Non-SDP-only multipart returns nil
	onlyXML := makeMultipart("xml-only", [][2]string{{"application/vnd.3gpp.cw+xml", cwXML}})
	if got := sdpBody(makeReq("Content-Type", "multipart/mixed; boundary=xml-only", onlyXML)); len(got) != 0 {
		t.Fatalf("expected nil for XML-only multipart, got %q", got)
	}

	// 6. Missing Content-Type returns raw body (compat with synthetic messages)
	if got := sdpBody(makeReq("", "", []byte(sampleSDP))); string(got) != sampleSDP {
		t.Fatalf("missing Content-Type should return raw body, got %q", got)
	}

	// 7. Compact Content-Type header "c:"
	if got := sdpBody(makeReq("c", `multipart/mixed; boundary="zte-cw"`, mp1)); !strings.Contains(string(got), "m=audio 4000") {
		t.Fatalf("compact c: header multipart failed: %q", got)
	}

	// 8. Unquoted boundary with RFC 2045 tspecials ('=', '/', ':')
	const weirdBoundary = "----=_Part_123/zte:cw"
	mpWeird := makeMultipart(weirdBoundary, [][2]string{
		{"application/sdp", sampleSDP},
		{"application/vnd.3gpp.cw+xml", cwXML},
	})
	reqWeird := makeReq("Content-Type", "multipart/mixed; boundary="+weirdBoundary, mpWeird)
	if got := sdpBody(reqWeird); !strings.Contains(string(got), "m=audio 4000") {
		t.Fatalf("unquoted tspecials boundary SDP extraction failed: %q", got)
	}
	if parts := multipartParts(reqWeird); !slices.Equal(parts, []string{"application/sdp", "application/vnd.3gpp.cw+xml"}) {
		t.Fatalf("unquoted tspecials boundary multipartParts = %v", parts)
	}
}

func TestMultipartMixedCallWaitingInvite(t *testing.T) {
	var tr traces
	e := tracedCalls(t, simims.Config{}, &tr)
	e.core.SetWrapWaitingMultipart(true)

	// First call answered and active
	first := incomingAnswered(t, e)

	// Second call arrives wrapped in multipart/mixed (application/sdp + cw+xml)
	if err := e.core.Invite(testNumber, caller2); err != nil {
		t.Fatal(err)
	}
	calls := waitCalls(t, e, func(c []Call) bool { return len(c) == 2 && c[1].State == Waiting }, "multipart waiting call")
	second := calls[1]
	if second.ID == first.ID {
		t.Fatalf("expected distinct call IDs")
	}

	// Verify 180 Ringing carried Alert-Info call-waiting and NO 488 was sent
	waitFor(t, 2*time.Second, "call-waiting trace", func() bool {
		return tr.has("Alert-Info") && tr.has("call-waiting")
	})
	for _, s := range tr.all() {
		if strings.Contains(s, "488") {
			t.Fatalf("unexpected 488 in trace: %s", s)
		}
	}
	sawParts := slices.ContainsFunc(tr.all(), func(s string) bool {
		return strings.Contains(s, "multipart/mixed (application/sdp, application/vnd.3gpp.cw+xml)") && strings.Contains(s, "SDP ")
	})
	if !sawParts {
		t.Fatalf("trace missing multipart part summary and extracted SDP:\n%s", strings.Join(tr.all(), "\n"))
	}

	// Hold & Accept connects call 2 and holds call 1
	if err := e.ua.AnswerCall(ctxT(t), second.ID, true); err != nil {
		t.Fatal(err)
	}
	waitCalls(t, e, func(c []Call) bool {
		return len(c) == 2 && c[0].ID == first.ID && c[0].State == Held && c[1].ID == second.ID && c[1].State == Active
	}, "first held, second active")
}
