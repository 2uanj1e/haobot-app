// Package qmitest plays a module's QMI port: the CTL, WDA and WDS messages
// qmi.StartData sends, the UIM ones of qmi.ReadISIM, and the raw-IP data path. Tests and the simulated
// module use it.
package qmitest

import (
	"context"
	"encoding/binary"
	"errors"
	"net/netip"
	"slices"
	"sync"

	"github.com/damonto/wwan-go/qcom"
	"github.com/damonto/wwan-go/qcom/tlv"

	"github.com/f0rmatting/haobot/internal/agent/qmi"
)

// Settings is what the port reports for a running connection.
type Settings struct {
	Addr    netip.Prefix
	Gateway netip.Addr
	MTU     int
	// PCSCF is reported only when the host asks for P-CSCF addresses, as
	// a module does: IPv4 ones in TLV 0x23, IPv6 ones in TLV 0x2E.
	PCSCF []netip.Addr
}

// Refused makes Start Network fail with QMI "call failed" and this call
// end reason.
type Refused struct{ Reason uint16 }

func (r *Refused) Error() string { return "call refused" }

// StartFunc decides a Start Network request for apn. Returning *Refused
// fails the call with its end reason; any other error fails it with an
// internal error.
type StartFunc func(apn string) (Settings, error)

// Request is one message the host sent.
type Request struct {
	Service, Client uint8
	ID              uint16
	TLVs            tlv.TLVs
}

// TLV returns the value of TLV typ.
func (r Request) TLV(typ uint8) ([]byte, bool) { return tlv.Value(r.TLVs, typ) }

const (
	svcCTL = 0x00
	svcWDS = 0x01
	svcWDA = 0x1A

	errInternal     = 0x0003
	errOutOfCall    = 0x000F
	errCallFailed   = 0x000E
	errNoEffect     = 0x001A
	errInvalidArg   = 0x0030
	errInvalidQMI   = 0x0047
	errInvalidCID   = 0x0022
	errInvalidSvc   = 0x0004
	linkLayerRawIP  = 2
	statusConnected = 2
	statusDown      = 1
)

// Port is a simulated QMI port. Its zero value is not usable; use NewPort.
type Port struct {
	start StartFunc

	ctl     chan []byte
	packets chan []byte
	closed  chan struct{}
	once    sync.Once

	mu        sync.Mutex
	clients   map[[2]uint8]bool
	nextCID   map[uint8]uint8
	seen      []Request
	uplink    func([]byte)
	calls     uint32
	handle    uint32
	callCID   uint8
	connected bool
	settings  Settings
	silentEnd bool // Stop Network gets no answer
	card      *Card
}

var _ qmi.Link = (*Port)(nil)

// NewPort returns a port whose Start Network requests go to start.
func NewPort(start StartFunc) *Port {
	return &Port{
		start:   start,
		ctl:     make(chan []byte, 64),
		packets: make(chan []byte, 256),
		closed:  make(chan struct{}),
		clients: map[[2]uint8]bool{},
		nextCID: map[uint8]uint8{},
	}
}

// SetUplink sets where packets the host writes go while connected.
func (p *Port) SetUplink(fn func([]byte)) {
	p.mu.Lock()
	p.uplink = fn
	p.mu.Unlock()
}

// Deliver queues a packet for the host. It is dropped when the connection
// is down or the host is not reading.
func (p *Port) Deliver(pkt []byte) bool {
	p.mu.Lock()
	up := p.connected
	p.mu.Unlock()
	if !up {
		return false
	}
	select {
	case p.packets <- slices.Clone(pkt):
		return true
	default:
		return false
	}
}

// Connected reports whether a connection is up.
func (p *Port) Connected() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.connected
}

// Disconnect ends the connection the way a network detach does: the WDS
// client that started it gets a packet service status indication.
func (p *Port) Disconnect() {
	p.mu.Lock()
	if !p.connected {
		p.mu.Unlock()
		return
	}
	p.connected, p.handle = false, 0
	cid := p.callCID
	p.mu.Unlock()
	p.send(encode(svcWDS, cid, true, 0, 0x0022, tlv.TLVs{
		tlv.Bytes(0x01, []byte{statusDown, 0}),
		tlv.Uint(0x10, uint16(2)), // call end reason: unspecified
	}))
}

// Requests returns the messages the host has sent so far.
func (p *Port) Requests() []Request {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Clone(p.seen)
}

// StartProfile is the profile number (TLV 0x31) of the latest Start
// Network request, or 0 when it had none or there was none.
func (p *Port) StartProfile() uint8 {
	p.mu.Lock()
	defer p.mu.Unlock()
	for i := len(p.seen) - 1; i >= 0; i-- {
		r := p.seen[i]
		if r.Service == svcWDS && r.ID == 0x0020 {
			if v, ok := r.TLV(0x31); ok && len(v) == 1 {
				return v[0]
			}
			return 0
		}
	}
	return 0
}

// Find returns the first request for service svc with message id.
func (p *Port) Find(svc uint8, id uint16) (Request, bool) {
	for _, r := range p.Requests() {
		if r.Service == svc && r.ID == id {
			return r, true
		}
	}
	return Request{}, false
}

// OpenClients is the number of client ids handed out and not released.
func (p *Port) OpenClients() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.clients)
}

func (p *Port) WriteControl(frame []byte) error {
	select {
	case <-p.closed:
		return qmi.ErrClosed
	default:
	}
	req, txn, err := decode(frame)
	if err != nil {
		return err
	}
	p.mu.Lock()
	p.seen = append(p.seen, req)
	p.mu.Unlock()
	if frame := p.answer(req, txn); frame != nil {
		p.send(frame)
	}
	return nil
}

// IgnoreStop makes Stop Network go unanswered, like a module that hangs.
func (p *Port) IgnoreStop(on bool) {
	p.mu.Lock()
	p.silentEnd = on
	p.mu.Unlock()
}

func (p *Port) ReadControl(ctx context.Context) ([]byte, error) {
	select {
	case b := <-p.ctl:
		return b, nil
	case <-p.closed:
		return nil, qmi.ErrClosed
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (p *Port) ReadPacket(b []byte) (int, error) {
	select {
	case pkt := <-p.packets:
		return copy(b, pkt), nil
	case <-p.closed:
		return 0, qmi.ErrClosed
	}
}

func (p *Port) WritePacket(pkt []byte) error {
	select {
	case <-p.closed:
		return qmi.ErrClosed
	default:
	}
	p.mu.Lock()
	up, fn := p.connected, p.uplink
	p.mu.Unlock()
	if up && fn != nil {
		fn(slices.Clone(pkt))
	}
	return nil
}

// Close ends the connection and makes reads fail.
func (p *Port) Close() error {
	p.once.Do(func() {
		p.mu.Lock()
		p.connected = false
		p.mu.Unlock()
		close(p.closed)
	})
	return nil
}

func (p *Port) send(frame []byte) {
	select {
	case p.ctl <- frame:
	case <-p.closed:
	}
}

// answer handles one request, or returns nil to leave it unanswered; p.mu
// is not held.
func (p *Port) answer(r Request, txn uint16) []byte {
	reply := func(code uint16, tlvs ...tlv.TLV) []byte {
		return encode(r.Service, r.Client, false, txn, r.ID, append(tlv.TLVs{result(code)}, tlvs...))
	}
	p.mu.Lock()
	defer p.mu.Unlock()

	if r.Service != svcCTL && !p.clients[[2]uint8{r.Service, r.Client}] {
		return reply(errInvalidCID)
	}
	if r.Service == svcUIM {
		return p.answerUIM(r, reply)
	}
	switch [2]uint16{uint16(r.Service), r.ID} {
	case [2]uint16{svcCTL, 0x0022}: // get client id
		v, ok := r.TLV(0x01)
		if !ok || len(v) != 1 || (v[0] != svcWDS && v[0] != svcWDA && v[0] != 0x03 && (v[0] != svcUIM || p.card == nil)) {
			return reply(errInvalidSvc)
		}
		p.nextCID[v[0]]++
		cid := p.nextCID[v[0]]
		p.clients[[2]uint8{v[0], cid}] = true
		return reply(0, tlv.Bytes(0x01, []byte{v[0], cid}))
	case [2]uint16{svcCTL, 0x0023}: // release client id
		v, ok := r.TLV(0x01)
		if !ok || len(v) != 2 || !p.clients[[2]uint8{v[0], v[1]}] {
			return reply(errInvalidCID)
		}
		delete(p.clients, [2]uint8{v[0], v[1]})
		if v[0] == svcWDS && v[1] == p.callCID && p.connected {
			p.connected, p.handle = false, 0 // the module drops a call whose client goes away
		}
		return reply(0, tlv.Bytes(0x01, v))
	case [2]uint16{svcCTL, 0x0027}: // sync
		return reply(0)

	case [2]uint16{svcWDA, 0x0020}: // set data format
		if v, ok := r.TLV(0x11); ok && (len(v) != 4 || binary.LittleEndian.Uint32(v) != linkLayerRawIP) {
			return reply(errInvalidArg)
		}
		return reply(0, tlv.Uint(0x11, uint32(linkLayerRawIP)), tlv.Uint(0x12, uint32(0)), tlv.Uint(0x13, uint32(0)))
	case [2]uint16{svcWDA, 0x0021}: // get data format
		return reply(0, tlv.Uint(0x11, uint32(linkLayerRawIP)), tlv.Uint(0x12, uint32(0)), tlv.Uint(0x13, uint32(0)))

	case [2]uint16{svcWDS, 0x0003}, [2]uint16{svcWDS, 0x004D}: // indication register, set IP family
		return reply(0)
	case [2]uint16{svcWDS, 0x0020}: // start network
		if p.connected {
			return reply(errNoEffect, tlv.Uint(0x01, p.handle))
		}
		apn, _ := r.TLV(0x14)
		p.mu.Unlock()
		settings, err := p.start(string(apn))
		p.mu.Lock()
		var refused *Refused
		switch {
		case errors.As(err, &refused):
			return reply(errCallFailed, tlv.Uint(0x10, refused.Reason))
		case err != nil:
			return reply(errInternal)
		}
		p.calls++
		p.handle = p.calls | 0x8000_0000
		p.connected, p.callCID, p.settings = true, r.Client, settings
		return reply(0, tlv.Uint(0x01, p.handle))
	case [2]uint16{svcWDS, 0x0021}: // stop network
		if p.silentEnd {
			return nil
		}
		v, ok := r.TLV(0x01)
		if !ok || len(v) != 4 || !p.connected || binary.LittleEndian.Uint32(v) != p.handle {
			return reply(errNoEffect)
		}
		p.connected = false
		return reply(0)
	case [2]uint16{svcWDS, 0x0022}: // packet service status
		status := byte(statusDown)
		if p.connected && r.Client == p.callCID {
			status = statusConnected
		}
		return reply(0, tlv.Bytes(0x01, []byte{status}))
	case [2]uint16{svcWDS, 0x002D}: // runtime settings
		if !p.connected || r.Client != p.callCID {
			return reply(errOutOfCall)
		}
		s := p.settings
		addr := s.Addr.Addr().As16()
		tlvs := []tlv.TLV{tlv.Bytes(0x25, append(addr[:], byte(s.Addr.Bits()))), tlv.Bytes(0x2B, []byte{6})}
		if s.Gateway.IsValid() {
			gw := s.Gateway.As16()
			tlvs = append(tlvs, tlv.Bytes(0x26, append(gw[:], byte(s.Addr.Bits()))))
		}
		if s.MTU > 0 {
			tlvs = append(tlvs, tlv.Uint(0x29, uint32(s.MTU)))
		}
		if mask, ok := r.TLV(0x10); ok && len(mask) == 4 &&
			qcom.WDSRuntimeSettingsMask(binary.LittleEndian.Uint32(mask))&qcom.WDSRuntimeMaskPCSCFServer != 0 {
			tlvs = append(tlvs, pcscfTLVs(s.PCSCF)...)
		}
		return reply(0, tlvs...)
	}
	return reply(errInvalidQMI)
}

// pcscfTLVs encodes P-CSCF lists: a count, then the addresses, IPv4 ones
// as little-endian words.
func pcscfTLVs(addrs []netip.Addr) []tlv.TLV {
	v4, v6 := []byte{0}, []byte{0}
	for _, a := range addrs {
		if a.Is4() {
			b := a.As4()
			v4 = append(v4, b[3], b[2], b[1], b[0])
			v4[0]++
		} else {
			b := a.As16()
			v6 = append(v6, b[:]...)
			v6[0]++
		}
	}
	var out []tlv.TLV
	if v4[0] > 0 {
		out = append(out, tlv.Bytes(0x23, v4))
	}
	if v6[0] > 0 {
		out = append(out, tlv.Bytes(0x2E, v6))
	}
	return out
}

func result(code uint16) tlv.TLV {
	var v [4]byte
	if code != 0 {
		binary.LittleEndian.PutUint16(v[0:], 1)
		binary.LittleEndian.PutUint16(v[2:], code)
	}
	return tlv.Bytes(0x02, v[:])
}

// decode parses a request frame: the QMUX header, then the CTL or service
// header (CTL has a one-byte transaction id), then the TLVs.
func decode(frame []byte) (Request, uint16, error) {
	bad := errors.New("qmitest: bad QMI frame")
	if len(frame) < 6 || frame[0] != 0x01 || int(binary.LittleEndian.Uint16(frame[1:]))+1 != len(frame) {
		return Request{}, 0, bad
	}
	r := Request{Service: frame[4], Client: frame[5]}
	body := frame[6:]
	var txn uint16
	if r.Service == svcCTL {
		if len(body) < 6 || body[0] != 0x00 {
			return Request{}, 0, bad
		}
		txn, r.ID, body = uint16(body[1]), binary.LittleEndian.Uint16(body[2:]), body[4:]
	} else {
		if len(body) < 7 || body[0] != 0x00 {
			return Request{}, 0, bad
		}
		txn, r.ID, body = binary.LittleEndian.Uint16(body[1:]), binary.LittleEndian.Uint16(body[3:]), body[5:]
	}
	if int(binary.LittleEndian.Uint16(body)) != len(body)-2 {
		return Request{}, 0, bad
	}
	if err := r.TLVs.UnmarshalBinary(body[2:]); err != nil {
		return Request{}, 0, err
	}
	return r, txn, nil
}

// encode builds a response or indication frame from the module.
func encode(svc, cid uint8, indication bool, txn, id uint16, tlvs tlv.TLVs) []byte {
	payload, err := tlvs.MarshalBinary()
	if err != nil {
		panic("qmitest: " + err.Error())
	}
	var sdu []byte
	if svc == svcCTL {
		kind := byte(0x01)
		if indication {
			kind = 0x02
		}
		sdu = append(sdu, kind, byte(txn))
	} else {
		kind := byte(0x02)
		if indication {
			kind = 0x04
		}
		sdu = binary.LittleEndian.AppendUint16(append(sdu, kind), txn)
	}
	sdu = binary.LittleEndian.AppendUint16(sdu, id)
	sdu = binary.LittleEndian.AppendUint16(sdu, uint16(len(payload)))
	sdu = append(sdu, payload...)
	frame := []byte{0x01, 0, 0, 0x80, svc, cid}
	binary.LittleEndian.PutUint16(frame[1:], uint16(len(sdu)+5))
	return append(frame, sdu...)
}
