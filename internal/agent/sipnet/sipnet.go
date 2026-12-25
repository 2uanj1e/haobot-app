// Package sipnet runs sipgo's UDP and TCP transports on the host's IMS
// network (the userspace stack in imsnet) instead of the system's sockets.
//
// sipgo reads from any net.PacketConn or net.Listener it is given, but it
// dials TCP itself with a net.Dialer. So TCP connections are dialed here on
// the IMS network and handed to sipgo through a listener of our own: sipgo
// then reads them and finds them in its pool when it sends to that address.
package sipnet

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"slices"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/emiago/sipgo"
	"github.com/emiago/sipgo/sip"
)

// Network opens sockets on the host's IMS network; *imsnet.Stack is one.
type Network interface {
	ListenUDP(port uint16) (net.PacketConn, error)
	ListenTCP(port uint16) (net.Listener, error)
	DialTCP(ctx context.Context, localPort uint16, remote netip.AddrPort) (net.Conn, error)
}

// MaxUDP is the largest request sent over UDP on a path with this MTU
// (RFC 3261 section 18.1.1): 200 bytes under the MTU, and never over 1300.
func MaxUDP(mtu int) int { return min(1300, mtu-200) }

// The network splits what is too long for one packet. sipgo refuses to send
// more than 1300 bytes over UDP, answers too, which have no other way to go;
// Route keeps requests under MaxUDP.
func init() { sip.UDPMTUSize = 65535 }

// Endpoint is sipgo's transport layer bound to one address on a Network.
type Endpoint struct {
	layer  *sip.TransportLayer
	net    Network
	addr   netip.Addr
	inject *injector

	mu     sync.Mutex
	ports  map[uint16][]io.Closer // per UDP port: its sockets and the TCP connections routed from it
	dialed map[dialKey]dialed
	dials  map[dialKey]chan struct{} // connections being made; closed when done
	closed bool

	sending sync.Mutex // held by Send while sipgo looks for the TCP connection
}

// errSystemNetwork stops sipgo from dialing TCP on the system's network.
var errSystemNetwork = errors.New("SIP 只走 IMS 网络，不用系统网络")

// New makes a sipgo user agent whose transports run on addr on n. Requests
// must go out through Route. filter, if not nil, sees every UDP datagram and
// TCP read before it is parsed, with the local and remote addresses, and
// drops it by returning nothing. opts must not set transport layer options:
// sipgo keeps only the last of those, and New sets its own.
func New(n Network, addr netip.Addr, filter sip.TransportReadFilter, opts ...sipgo.UserAgentOption) (*sipgo.UserAgent, *Endpoint, error) {
	noDial := &sip.TransportTCP{DialerCreate: func(net.Addr) net.Dialer {
		return net.Dialer{ControlContext: func(context.Context, string, string, syscall.RawConn) error { return errSystemNetwork }}
	}}
	// The filter first: sipgo copies it into a transport given here only if
	// it is already set.
	tp := []sip.TransportLayerOption{
		sip.WithTransportLayerReadFilter(filter),
		sip.WithTransportLayerTransports(sip.TransportsConfig{TCP: noDial}),
	}
	opts = append(opts, sipgo.WithUserAgentTransportLayerOptions(tp...))
	ua, err := sipgo.NewUA(opts...)
	if err != nil {
		return nil, nil, err
	}
	e := &Endpoint{
		layer:  ua.TransportLayer(),
		net:    n,
		addr:   addr,
		inject: newInjector(addr),
		ports:  map[uint16][]io.Closer{},
		dialed: map[dialKey]dialed{},
		dials:  map[dialKey]chan struct{}{},
	}
	go e.layer.ServeTCP(e.inject)
	return ua, e, nil
}

// Listen receives on UDP and TCP port.
func (e *Endpoint) Listen(port uint16) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return net.ErrClosed
	}
	if _, ok := e.ports[port]; ok {
		return nil
	}
	pc, err := e.net.ListenUDP(port)
	if err != nil {
		return fmt.Errorf("监听 UDP %d：%w", port, err)
	}
	pc = &udpSocket{PacketConn: pc, e: e}
	l, err := e.net.ListenTCP(port)
	if err != nil {
		pc.Close()
		return fmt.Errorf("监听 TCP %d：%w", port, err)
	}
	e.ports[port] = []io.Closer{pc, l}
	go e.layer.ServeUDP(pc)
	go e.layer.ServeTCP(l)
	// sipgo puts the socket in its pool inside ServeUDP. A request sent
	// from the port before that makes sipgo bind a system socket of its
	// own, which fails, so wait until the pool has it.
	addr := pc.LocalAddr().String()
	for range 1000 {
		if c, err := e.layer.GetConnection("udp", addr); err == nil && c != nil {
			return nil
		}
		time.Sleep(time.Millisecond)
	}
	delete(e.ports, port)
	pc.Close()
	l.Close()
	return fmt.Errorf("SIP 没有接手 UDP %d", port)
}

// A Detour says for a UDP datagram that sipgo sends from a port which other
// listening port it leaves from, 0 for none, and where it goes. In IMS each
// side takes requests on its protected server port and answers those that
// came over UDP from its client port, the only one with an SA to the server
// port the Via names (TS 33.203 7.1); sipgo answers from where the request
// came in. Called without locks, possibly at once from several goroutines.
type Detour func(b []byte, to netip.AddrPort) (from uint16, dest netip.AddrPort)

// Divert sets the detour of a listening port, in place of the last one.
func (e *Endpoint) Divert(port uint16, d Detour) error {
	s := e.udp(port)
	if s == nil {
		return fmt.Errorf("本地端口 %d 没有在监听", port)
	}
	s.detour.Store(&d)
	return nil
}

func (e *Endpoint) udp(port uint16) *udpSocket {
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, c := range e.ports[port] {
		if s, ok := c.(*udpSocket); ok {
			return s
		}
	}
	return nil
}

type udpSocket struct {
	net.PacketConn
	e      *Endpoint
	detour atomic.Pointer[Detour]
}

func (s *udpSocket) WriteTo(b []byte, to net.Addr) (int, error) {
	d, a := s.detour.Load(), (*net.UDPAddr)(nil)
	if d != nil {
		a, _ = to.(*net.UDPAddr)
	}
	if a == nil {
		return s.PacketConn.WriteTo(b, to)
	}
	from, dest := (*d)(b, a.AddrPort())
	out := s
	if from != 0 {
		if out = s.e.udp(from); out == nil {
			return 0, fmt.Errorf("本地端口 %d 没有在监听", from)
		}
	}
	return out.PacketConn.WriteTo(b, net.UDPAddrFromAddrPort(dest))
}

// Unlisten closes port's sockets and the TCP connections routed from it.
func (e *Endpoint) Unlisten(port uint16) {
	e.mu.Lock()
	closers := e.ports[port]
	delete(e.ports, port)
	for k, c := range e.dialed {
		if slices.Contains(closers, io.Closer(c.line)) {
			delete(e.dialed, k)
		}
	}
	e.mu.Unlock()
	for _, c := range closers {
		c.Close()
	}
}

// HangUp closes the TCP connection with remote and reports whether there was
// one. Unlisten leaves alone those that came in.
func (e *Endpoint) HangUp(remote netip.AddrPort) bool {
	c, ok := e.layer.Pool("tcp").Get(remote.String()).(*sip.TCPConnection)
	if ok {
		c.Conn.Close() // its reader does the rest
		c.TryClose()   // for Get
	}
	return ok
}

// Ports says where a request leaves from.
type Ports struct {
	UDP uint16 // sends over UDP from here; must be listening
	TCP uint16 // connects from here when the request is too long for UDP; 0 picks a free port
	Via uint16 // the Via sent-by port, where requests to us arrive
}

// Route makes req leave through ports to remote. It sets the Via sent-by to
// this address and ports.Via (adding a Via with a new branch and rport if
// req has none, so answers come back to the sending port), and sends over
// TCP when the request is longer than maxUDP, dialing the connection if
// there is none yet. req must be otherwise complete, so its size is known,
// and goes out inside Send.
// Unlisten(ports.UDP) closes the TCP connections dialed here.
func (e *Endpoint) Route(ctx context.Context, req *sip.Request, ports Ports, remote netip.AddrPort, maxUDP int) error {
	e.mu.Lock()
	_, listening := e.ports[ports.UDP]
	e.mu.Unlock()
	if !listening {
		return fmt.Errorf("本地端口 %d 没有在监听", ports.UDP)
	}
	via := req.Via()
	if via == nil {
		via = &sip.ViaHeader{ProtocolName: "SIP", ProtocolVersion: "2.0", Params: sip.NewParams()}
		via.Params.Add("branch", sip.GenerateBranch())
		via.Params.Add("rport", "")
		req.PrependHeader(via)
	}
	via.Host, via.Port, via.Transport = e.addr.String(), int(ports.Via), "UDP"
	req.SetDestination(remote.String())
	if len(req.String()) <= maxUDP {
		req.SetTransport("UDP")
		req.Laddr = sip.Addr{IP: e.addr.AsSlice(), Port: int(ports.UDP)}
		return nil
	}
	via.Transport = "TCP"
	req.SetTransport("TCP")
	local, err := e.connect(ctx, ports, remote)
	if err != nil {
		return err
	}
	req.Laddr = sip.Addr{IP: e.addr.AsSlice(), Port: int(local)}
	return nil
}

// Send runs send, which hands a request that Route has seen to sipgo. sipgo
// knows one TCP connection for each remote address; there may be several,
// from different ports of ours, so Send has it find the right one. reset ends
// that connection, if it is still there, so that later requests make a new
// one: for when nothing at all comes back.
func (e *Endpoint) Send(req *sip.Request, send func() error) (reset func(), err error) {
	if req.Transport() != "TCP" {
		return func() {}, send()
	}
	var over *line
	reset = func() {
		if over != nil {
			over.abort()
		}
	}
	e.sending.Lock()
	defer e.sending.Unlock()
	e.mu.Lock()
	for _, d := range e.dialed {
		if d.is(req) && d.open() {
			e.layer.Pool("tcp").Add(req.Destination(), d.known)
			over = d.line
		}
	}
	e.mu.Unlock()
	return reset, send()
}

type dialKey struct {
	from   uint16
	remote netip.AddrPort
}

// dialed is a TCP connection made here, and what sipgo made of it.
type dialed struct {
	*line
	known sip.Connection
}

// line is a connection that remembers its end. sipgo's own count does not do:
// putting a connection in its pool just as it ends brings the count back up.
type line struct {
	net.Conn
	over atomic.Bool
}

func (l *line) Read(b []byte) (int, error) {
	n, err := l.Conn.Read(b)
	if err != nil {
		l.over.Store(true)
	}
	return n, err
}

func (l *line) Close() error {
	l.over.Store(true)
	return l.Conn.Close()
}

// abort closes the connection at once, without waiting for the other end.
func (l *line) abort() {
	if a, ok := l.Conn.(interface{ Abort() }); ok {
		a.Abort()
	}
	l.Close()
}

// is reports whether Route has chosen the connection for req.
func (d dialed) is(req *sip.Request) bool {
	return d.RemoteAddr().String() == req.Destination() && int(localPort(d)) == req.Laddr.Port
}

// open reports whether sipgo still reads from the connection.
func (d dialed) open() bool { return !d.over.Load() }

// connect makes sure there is a TCP connection from ports.TCP to remote and
// returns its local port. The dial runs without the lock, so a slow
// one holds up neither other requests nor Close.
func (e *Endpoint) connect(ctx context.Context, ports Ports, remote netip.AddrPort) (uint16, error) {
	key := dialKey{ports.TCP, remote}
	e.mu.Lock()
	for wait := e.dials[key]; wait != nil; wait = e.dials[key] {
		e.mu.Unlock()
		select {
		case <-wait:
		case <-ctx.Done():
			return 0, ctx.Err()
		}
		e.mu.Lock()
	}
	if d, ok := e.dialed[key]; ok {
		if d.open() {
			e.mu.Unlock()
			return localPort(d), nil
		}
		d.abort() // the port may still be waiting for the other end's last word
		delete(e.dialed, key)
	}
	done := make(chan struct{})
	e.dials[key] = done
	e.mu.Unlock()
	defer func() {
		e.mu.Lock()
		delete(e.dials, key)
		e.mu.Unlock()
		close(done)
	}()

	c, err := e.net.DialTCP(ctx, ports.TCP, remote)
	if err != nil {
		return 0, fmt.Errorf("TCP 连不上 %s：%w", remote, err)
	}
	conn := &line{Conn: c}
	e.mu.Lock()
	_, listening := e.ports[ports.UDP]
	if e.closed || !listening {
		e.mu.Unlock()
		conn.Close()
		return 0, fmt.Errorf("本地端口 %d 已关闭", ports.UDP)
	}
	e.ports[ports.UDP] = append(e.ports[ports.UDP], conn)
	e.mu.Unlock()
	known, err := e.hand(ctx, conn, remote)
	if err != nil {
		return 0, err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if !slices.Contains(e.ports[ports.UDP], io.Closer(conn)) {
		return 0, fmt.Errorf("本地端口 %d 已关闭", ports.UDP)
	}
	e.dialed[key] = dialed{conn, known}
	return localPort(conn), nil
}

// hand gives sipgo a connection to read from, and returns what it made of it.
func (e *Endpoint) hand(ctx context.Context, conn net.Conn, remote netip.AddrPort) (sip.Connection, error) {
	e.sending.Lock()
	defer e.sending.Unlock()
	if err := e.inject.hand(ctx, conn); err != nil {
		return nil, err
	}
	known := e.layer.Pool("tcp").Get(remote.String())
	if known == nil || known.LocalAddr().String() != conn.LocalAddr().String() {
		conn.Close()
		return nil, fmt.Errorf("到 %s 的 TCP 连接一建好就断了", remote)
	}
	known.TryClose() // for Get
	return known, nil
}

func localPort(c net.Conn) uint16 {
	if a, ok := c.LocalAddr().(*net.TCPAddr); ok {
		return uint16(a.Port)
	}
	return 0
}

// Close closes every socket and connection.
func (e *Endpoint) Close() error {
	e.mu.Lock()
	e.closed = true
	ports := e.ports
	e.ports = map[uint16][]io.Closer{}
	e.mu.Unlock()
	e.inject.Close()
	for _, closers := range ports {
		for _, c := range closers {
			c.Close()
		}
	}
	return nil
}

// injector is the listener sipgo's TCP transport serves to pick up the
// connections dialed here. sipgo calls Accept again only after it has added
// the last connection to its pool, so hand returns once that has happened.
type injector struct {
	addr   net.Addr
	queue  chan handed
	closed chan struct{}
	once   sync.Once
	last   chan struct{} // ready of the connection Accept returned last; only Accept uses it
}

type handed struct {
	conn  net.Conn
	ready chan struct{}
}

func newInjector(addr netip.Addr) *injector {
	return &injector{
		addr:   net.TCPAddrFromAddrPort(netip.AddrPortFrom(addr, 0)),
		queue:  make(chan handed),
		closed: make(chan struct{}),
	}
}

func (l *injector) Accept() (net.Conn, error) {
	if l.last != nil {
		close(l.last)
		l.last = nil
	}
	select {
	case h := <-l.queue:
		l.last = h.ready
		return h.conn, nil
	case <-l.closed:
		return nil, net.ErrClosed
	}
}

func (l *injector) hand(ctx context.Context, conn net.Conn) error {
	h := handed{conn: conn, ready: make(chan struct{})}
	select {
	case l.queue <- h:
	case <-l.closed:
		conn.Close()
		return net.ErrClosed
	case <-ctx.Done():
		conn.Close()
		return ctx.Err()
	}
	select {
	case <-h.ready:
		return nil
	case <-l.closed:
		return errors.New("SIP 端点已关闭")
	}
}

func (l *injector) Close() error {
	l.once.Do(func() { close(l.closed) })
	return nil
}

func (l *injector) Addr() net.Addr { return l.addr }
