package ims

// SMS over IP (TS 24.341): a short message is an RP-DATA (TS 24.011) in a SIP
// MESSAGE, and who got it reports what became of it in a MESSAGE of its own.

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/emiago/sipgo/sip"
	"github.com/warthog618/sms/encoding/pdumode"
	"github.com/warthog618/sms/encoding/tpdu"

	"github.com/f0rmatting/haobot/internal/agent/sipnet"
)

// smsType is the type of both bodies.
const smsType = "application/vnd.3gpp.sms"

// RP message types (TS 24.011 8.2.2), and the causes of an RP-ERROR we give
// (8.2.5.4).
const (
	rpDataUp    = 0
	rpDataDown  = 1
	rpAckUp     = 2
	rpAckDown   = 3
	rpErrorUp   = 4
	rpErrorDown = 5

	causeMandatory = 96  // invalid mandatory information
	causeType      = 97  // message type non-existent or not implemented
	causeProtocol  = 111 // protocol error, unspecified
)

// reportWait is how long a report waits for the registration it is to go
// out on: the messages the network held back come as soon as it has us
// registered, and one can overtake its 200 to our REGISTER.
var reportWait = 10 * time.Second

// handleMessage takes a short message and reports on it. ctx is Run's: a
// message that comes as the UA stops is still taken.
func (u *UA) handleMessage(ctx context.Context, req *sip.Request, tx sip.ServerTransaction) {
	u.trace("← " + summarize(req, u.cfg.clean))
	if bodyType(req) != smsType {
		res := sip.NewResponseFromRequest(req, 415, "Unsupported Media Type", nil)
		header(res, "Accept", smsType)
		tx.Respond(res)
		return
	}
	tx.Respond(sip.NewResponseFromRequest(req, 200, "OK", nil))
	if rp := req.Body(); len(rp) >= 2 && (rp[0]&7 == rpAckDown || rp[0]&7 == rpErrorDown) {
		u.takeReport(sipnet.Value(req, "In-Reply-To"), rp)
		return
	}
	ctx, done := outlast(ctx)
	defer done()
	report := u.takeSMS(ctx, req.Body())
	if report == nil {
		return
	}
	if err := u.reportSMS(ctx, req, report); err != nil {
		u.log.Warn("短信回执没送到，网络会再发一次这条短信", "err", err)
	}
}

// takeSMS hands the short message in an RP message to Config.SMS and returns
// the RP message to report with, or nil when there is nothing to report on.
func (u *UA) takeSMS(ctx context.Context, rp []byte) []byte {
	if len(rp) < 2 { // to be ignored (TS 24.011 9.3.1)
		u.log.Warn("收到的短信只有几个字节，没法回执", "bytes", len(rp))
		return nil
	}
	pdu, cause := smsPDU(rp)
	if cause != 0 {
		u.log.Warn("收到的短信格式不对，退回给网络", "cause", cause)
	} else if err := u.cfg.SMS(ctx, pdu); err != nil {
		// An error in the phone is a temporary one: the service centre
		// tries again (TS 23.040 3.3). Not cause 22, memory exceeded, which
		// has the network hold every message until the phone reports room.
		u.log.Warn("短信没存下，请网络稍后再发", "err", err)
		cause = causeProtocol
	}
	if cause != 0 {
		return []byte{rpErrorUp, rp[1], 1, cause}
	}
	// With an SMS-DELIVER-REPORT that has nothing to add (TS 23.040 9.2.2.1a).
	return []byte{rpAckUp, rp[1], 0x41, 2, 0, 0}
}

// smsPDU takes the short message out of an RP-DATA (TS 24.011 7.3.1.1), in
// the form a module gives one in: the service centre's address and the TPDU,
// in hex. When it cannot, cause is why.
func smsPDU(rp []byte) (pdu string, cause byte) {
	if rp[0]&7 != rpDataDown {
		return "", causeType
	}
	// The originator's address, the destination's and the TPDU, each after
	// its length.
	var parts [3][]byte
	rest := rp[2:]
	for i := range parts {
		if len(rest) == 0 || len(rest) < 1+int(rest[0]) {
			return "", causeMandatory
		}
		n := 1 + int(rest[0])
		parts[i], rest = rest[:n], rest[n:]
	}
	if len(parts[2]) == 1 {
		return "", causeMandatory
	}
	return strings.ToUpper(hex.EncodeToString(slices.Concat(parts[0], parts[2][1:]))), 0
}

// reportSMS sends an RP message about the short message in got back to the
// gateway it came from (TS 24.341 5.3.2.4).
func (u *UA) reportSMS(ctx context.Context, got *sip.Request, rp []byte) error {
	gateway, ok := smsGateway(got)
	if !ok {
		return errors.New("短信没说是哪个网关发的")
	}
	u.mu.Lock()
	for deadline := time.Now().Add(reportWait); u.reg != nil && u.reg.since.IsZero() && time.Now().Before(deadline); u.mu.Lock() {
		u.mu.Unlock()
		if !pause(ctx, 20*time.Millisecond) {
			return ErrNotRegistered
		}
	}
	r := u.reg
	if r == nil || r.since.IsZero() {
		u.mu.Unlock()
		return ErrNotRegistered
	}
	req, ports, to := u.newSMS(r, gateway, rp)
	u.mu.Unlock()
	if id := got.CallID(); id != nil {
		header(req, "In-Reply-To", id.Value())
	}
	res, err := u.transact(ctx, req, ports, to)
	if err != nil {
		return err
	}
	if !res.IsSuccess() {
		return rejected(res)
	}
	return nil
}

// newSMS is a MESSAGE to to with the RP message rp, and the way it goes;
// u.mu is held.
func (u *UA) newSMS(r *registration, to sip.Uri, rp []byte) (*sip.Request, sipnet.Ports, netip.AddrPort) {
	me := u.self(r)
	req := sipnet.NewRequest(sip.MESSAGE, to, me, to, sip.GenerateTagN(16), "", randomHex(12), 1)
	for _, rt := range r.preloaded() {
		header(req, "Route", rt)
	}
	header(req, "P-Preferred-Identity", "<"+me.String()+">")
	u.toNetwork(req, r)
	ct := sip.ContentTypeHeader(smsType)
	req.AppendHeader(&ct)
	req.SetBody(rp)
	return req, r.sec.ports(), netip.AddrPortFrom(r.pcscf, r.sec.server.portS)
}

// submitWait is how long the network may take to report on a short message
// of ours once it has taken the MESSAGE: the longest TR1M (TS 24.011 10).
var submitWait = 45 * time.Second

// errNoReport is when the network has a short message and nothing more came.
var errNoReport = errors.New("网络收下了短信，但一直没说发出去没有，对方可能已经收到")

// submission is a short message of ours the network has yet to report on.
type submission struct {
	ref    byte        // its RP message reference
	report chan []byte // gets the RP-ACK or RP-ERROR
}

// SendSMS sends one short message, or one part of a long one, given as its
// SMS-SUBMIT TPDU, through the service centre with this number (TS 24.341
// 5.3.1.2). It returns nil once the network reports that the service centre
// has it, which can take a while. It needs Config.SMS: only a UE that takes
// SMS gets reports.
func (u *UA) SendSMS(ctx context.Context, centre string, submit []byte) error {
	if u.cfg.SMS == nil {
		return errors.New("主机没有登记短信功能")
	}
	uris, sc, err := centreAddresses(centre, u.domain)
	if err != nil {
		return err
	}
	if len(submit) < 2 || len(submit) > 255 {
		return errors.New("短信的长度不对")
	}
	var refused error
	for _, uri := range uris {
		err := u.submitSMS(ctx, uri, sc, submit)
		var no refusal
		switch {
		case errors.As(err, &no) && refused == nil:
			refused = fmt.Errorf("网络没收这条短信：%w", err)
		case errors.As(err, &no):
			return fmt.Errorf("%w（换一种地址写法：%w）", refused, err)
		case refused != nil && errors.Is(err, ErrNotRegistered):
			return refused // it says more
		default:
			return err
		}
		if no.code < 400 || no.code >= 500 || no.code == 408 {
			break
		}
		// Which way of writing the address it wants, the network does not
		// say; nothing was sent, so the other can be tried.
	}
	return refused
}

// centreAddresses is the service centre with this number as the Request-URIs
// that can stand for it, a tel: and a sip: one (TS 24.341 5.3.1.2), and as
// the address in an RP message, after its length (TS 24.011 8.2.5.2).
func centreAddresses(number, domain string) ([]sip.Uri, []byte, error) {
	bad := errors.New("SIM 卡里的短信中心号码格式不对") // without quoting it
	digits, international := strings.CutPrefix(number, "+")
	if len(digits) < 3 || len(digits) > 20 || strings.Trim(digits, "0123456789") != "" {
		return nil, nil, bad
	}
	sc := pdumode.SMSCAddress{Address: tpdu.NewAddress(tpdu.FromNumber(number))}
	if !international {
		sc.SetTypeOfNumber(tpdu.TonUnknown)
	}
	address, err := sc.MarshalBinary()
	if err != nil {
		return nil, nil, bad
	}
	tel, err := dialURI(number, domain)
	if err != nil {
		return nil, nil, bad
	}
	uris := []sip.Uri{tel}
	var phone sip.Uri
	if international && sip.ParseUri("sip:"+number+"@"+domain+";user=phone", &phone) == nil {
		uris = append(uris, phone)
	}
	return uris, address, nil
}

// submitSMS sends one short message to centre and waits for the report. The
// error is a refusal when the network did not take the MESSAGE.
func (u *UA) submitSMS(ctx context.Context, centre sip.Uri, sc, submit []byte) error {
	u.mu.Lock()
	r := u.reg
	if r == nil || r.sec == nil || !u.state.Registered {
		u.mu.Unlock()
		return ErrNotRegistered
	}
	u.smsRef++
	s := &submission{ref: u.smsRef, report: make(chan []byte, 1)}
	rp := slices.Concat([]byte{rpDataUp, s.ref, 0}, sc, []byte{byte(len(submit))}, submit)
	rp[len(rp)-len(submit)+1] = s.ref // TP-MR: a new one for each (TS 23.040 9.2.3.6)
	req, ports, to := u.newSMS(r, centre, rp)
	id := req.CallID().Value()
	if u.submissions == nil {
		u.submissions = map[string]*submission{}
	}
	u.submissions[id] = s
	u.mu.Unlock()
	defer func() {
		u.mu.Lock()
		delete(u.submissions, id)
		u.mu.Unlock()
	}()

	// After a report that overtook the answer the exchange goes on, so that
	// the trace has the answer too. It lasts 64*T1 at most.
	exchange, cancel := context.WithCancel(context.WithoutCancel(ctx))
	type answer struct {
		res *sip.Response
		err error
	}
	answered := make(chan answer, 1)
	go func() {
		defer cancel()
		res, err := u.transact(exchange, req, ports, to)
		answered <- answer{res, err}
	}()
	taken := false // the network answered that it has the message
	var late <-chan time.Time
	for {
		select {
		case rp := <-s.report: // it can overtake the answer
			return submitResult(rp)
		case a := <-answered:
			var unsent notSent
			switch { // the trace has the errors themselves
			case errors.As(a.err, &unsent):
				return errors.New("连不上运营商的 IMS，短信没发出去")
			case a.err != nil:
				return errors.New("网络没有回应，短信可能没发出去")
			case !a.res.IsSuccess():
				return rejected(a.res)
			}
			taken, late = true, time.After(submitWait)
		case <-late:
			return errNoReport
		case <-ctx.Done():
			cancel()
			if taken {
				return errNoReport
			}
			return errors.New("网络一直没有回应，短信可能没发出去")
		case <-u.done:
			cancel()
			if taken {
				return errors.New("网络收下了短信，但主机线路断开了，不知道发出去没有，对方可能已经收到")
			}
			return errors.New("主机线路断开了，短信可能没发出去")
		}
	}
}

// takeReport hands a report to the SendSMS that waits for it: the one whose
// MESSAGE it names, else, as gateways on the way may change Call-IDs or leave
// this out, the one with its message reference.
func (u *UA) takeReport(about string, rp []byte) {
	u.mu.Lock()
	s := u.submissions[strings.TrimSpace(about)]
	for _, other := range u.submissions {
		if s == nil && other.ref == rp[1] {
			s = other
		}
	}
	u.mu.Unlock()
	if s == nil {
		u.log.Warn("网络给了短信回执，但没有短信在等它")
		return
	}
	select {
	case s.report <- rp:
	default: // the network sent it again
	}
}

// submitResult reads the network's report on a short message of ours: nil
// for an RP-ACK, else why it was not sent.
func submitResult(rp []byte) error {
	if rp[0]&7 == rpAckDown {
		return nil
	}
	if len(rp) < 4 || rp[2] == 0 {
		return errors.New("网络没发出这条短信，也没说原因")
	}
	cause := rp[3] & 0x7f
	why, detail := submitCauses[cause], fmt.Sprintf("原因 %d", cause)
	// An SMS-SUBMIT-REPORT can come along, with the service centre's own
	// cause (TS 23.040 9.2.3.22).
	if rest := rp[min(len(rp), 3+int(rp[2])):]; len(rest) >= 4 && rest[0]&0x7f == 0x41 && rest[2]&3 == 1 {
		detail += fmt.Sprintf("，短信中心 0x%02X", rest[3])
	}
	if why == "" {
		return fmt.Errorf("网络没发出这条短信（%s）", detail)
	}
	return fmt.Errorf("网络没发出这条短信：%s（%s）", why, detail)
}

// submitCauses says what the causes in an RP-ERROR to a short message of
// ours mean (TS 24.011 table 8.4 and annex E.2).
var submitCauses = map[byte]string{
	1:  "号码是空号",
	8:  "运营商不让这张卡发短信",
	10: "这张卡被限制发短信",
	21: "短信被拒绝",
	27: "暂时联系不上对方的号码",
	28: "运营商不认识这张卡",
	29: "网络不提供这项功能",
	30: "运营商查不到这张卡",
	38: "运营商的网络出了故障",
	41: "运营商暂时出错，请稍后再发",
	42: "运营商的网络拥挤，请稍后再发",
	47: "运营商暂时腾不出资源，请稍后再发",
	50: "这张卡没有开通短信",
}

// smsGateway is who sent a short message: the SIP URI the network vouches
// for, else any URI it does, else the sender in From.
func smsGateway(req *sip.Request) (sip.Uri, bool) {
	var found []sip.Uri
	for _, v := range sipnet.Values(req, "P-Asserted-Identity") {
		if na, err := sipnet.ParseNameAddr(v); err == nil {
			found = append(found, na.URI)
		}
	}
	if i := slices.IndexFunc(found, func(uri sip.Uri) bool { return strings.HasPrefix(strings.ToLower(uri.Scheme), "sip") }); i >= 0 {
		return found[i], true
	}
	if len(found) > 0 {
		return found[0], true
	}
	if f := req.From(); f != nil {
		return f.Address, true
	}
	return sip.Uri{}, false
}

// bodyType is the media type of m's body, in lower case and without
// parameters.
func bodyType(m sip.Message) string {
	t, _, _ := strings.Cut(sipnet.Value(m, "Content-Type"), ";")
	return strings.ToLower(strings.TrimSpace(t))
}

// rpSummary names an RP message for the log.
func rpSummary(rp []byte) string {
	if len(rp) < 2 {
		return "不完整"
	}
	switch t := rp[0] & 7; t {
	case rpDataUp, rpDataDown:
		return "RP-DATA"
	case rpAckUp, rpAckDown:
		return "RP-ACK"
	case rpErrorUp, rpErrorDown:
		if len(rp) >= 4 {
			return "RP-ERROR 原因 " + strconv.Itoa(int(rp[3]&0x7f))
		}
		return "RP-ERROR"
	default:
		return "RP 类型 " + strconv.Itoa(int(t))
	}
}
