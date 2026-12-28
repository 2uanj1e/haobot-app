package sipnet

import (
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/emiago/sipgo/sip"
)

// NewRequest starts a request with the headers every request carries;
// Route adds the Via.
func NewRequest(method sip.RequestMethod, target, from, to sip.Uri, fromTag, toTag, callID string, cseq uint32) *sip.Request {
	req := sip.NewRequest(method, target)
	mf := sip.MaxForwardsHeader(70)
	req.AppendHeader(&mf)
	f := &sip.FromHeader{Address: from, Params: sip.NewParams()}
	f.Params.Add("tag", fromTag)
	req.AppendHeader(f)
	t := &sip.ToHeader{Address: to, Params: sip.NewParams()}
	if toTag != "" {
		t.Params.Add("tag", toTag)
	}
	req.AppendHeader(t)
	id := sip.CallIDHeader(callID)
	req.AppendHeader(&id)
	req.AppendHeader(&sip.CSeqHeader{SeqNo: cseq, MethodName: method})
	return req
}

// Dialog is one SIP dialog (RFC 3261 12) from our side. It does no
// locking of its own.
type Dialog struct {
	CallID    string
	LocalURI  sip.Uri
	LocalTag  string
	RemoteURI sip.Uri
	RemoteTag string
	LocalSeq  uint32
	Target    sip.Uri  // where requests in the dialog are addressed: the other side's Contact
	Routes    []string // route set, as Route header values
}

// Request builds the next request in the dialog.
func (d *Dialog) Request(method sip.RequestMethod) *sip.Request {
	d.LocalSeq++
	return d.RequestSeq(method, d.LocalSeq)
}

// RequestSeq builds a request with a given CSeq number, as the ACK of a
// 2xx takes the INVITE's.
func (d *Dialog) RequestSeq(method sip.RequestMethod, seq uint32) *sip.Request {
	req := NewRequest(method, d.Target, d.LocalURI, d.RemoteURI, d.LocalTag, d.RemoteTag, d.CallID, seq)
	for _, r := range d.Routes {
		req.AppendHeader(sip.NewHeader("Route", r))
	}
	return req
}

// Answered takes the other side of the dialog from a response to our
// INVITE that creates or confirms it (RFC 3261 12.1.2).
func (d *Dialog) Answered(res *sip.Response) {
	if to := res.To(); to != nil {
		if tag, ok := to.Params.Get("tag"); ok {
			d.RemoteTag = tag
		}
	}
	if c := res.Contact(); c != nil {
		d.Target = c.Address
	}
	rr := Values(res, "Record-Route")
	slices.Reverse(rr)
	d.Routes = rr
}

// Refreshed takes the other side's new address from a target refresh request
// of its own that we accept, such as a re-INVITE, or from the 2xx to one of
// ours. The route set stays as the dialog began with it, whatever the message
// carries (RFC 3261 12.2).
func (d *Dialog) Refreshed(m interface{ Contact() *sip.ContactHeader }) {
	if c := m.Contact(); c != nil {
		d.Target = c.Address
	}
}

// UASDialog is the dialog an INVITE to us starts (RFC 3261 12.1.1).
func UASDialog(req *sip.Request, localTag string) Dialog {
	d := Dialog{LocalTag: localTag, Routes: Values(req, "Record-Route")}
	if id := req.CallID(); id != nil {
		d.CallID = id.Value()
	}
	if f := req.From(); f != nil {
		d.RemoteURI = f.Address
		d.RemoteTag, _ = f.Params.Get("tag")
	}
	if t := req.To(); t != nil {
		d.LocalURI = t.Address
	}
	if c := req.Contact(); c != nil {
		d.Target = c.Address
	} else {
		d.Target = d.RemoteURI
	}
	return d
}

// HasOption reports whether an option-tag header, such as Require or
// Supported, lists token.
func HasOption(m sip.Message, name, token string) bool {
	tags := Values(m, name)
	if name == "Supported" {
		tags = append(tags, Values(m, "k")...) // its short form
	}
	return slices.ContainsFunc(tags, func(t string) bool { return strings.EqualFold(t, token) })
}

// Uses reports whether m's sender uses the extension of an option tag: it
// requires or supports it.
func Uses(m sip.Message, token string) bool {
	return HasOption(m, "Require", token) || HasOption(m, "Supported", token)
}

// Require adds an option tag to res's one Require header.
func Require(res *sip.Response, token string) {
	tags := Values(res, "Require")
	for res.RemoveHeader("Require") {
	}
	res.AppendHeader(sip.NewHeader("Require", strings.Join(append(tags, token), ", ")))
}

// SessionExpires reads Session-Expires (RFC 4028), long or compact: the
// interval in seconds, 0 if none, and the refresher, "uac", "uas" or "".
func SessionExpires(m sip.Message) (int, string) {
	v := Value(m, "Session-Expires")
	if v == "" {
		v = Value(m, "x")
	}
	n, params, _ := strings.Cut(v, ";")
	secs, ok := Uint(n, 31) // far more would overflow a time.Duration
	if !ok || secs == 0 {
		return 0, ""
	}
	refresher, _ := HeaderParams(params).Get("refresher")
	return int(secs), strings.ToLower(refresher)
}

// RSeq is the RSeq of a reliable provisional response (RFC 3262).
func RSeq(res *sip.Response) (uint32, bool) {
	if res.StatusCode <= 100 || res.StatusCode >= 200 || !HasOption(res, "Require", "100rel") {
		return 0, false
	}
	n, ok := Uint(Value(res, "RSeq"), 32)
	return uint32(n), ok && n > 0
}

// Reliable sends the provisional responses of one INVITE reliably (RFC
// 3262).
type Reliable struct {
	mu    sync.Mutex
	seq   uint32
	waits map[uint32]chan struct{} // not yet acknowledged, given up or not
}

// Send sends res with Require: 100rel and the next RSeq, again at T1,
// 2T1, … at most T2 apart until its PRACK comes, and reports whether it
// came within 64*T1 and before stop.
func (r *Reliable) Send(tx sip.ServerTransaction, res *sip.Response, stop <-chan struct{}) bool {
	return r.Start(tx, res)(stop)
}

// Start sends res as Send does, once, and returns the rest of Send. The
// final response may go in between; a PRACK that comes after it still
// matches (RFC 3262 3).
func (r *Reliable) Start(tx sip.ServerTransaction, res *sip.Response) (wait func(stop <-chan struct{}) bool) {
	r.mu.Lock()
	if r.seq == 0 {
		r.seq = 1 + uint32(time.Now().UnixNano()%(1<<30)) // any start below 2**31
	} else {
		r.seq++
	}
	n, acked := r.seq, make(chan struct{})
	if r.waits == nil {
		r.waits = map[uint32]chan struct{}{}
	}
	r.waits[n] = acked
	r.mu.Unlock()

	Require(res, "100rel")
	res.AppendHeader(sip.NewHeader("RSeq", strconv.FormatUint(uint64(n), 10)))
	if err := tx.Respond(res); err != nil {
		return func(<-chan struct{}) bool { return false }
	}
	return func(stop <-chan struct{}) bool {
		interval := sip.T1
		retry := time.NewTimer(interval)
		defer retry.Stop()
		deadline := time.NewTimer(64 * sip.T1)
		defer deadline.Stop()
		for {
			select {
			case <-acked:
				return true
			case <-retry.C:
				if err := tx.Respond(res); err != nil {
					return false
				}
				interval = min(2*interval, sip.T2)
				retry.Reset(interval)
			case <-deadline.C:
				return false
			case <-stop:
				return false
			case <-tx.Done():
				return false
			}
		}
	}
}

// PRACK takes a PRACK's RAck and reports whether it acknowledges a
// response Send or Start sent. Send goes on once release is called, after
// the PRACK was answered, so that what follows does not overtake its 200.
func (r *Reliable) PRACK(req *sip.Request) (release func(), ok bool) {
	f := strings.Fields(Value(req, "RAck"))
	if len(f) == 0 {
		return nil, false
	}
	n, ok := Uint(f[0], 32)
	if !ok {
		return nil, false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	acked, ok := r.waits[uint32(n)]
	delete(r.waits, uint32(n))
	return func() { close(acked) }, ok
}
