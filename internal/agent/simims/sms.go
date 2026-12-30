package simims

// SMS over IP (TS 24.341), with the core as the IP-SM-GW.

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/emiago/sipgo/sip"
	"github.com/warthog618/sms/encoding/pdumode"

	"github.com/f0rmatting/haobot/internal/agent/sipnet"
)

const smsType = "application/vnd.3gpp.sms"

// transfer is a MESSAGE the UE got, until its report is in.
type transfer struct {
	gateway string      // who the report must go to
	report  chan []byte // the body of the UE's MESSAGE
}

// TakesSMS reports whether the number's UE is registered and said that it
// takes SMS over IP (TS 24.341 5.3.2.2).
func (c *Core) TakesSMS(number string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	s := c.byNumber(number)
	if s == nil || !s.registered || s.last == nil || s.last.Contact() == nil {
		return false
	}
	_, ok := s.last.Contact().Params.Get("+g.3gpp.smsip")
	return ok
}

// DeliverSMS sends the number's UE one TPDU from the service centre sc, given
// as its type of number and BCD digits (TS 24.011 8.2.5.1), and returns the
// cause of the RP-ERROR the UE reports, or 0 for an RP-ACK.
func (c *Core) DeliverSMS(number string, sc, tpdu []byte) (cause int, err error) {
	c.mu.Lock()
	c.smsRef++
	ref := c.smsRef
	c.mu.Unlock()
	rp := append([]byte{1, ref, byte(len(sc))}, sc...)
	rp = append(rp, 0, byte(len(tpdu)))
	rp = append(rp, tpdu...)
	ctx, cancel := timeout()
	defer cancel()
	status, report, err := c.SendMessage(ctx, number, smsType, rp)
	switch {
	case err != nil:
		return 0, err
	case status >= 300:
		return 0, fmt.Errorf("手机没收短信：%d", status)
	case len(report) < 2 || report[1] != ref:
		return 0, fmt.Errorf("短信回执对不上：%x", report)
	case report[0] == 2:
		return 0, nil
	case report[0] == 4 && len(report) >= 4:
		return int(report[3] & 0x7f), nil
	}
	return 0, fmt.Errorf("看不懂短信回执：%x", report)
}

// SendMessage sends the number's UE a MESSAGE with any body. It returns the
// UE's status code and, when that is a success, the body of the MESSAGE the
// UE sends in reply; ctx ends the wait for it.
func (c *Core) SendMessage(ctx context.Context, number, contentType string, body []byte) (status int, report []byte, err error) {
	c.mu.Lock()
	s := c.byNumber(number)
	if s == nil || !s.registered {
		c.mu.Unlock()
		return 0, nil, ErrNotRegistered
	}
	callID := sip.GenerateTagN(24)
	req, gateway, err := c.messageTo(s, callID, contentType, body)
	if err != nil {
		c.mu.Unlock()
		return 0, nil, err
	}
	t := &transfer{gateway: gateway, report: make(chan []byte, 1)}
	if s.transfers == nil {
		s.transfers = map[string]*transfer{}
	}
	s.transfers[callID] = t
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		delete(s.transfers, callID)
		c.mu.Unlock()
	}()

	res, err := c.sendToUE(ctx, s, req)
	if err != nil {
		return 0, nil, err
	}
	if !res.IsSuccess() {
		return res.StatusCode, nil, nil
	}
	select {
	case report = <-t.report:
		return res.StatusCode, report, nil
	case <-ctx.Done():
		return res.StatusCode, nil, ctx.Err()
	}
}

// messageTo is a MESSAGE to s's UE, and the gateway it says it is from; c.mu
// is held.
func (c *Core) messageTo(s *subscriber, callID, contentType string, body []byte) (*sip.Request, string, error) {
	var target, callee, gateway, from sip.Uri
	err := errors.Join(
		sip.ParseUri(s.contact, &target),
		sip.ParseUri("sip:+86"+s.number+"@"+s.domain, &callee),
		sip.ParseUri("sip:ipsmgw."+s.domain, &gateway),
		sip.ParseUri("sip:relay."+s.domain, &from), // no one to answer
	)
	if err != nil {
		return nil, "", err
	}
	if c.cfg.NoAsserted {
		from = gateway
	}
	req := sipnet.NewRequest(sip.MESSAGE, target, from, callee, sip.GenerateTagN(16), "", callID, 1)
	if !c.cfg.NoAsserted {
		req.AppendHeader(sip.NewHeader("P-Asserted-Identity", "<tel:+8610086>, <"+gateway.String()+">"))
	}
	req.AppendHeader(sip.NewHeader("P-Called-Party-ID", "<"+callee.String()+">"))
	req.AppendHeader(sip.NewHeader("Request-Disposition", "no-fork"))
	req.AppendHeader(sip.NewHeader("Accept-Contact", "*;+g.3gpp.smsip;require;explicit"))
	ct := sip.ContentTypeHeader(contentType)
	req.AppendHeader(&ct)
	req.SetBody(body)
	return req, gateway.String(), nil
}

// Submission is a short message a UE sent (TS 24.341 5.3.1.2).
type Submission struct {
	URI    string // whom the MESSAGE is to
	Centre string // the number of the service centre in the RP-DATA, + for an international one
	Ref    byte   // the RP message reference
	TPDU   []byte
}

// Outcome is what becomes of a Submission. The zero one is taken, and
// reported as sent.
type Outcome struct {
	Status   int           // refuses the MESSAGE with this code
	Cause    byte          // of the RP-ERROR that comes in place of an RP-ACK
	Early    bool          // the report comes before the answer to the MESSAGE
	Silent   bool          // no report comes
	Unlinked bool          // the report does not say which MESSAGE it is about
	After    time.Duration // the report takes this long, or with Early the answer after it
}

// OnSubmit has f decide about the short messages UEs send from now on.
func (c *Core) OnSubmit(f func(number string, s Submission) Outcome) {
	c.mu.Lock()
	c.onSubmit = f
	c.mu.Unlock()
}

// submission reads an RP-DATA from a UE (TS 24.011 7.3.1.2).
func submission(req *sip.Request) (Submission, error) {
	rp := req.Body()
	if len(rp) < 4 || rp[0] != 0 || rp[2] != 0 || len(rp) < 5+int(rp[3]) {
		return Submission{}, fmt.Errorf("看不懂手机发的短信：%x", rp)
	}
	sub := Submission{URI: req.Recipient.String(), Ref: rp[1]}
	var sc pdumode.SMSCAddress
	n, err := sc.UnmarshalBinary(rp[3:])
	if err != nil {
		return sub, err
	}
	sub.Centre = sc.Number()
	rest := rp[3+n:]
	if len(rest) < 3 || int(rest[0]) != len(rest)-1 {
		return sub, fmt.Errorf("手机发的短信长度不对：%x", rp)
	}
	sub.TPDU = rest[1:]
	return sub, nil
}

// submit takes a short message from s's UE as the IP-SM-GW does: it answers
// the MESSAGE, and reports in one of its own what the service centre said.
func (c *Core) submit(s *subscriber, req *sip.Request, tx sip.ServerTransaction, decide func(string, Submission) Outcome) {
	sub, err := submission(req)
	if err != nil {
		c.log.Warn("submission", "error", err)
		c.respond(req, tx, 400, "Bad Request")
		return
	}
	if dialed(req.Recipient) != sub.Centre || req.To().Address.String() != sub.URI {
		c.respond(req, tx, 404, "Not Found")
		return
	}
	var out Outcome
	if decide != nil {
		out = decide(s.number, sub)
	}
	if out.Status != 0 {
		c.respond(req, tx, out.Status, "No SMS")
		return
	}
	if out.Cause == 0 && c.cfg.Submitted != nil {
		c.cfg.Submitted(s.number, sub.TPDU)
	}
	if !out.Early {
		c.respond(req, tx, 202, "Accepted")
	}
	if !out.Early {
		time.Sleep(out.After)
	}
	if !out.Silent {
		if err := c.reportSubmission(s, req.CallID().Value(), sub.Ref, out); err != nil {
			c.log.Warn("submit report", "error", err)
		}
	}
	if out.Early {
		time.Sleep(out.After)
		c.respond(req, tx, 202, "Accepted")
	}
}

// reportSubmission sends the UE an RP-ACK or RP-ERROR with an
// SMS-SUBMIT-REPORT (TS 23.040 9.2.2.2a).
func (c *Core) reportSubmission(s *subscriber, about string, ref byte, out Outcome) error {
	scts := []byte{0x62, 0x21, 0x32, 0x71, 0x22, 0x70, 0x23}
	rp := append([]byte{3, ref, 0x41, 9, 1, 0}, scts...)
	if out.Cause != 0 {
		rp = append([]byte{5, ref, 1, out.Cause, 0x41, 10, 1, 0xc0, 0}, scts...) // 0xc0: SC busy
	}
	c.mu.Lock()
	req, _, err := c.messageTo(s, sip.GenerateTagN(24), smsType, rp)
	c.mu.Unlock()
	if err != nil {
		return err
	}
	if !out.Unlinked {
		req.AppendHeader(sip.NewHeader("In-Reply-To", about))
	}
	ctx, cancel := timeout()
	defer cancel()
	res, err := c.sendToUE(ctx, s, req)
	if err == nil && res.StatusCode != 200 {
		err = fmt.Errorf("手机没收回执：%d", res.StatusCode)
	}
	return err
}

// onMessage takes a UE's report on a short message (TS 24.341 5.3.3.4.1), or
// a short message it sends.
func (c *Core) onMessage(req *sip.Request, tx sip.ServerTransaction) {
	from := req.From()
	if from == nil || req.To() == nil {
		c.respond(req, tx, 400, "Bad Request")
		return
	}
	c.mu.Lock()
	s := c.byNumber(strings.TrimPrefix(from.Address.User, "+86"))
	if s == nil {
		c.mu.Unlock()
		c.respond(req, tx, 404, "Not Found")
		return
	}
	how := "plain"
	if protected(tx) {
		how = "esp"
	}
	s.requests = append(s.requests, "MESSAGE "+how)
	t := s.transfers[sipnet.Value(req, "In-Reply-To")]
	sends, decide := len(req.Body()) > 0 && req.Body()[0]&7 == 0, c.onSubmit
	status, reason := 202, "Accepted"
	switch {
	case how != "esp" || !s.registered:
		status, reason = 403, "Forbidden"
	case !agreed(req, s):
		status, reason = 494, "Security Agreement Required"
	case !c.routed(req, s):
		status, reason = 400, "Bad Route"
	case req.ContentType() == nil || req.ContentType().Value() != smsType:
		status, reason = 415, "Unsupported Media Type"
	case sends:
		c.mu.Unlock()
		c.submit(s, req, tx, decide)
		return
	case t == nil:
		status, reason = 488, "Not Acceptable Here"
	case req.Recipient.String() != t.gateway || req.To().Address.String() != t.gateway:
		status, reason = 404, "Not Found"
	}
	c.mu.Unlock()
	c.respond(req, tx, status, reason)
	if status == 202 {
		select {
		case t.report <- req.Body():
		default:
		}
	}
}
