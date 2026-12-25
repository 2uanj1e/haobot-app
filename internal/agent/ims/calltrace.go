package ims

// Call signalling in the trace: the messages of a call both ways, in the
// order they went, with how long each was and what its SDP offers, but no
// number, address or tag. What sipgo does by itself is not in it: requests
// that come again and its repeats of our final answers, the ACK of a refusal
// either way, the answers to a CANCEL, which get a line of their own, and a
// CANCEL that comes after our 200.

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/emiago/sipgo"
	"github.com/emiago/sipgo/sip"

	"github.com/f0rmatting/haobot/internal/agent/sipnet"
)

var callMethods = []sip.RequestMethod{sip.INVITE, sip.ACK, sip.CANCEL, sip.BYE, sip.PRACK, sip.UPDATE}

// callMethod is the method m is, or answers, when it belongs to a call.
func callMethod(m sip.Message) (sip.RequestMethod, bool) {
	var method sip.RequestMethod
	if r, ok := m.(*sip.Request); ok {
		method = r.Method
	} else if s := m.CSeq(); s != nil {
		method = s.MethodName
	}
	return method, slices.Contains(callMethods, method)
}

// inCall traces the requests a handler takes and what it answers.
func (u *UA) inCall(h sipgo.RequestHandler) sipgo.RequestHandler {
	if u.cfg.Trace == nil {
		return h
	}
	return func(req *sip.Request, tx sip.ServerTransaction) {
		u.traceCall("←", req, req.Transport())
		if tx != nil {
			tx = tracedTx{tx, u, req.Transport()}
		}
		h(req, tx)
	}
}

// tracedTx traces the answers to a request, repeats included.
type tracedTx struct {
	sip.ServerTransaction
	u         *UA
	transport string
}

func (t tracedTx) Respond(res *sip.Response) error {
	t.u.traceCall("→", res, t.transport)
	err := t.ServerTransaction.Respond(res)
	if err != nil {
		t.u.trace("× " + strconv.Itoa(res.StatusCode) + " " + t.u.cfg.clean(err.Error()))
	}
	return err
}

func (u *UA) traceCall(way string, m sip.Message, transport string) {
	if u.cfg.Trace != nil {
		u.cfg.Trace(fmt.Sprintf("%s %s；%s，%d 字节", way, summarize(m, u.cfg.clean), transport, len(m.String())))
	}
}

// callSummary is what summarize adds for a message of a call.
func callSummary(m sip.Message, clean func(string) string) []string {
	var parts []string
	add := func(s string) { parts = append(parts, s) }
	method, ok := callMethod(m)
	if !ok {
		return nil
	}
	req, isReq := m.(*sip.Request)
	if !isReq {
		add("答 " + string(method))
	}
	if v := sipnet.Value(m, "RSeq"); v != "" {
		add("RSeq " + tail(v))
	}
	if f := strings.Fields(sipnet.Value(m, "RAck")); len(f) > 0 {
		add("RAck " + tail(f[0]))
	}
	if secs, refresher := sipnet.SessionExpires(m); secs > 0 {
		add("Session-Expires " + strconv.Itoa(secs) + " " + clean(refresher))
	}
	if v := sipnet.Value(m, "P-Early-Media"); v != "" {
		add("P-Early-Media " + clean(v))
	}
	if v := sipnet.Value(m, "Alert-Info"); v != "" {
		add("Alert-Info " + clean(v))
	}
	for _, name := range []string{"Via", "Record-Route", "Route"} {
		if n := len(sipnet.Values(m, name)); n > 0 {
			add(name + " " + strconv.Itoa(n) + " 条")
		}
	}
	if isReq && req.Method == sip.INVITE {
		if names := headerNames(req.Headers(), clean); names != "" {
			add("另有头 " + names)
		}
	}
	if b := m.Body(); len(b) > 0 {
		if t := bodyType(m); t == "application/sdp" {
			add("SDP " + sdpSummary(b, clean))
		} else {
			desc := "正文 " + clean(t)
			if parts := multipartParts(m); len(parts) > 0 {
				desc += " (" + clean(strings.Join(parts, ", ")) + ")"
			}
			add(desc + " " + strconv.Itoa(len(b)) + " 字节")
			if sdp := sdpBody(m); len(sdp) > 0 {
				add("SDP " + sdpSummary(sdp, clean))
			}
		}
	}
	return parts
}

// tail is the last three digits of a number, enough to tell which response
// a PRACK acknowledges.
func tail(s string) string {
	if len(s) > 3 {
		s = "…" + s[len(s)-3:]
	}
	if strings.Trim(s, "…0123456789") != "" {
		return "?"
	}
	return s
}

// sdpSummary describes each media stream of a session description: what it
// is, its formats and the attributes that decide a call. Of the others only
// the names are given, and no address or port.
func sdpSummary(b []byte, clean func(string) string) string {
	const most = 1500 // bytes of it kept
	var streams, others []string
	addrs := map[string]bool{}
	cur := ""
	flush := func() {
		if cur != "" {
			streams = append(streams, cur)
		}
	}
	for _, line := range strings.FieldsFunc(string(b), func(r rune) bool { return r == '\r' || r == '\n' }) {
		key, v, _ := strings.Cut(line, "=")
		switch key {
		case "c":
			if f := strings.Fields(v); len(f) > 1 {
				addrs[clean(f[1])] = true
			}
		case "m":
			flush()
			f := strings.Fields(v)
			if len(f) < 3 {
				cur = "?"
				continue
			}
			cur = f[0] + " " + f[2] + " " + strings.Join(f[3:], ",")
			if f[1] == "0" {
				cur += " 端口 0"
			}
		case "b", "a":
			if cur == "" {
				continue // of the session
			}
			if key == "b" {
				cur += " " + v
				continue
			}
			name, rest, _ := strings.Cut(v, ":")
			switch name {
			case "rtpmap", "fmtp", "curr", "des", "conf", "ptime", "maxptime":
				cur += " | " + name + " " + rest
			case "sendrecv", "sendonly", "recvonly", "inactive":
				cur += " | " + name
			default:
				if !slices.Contains(others, name) {
					others = append(others, name)
				}
			}
		}
	}
	flush()
	var families []string
	for a := range addrs {
		families = append(families, a)
	}
	slices.Sort(families)
	out := strings.Join(families, "/") + " " + clean(strings.Join(streams, " || "))
	if len(others) > 0 {
		out += " | 另有 " + clean(strings.Join(others, "/"))
	}
	if len(out) > most {
		out = strings.ToValidUTF8(out[:most], "") + "…"
	}
	return out
}
