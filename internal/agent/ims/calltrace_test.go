package ims

import (
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/emiago/sipgo/sip"

	"github.com/f0rmatting/haobot/internal/agent/simims"
)

// inOrder reports the first of want that no trace line after the one before
// it has, or "".
func (tr *traces) inOrder(want ...string) string {
	lines := tr.all()
	for _, w := range want {
		i := slices.IndexFunc(lines, func(l string) bool {
			for part := range strings.SplitSeq(w, " + ") {
				if !strings.Contains(l, part) {
					return false
				}
			}
			return true
		})
		if i < 0 {
			return w
		}
		lines = lines[i+1:]
	}
	return ""
}

func (tr *traces) noIdentity(t *testing.T, more ...string) {
	t.Helper()
	for _, line := range tr.all() {
		for _, s := range append(more, testIMSI, testIMEI, testNumber, "138000010", "fd8a:", "00012F4") {
			if strings.Contains(line, s) {
				t.Errorf("trace shows %q: %s", s, line)
			}
		}
	}
}

func tracedCalls(t *testing.T, core simims.Config, tr *traces, more ...func(*Config)) *env {
	e := setup(t, options{core: core, config: func(c *Config) {
		c.Trace = tr.add
		c.AccessInfo = func() string { return testPANI }
		for _, f := range more {
			f(c)
		}
	}})
	waitFor(t, 3*time.Second, "registration", func() bool { return e.ua.State().Registered })
	return e
}

func TestIncomingCallIsTraced(t *testing.T) {
	var tr *traces
	inTime(t, func() string {
		tr = new(traces)
		var logs lockedBuffer
		e := tracedCalls(t, simims.Config{}, tr, func(c *Config) { c.Log = slog.New(slog.NewTextHandler(&logs, nil)) })
		incomingAnswered(t, e)
		waitFor(t, 3*time.Second, "the ACK", func() bool { return tr.has("← ACK") })
		if err := e.ua.Hangup(ctxT(t)); err != nil {
			t.Fatal(err)
		}
		noCalls(t, e)
		return rangEarly(&logs)
	})
	if miss := tr.inOrder(
		"← INVITE + Supported 100rel, precondition + Record-Route 1 条 + P-Asserted-Identity + SDP IP6 audio RTP/AVP + AMR-WB/16000 + curr qos local none + des qos mandatory local sendrecv + 字节",
		"→ 100 Trying + 答 INVITE",
		"→ 183 Session Progress + Require precondition, 100rel + RSeq … + SDP + curr qos local sendrecv + conf qos remote sendrecv + 字节",
		"← PRACK + RAck …",
		"→ 200 OK + 答 PRACK",
		"← UPDATE + curr qos local sendrecv",
		"→ 200 OK + Require precondition + 答 UPDATE + SDP",
		"→ 180 Ringing",
		"→ 200 OK + 答 INVITE",
		"← ACK",
		"→ BYE",
		"← 200 OK + 答 BYE",
	); miss != "" {
		t.Errorf("no %q in\n%s", miss, strings.Join(tr.all(), "\n"))
	}
	tr.noIdentity(t, caller, "40000", "40002")
}

func TestCancelledCallIsTraced(t *testing.T) {
	var tr traces
	e := tracedCalls(t, simims.Config{}, &tr)
	if err := e.core.Invite(testNumber, caller); err != nil {
		t.Fatal(err)
	}
	waitFor(t, 3*time.Second, "the 180", func() bool { return tr.has("→ 180") })
	if err := e.core.Hangup(testNumber); err != nil {
		t.Fatal(err)
	}
	noCalls(t, e)
	if miss := tr.inOrder("← CANCEL", "· sipgo 对 CANCEL 回 200"); miss != "" {
		t.Errorf("no %q in\n%s", miss, strings.Join(tr.all(), "\n"))
	}
}

func TestOutgoingCancelIsTraced(t *testing.T) {
	inTime(t, func() (late string) {
		var tr traces
		e := tracedCalls(t, simims.Config{AutoAnswer: time.Minute}, &tr)
		if err := e.ua.Dial(ctxT(t), "13800009999"); err != nil {
			t.Fatal(err)
		}
		callIs(t, e, Alerting)
		if err := e.ua.Hangup(ctxT(t)); err != nil {
			t.Fatal(err)
		}
		noCalls(t, e)
		for _, want := range []string{"→ CANCEL", "← 487"} {
			if !tr.has(want) {
				t.Errorf("no %q in\n%s", want, strings.Join(tr.all(), "\n"))
			}
		}
		// Once the 487 is there, this one is waited for no longer than T1.
		if want := "← 200 OK；答 CANCEL"; !tr.has(want) {
			late = fmt.Sprintf("no %q in\n%s", want, strings.Join(tr.all(), "\n"))
		}
		return late
	})
}

// rangEarly tells whether the UA stopped waiting for the caller's resources,
// which it does after 8*T1: on a slow machine word of them may come later.
func rangEarly(logs *lockedBuffer) string {
	if strings.Contains(logs.String(), "先响铃") {
		return "rang without word of the caller's resources"
	}
	return ""
}

// Answered before the caller's resources are up, the call's 180 goes ahead
// of its 200, and the PRACK of that 180 is not refused if it comes after the
// 200.
func TestLatePRACK(t *testing.T) {
	for range 5 {
		var tr traces
		e := tracedCalls(t, simims.Config{Need100rel: true, HoldQoS: true}, &tr)
		incomingAnswered(t, e)
		waitFor(t, 3*time.Second, "core active", func() bool { return e.core.CallState(testNumber) == "active" })
		time.Sleep(5 * sip.T1) // for the PRACK, unless the caller took the 200 first
		if got := e.core.Responses(testNumber); slices.ContainsFunc(got, func(r string) bool { return strings.HasPrefix(r, "481") }) {
			t.Fatalf("responses %q", got)
		}
		if miss := tr.inOrder("→ 180", "→ 200 OK + 答 INVITE"); miss != "" {
			t.Fatalf("no %q in\n%s", miss, strings.Join(tr.all(), "\n"))
		}
		callIs(t, e, Active)
	}
}

func TestOutgoingCallIsTraced(t *testing.T) {
	var tr traces
	e := tracedCalls(t, simims.Config{}, &tr)
	dialActive(t, e)
	if err := e.ua.Hangup(ctxT(t)); err != nil {
		t.Fatal(err)
	}
	noCalls(t, e)
	if miss := tr.inOrder("→ INVITE + SDP", "← 183 + RSeq", "→ PRACK + RAck", "← 200 OK + 答 INVITE", "→ ACK", "→ BYE", "答 BYE"); miss != "" {
		t.Errorf("no %q in\n%s", miss, strings.Join(tr.all(), "\n"))
	}
	tr.noIdentity(t, "10086")
}

// What a session description tells the log: formats, preconditions and the
// names of what else it has, never an address or a port.
func TestSDPSummary(t *testing.T) {
	const body = "v=0\r\no=user 13800001001 1 IN IP6 2409:8000::1\r\ns=-\r\nc=IN IP6 2409:8000::1\r\nb=AS:49\r\nt=0 0\r\n" +
		"m=audio 50010 RTP/AVP 96 97\r\nb=AS:41\r\na=rtpmap:96 EVS/16000/1\r\na=fmtp:96 br=5.9-24.4;bw=nb-swb\r\na=rtpmap:97 AMR-WB/16000\r\n" +
		"a=curr:qos local none\r\na=conf:qos remote sendrecv\r\na=candidate:1 1 UDP 1 2409:8000::1 50010 typ host\r\na=sendrecv\r\n" +
		"m=video 0 RTP/AVP 98\r\na=inactive\r\n"
	req := sip.NewRequest(sip.INVITE, sip.Uri{Scheme: "sip", Host: "h"})
	req.AppendHeader(sip.NewHeader("Content-Type", "application/sdp"))
	req.SetBody([]byte(body))
	got := summarize(req, mask)
	want := "SDP IP6 audio RTP/AVP 96,97 AS:41 | rtpmap 96 EVS/16000/1 | fmtp 96 br=5.9-24.4;bw=nb-swb | rtpmap 97 AMR-WB/16000 | curr qos local none | conf qos remote sendrecv | sendrecv || video RTP/AVP 98 端口 0 | inactive | 另有 candidate"
	if !strings.HasSuffix(got, want) {
		t.Errorf("got  %s\nwant %s", got, want)
	}
	for _, leak := range []string{"2409", "50010", "13800001001"} {
		if strings.Contains(got, leak) {
			t.Errorf("summary shows %q: %s", leak, got)
		}
	}
	req.SetBody([]byte("v=0\r\nm=audio 1 RTP/AVP 96\r\n" + strings.Repeat("a=fmtp:96 长参数\r\n", 500)))
	if got := summarize(req, mask); len(got) > 1700 || !strings.HasSuffix(got, "…") {
		t.Errorf("a long description takes %d bytes", len(got))
	}
}

// What callers to us may do, and what each must hear: a 180, then our
// answer. The simulated ones hang up on an answer to their SDP that does not
// match it.
func TestIncomingFlows(t *testing.T) {
	for _, c := range []struct {
		name  string
		core  simims.Config
		early bool // answered before the 180
		want  []string
		never string
		warn  bool // it rings without word of the caller's resources
	}{
		{name: "resources up in the INVITE", core: simims.Config{QoSUp: true},
			want: []string{"→ 183", "← PRACK", "→ 200 OK + 答 PRACK", "→ 180", "→ 200 OK + 答 INVITE"}, never: "conf qos"},
		{name: "resources up in the PRACK", core: simims.Config{QoSInPRACK: true},
			want: []string{"→ 183", "← PRACK + curr qos local sendrecv", "→ 200 OK + Require precondition + 答 PRACK + SDP", "→ 180"}, never: "← UPDATE"},
		{name: "resources never up", core: simims.Config{HoldQoS: true}, warn: true,
			want: []string{"→ 183", "← PRACK", "→ 200 OK + 答 PRACK", "→ 180", "→ 200 OK + 答 INVITE"}, never: "← UPDATE"},
		{name: "resources never up, answered early", core: simims.Config{HoldQoS: true}, early: true, warn: true,
			want: []string{"→ 183", "← PRACK", "→ 200 OK + 答 PRACK", "→ 180", "→ 200 OK + 答 INVITE"}, never: "← UPDATE"},
		{name: "preconditions without their tag", core: simims.Config{UntaggedQoS: true},
			want: []string{"← INVITE + curr qos local none", "→ 100", "→ 180", "→ 200 OK + 答 INVITE + SDP"}, never: "→ 183"},
		{name: "video too", core: simims.Config{VideoCall: true},
			want: []string{"→ 183 + SDP IP6 video RTP/AVP 113 端口 0 || audio", "← UPDATE", "→ 200 OK + 答 UPDATE + SDP IP6 video RTP/AVP 113 端口 0 || audio", "→ 180"}},
		{name: "plain, with video and some modes only", core: simims.Config{UntaggedQoS: true, VideoCall: true, ModeSet: "0,1"},
			want: []string{"→ 180", "→ 200 OK + 答 INVITE + SDP IP6 video RTP/AVP 113 端口 0 || audio + mode-set=0,1 "}, never: "→ 183"},
		{name: "some modes only", core: simims.Config{ModeSet: "0,1"},
			want: []string{"→ 183 + mode-set=0,1 ", "← UPDATE", "→ 200 OK + 答 UPDATE + mode-set=0,1 ", "→ 180"}},
	} {
		try := func(t *testing.T) (late string) {
			var tr traces
			var logs lockedBuffer
			e := tracedCalls(t, c.core, &tr, func(c *Config) { c.Log = slog.New(slog.NewTextHandler(&logs, nil)) })
			if err := e.core.Invite(testNumber, caller); err != nil {
				t.Fatal(err)
			}
			callIs(t, e, Incoming)
			if !c.early {
				waitFor(t, 60*sip.T1, "the 180", func() bool { return tr.has("→ 180") })
			}
			if err := e.ua.Answer(ctxT(t)); err != nil {
				t.Fatal(err)
			}
			callIs(t, e, Active)
			waitFor(t, 3*time.Second, "core active", func() bool { return e.core.CallState(testNumber) == "active" })
			if late = rangEarly(&logs); c.warn && late == "" {
				t.Errorf("rang without a word in the log:\n%s", logs.String())
			} else if c.warn {
				late = ""
			}
			if miss := tr.inOrder(c.want...); miss != "" && late == "" {
				t.Errorf("no %q in\n%s", miss, strings.Join(tr.all(), "\n"))
			}
			if c.never != "" && tr.has(c.never) {
				t.Errorf("%q in\n%s", c.never, strings.Join(tr.all(), "\n"))
			}
			if err := e.core.Hangup(testNumber); err != nil {
				t.Fatal(err)
			}
			noCalls(t, e)
			return late
		}
		t.Run(c.name, func(t *testing.T) { inTime(t, func() string { return try(t) }) })
	}
}

// Refused calls say why in the log.
func TestRefusalsSayWhy(t *testing.T) {
	var logs lockedBuffer
	e := setup(t, options{config: func(c *Config) { c.Log = slog.New(slog.NewTextHandler(&logs, nil)) }})
	waitFor(t, 3*time.Second, "registration", func() bool { return e.ua.State().Registered })
	if err := e.core.InviteNoSDP(testNumber, caller); err != nil {
		t.Fatal(err)
	}
	waitFor(t, 3*time.Second, "the 488", func() bool { return e.core.LastResponse(testNumber) == 488 })
	if !strings.Contains(logs.String(), "来电没有 SDP，回 488") {
		t.Errorf("log:\n%s", logs.String())
	}
}

// A 183 that gets no PRACK is sent again and again, all in the trace, and
// the call ends with a 480 and a word in the log.
func TestLost183(t *testing.T) {
	var tr traces
	var logs lockedBuffer
	e := tracedCalls(t, simims.Config{NoPRACK: true}, &tr, func(c *Config) { c.Log = slog.New(slog.NewTextHandler(&logs, nil)) })
	if err := e.core.Invite(testNumber, caller); err != nil {
		t.Fatal(err)
	}
	callIs(t, e, Incoming)
	waitFor(t, 5*time.Second, "the 480", func() bool { return e.core.LastResponse(testNumber) == 480 })
	noCalls(t, e)
	if miss := tr.inOrder("→ 183", "→ 183", "→ 183", "→ 480 + 答 INVITE"); miss != "" || tr.has("→ 180") {
		t.Errorf("no %q, or a 180, in\n%s", miss, strings.Join(tr.all(), "\n"))
	}
	if !strings.Contains(logs.String(), "183 没等到 PRACK") {
		t.Errorf("log:\n%s", logs.String())
	}
}
