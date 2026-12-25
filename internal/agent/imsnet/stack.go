package imsnet

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"math/rand/v2"
	"net"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"time"

	"gvisor.dev/gvisor/pkg/buffer"
	"gvisor.dev/gvisor/pkg/tcpip"
	"gvisor.dev/gvisor/pkg/tcpip/adapters/gonet"
	"gvisor.dev/gvisor/pkg/tcpip/header"
	"gvisor.dev/gvisor/pkg/tcpip/link/channel"
	"gvisor.dev/gvisor/pkg/tcpip/network/ipv6"
	"gvisor.dev/gvisor/pkg/tcpip/stack"
	"gvisor.dev/gvisor/pkg/tcpip/transport/tcp"
	"gvisor.dev/gvisor/pkg/tcpip/transport/udp"
	"gvisor.dev/gvisor/pkg/waiter"
)

// PacketLink carries bare IPv6 packets.
type PacketLink interface {
	ReadPacket(b []byte) (int, error)
	WritePacket(p []byte) error
}

// Config sets the stack's address and the link MTU.
type Config struct {
	Addr netip.Addr
	MTU  int
	// KeepAlive is how long a TCP connection made here may be idle before the
	// other end is asked whether it still knows it, a minute by default.
	// Without an answer for half as long again, also to data, it is closed.
	KeepAlive time.Duration
}

// espRoom is kept free under the link MTU for the ESP header, IV, padding
// and ICV, so that protecting a packet never makes it need fragmenting.
const espRoom = 64

const nicID = 1

// Stack is an IPv6 host with one interface on a PacketLink. Packets pass
// its SADB on the way out and in, whole: see reassembler.
type Stack struct {
	s     *stack.Stack
	ep    *channel.Endpoint
	link  PacketLink
	sadb  *SADB
	addr  netip.Addr
	mtu   int
	alive time.Duration // Config.KeepAlive

	mu      sync.Mutex
	dropped map[string]int
	in      reassembler

	cancel    context.CancelFunc
	wg        sync.WaitGroup
	closeOnce sync.Once
}

// New starts a stack on link. If link is an io.Closer, Close closes it.
func New(link PacketLink, cfg Config) (*Stack, error) {
	if !cfg.Addr.Is6() || cfg.Addr.Is4In6() {
		return nil, errors.New("主机网络只支持 IPv6 地址")
	}
	mtu := cfg.MTU
	if mtu <= 0 {
		mtu = 1500
	}
	if mtu < 1280 {
		return nil, fmt.Errorf("数据连接的 MTU %d 太小", mtu)
	}
	alive := cfg.KeepAlive
	if alive <= 0 {
		alive = time.Minute
	}
	s := stack.New(stack.Options{
		NetworkProtocols:   []stack.NetworkProtocolFactory{ipv6.NewProtocol},
		TransportProtocols: []stack.TransportProtocolFactory{tcp.NewProtocol, udp.NewProtocol},
	})
	ep := channel.New(512, uint32(mtu-espRoom), "")
	if err := s.CreateNIC(nicID, ep); err != nil {
		s.Close()
		return nil, fmt.Errorf("建网卡：%s", err)
	}
	addr := tcpip.ProtocolAddress{Protocol: ipv6.ProtocolNumber, AddressWithPrefix: netip.PrefixFrom(cfg.Addr, 128)}
	if err := s.AddProtocolAddress(nicID, addr, stack.AddressProperties{}); err != nil {
		s.Close()
		return nil, fmt.Errorf("设地址：%s", err)
	}
	s.SetRouteTable([]tcpip.Route{{Destination: header.IPv6EmptySubnet, NIC: nicID}})

	ctx, cancel := context.WithCancel(context.Background())
	st := &Stack{s: s, ep: ep, link: link, sadb: NewSADB(), addr: cfg.Addr, mtu: mtu, alive: alive, dropped: map[string]int{}, cancel: cancel}
	st.wg.Add(2)
	go st.outbound(ctx)
	go st.inbound()
	return st, nil
}

var errLink = errors.New("数据口写不出去")

func (st *Stack) drop(err error) {
	st.mu.Lock()
	st.dropped[err.Error()]++
	st.mu.Unlock()
}

// Drops counts the packets dropped on the way out or in, by reason. The
// reasons name no address.
func (st *Stack) Drops() map[string]int {
	st.mu.Lock()
	defer st.mu.Unlock()
	out := maps.Clone(st.dropped)
	if n := st.in.lost + len(st.in.waiting); n > 0 {
		out["IPv6 分片没有收齐"] = n
	}
	return out
}

// DropText puts Drops into words, or "" when nothing was dropped.
func DropText(drops map[string]int) string {
	var parts []string
	for _, why := range slices.Sorted(maps.Keys(drops)) {
		parts = append(parts, fmt.Sprintf("%s，%d 个", why, drops[why]))
	}
	return strings.Join(parts, "；")
}

func (st *Stack) outbound(ctx context.Context) {
	defer st.wg.Done()
	var pieces reassembler
	id := rand.Uint32() // of the last packet split here
	for {
		pkt := st.ep.ReadContext(ctx)
		if pkt == nil {
			return
		}
		var b []byte
		for _, s := range pkt.AsSlices() {
			b = append(b, s...)
		}
		pkt.DecRef()
		b, err := pieces.add(b)
		if err == nil && b != nil {
			b, err = st.sadb.Outbound(b)
		}
		if err != nil {
			st.drop(err)
			continue
		}
		if b == nil {
			continue
		}
		id++
		for _, p := range split(b, st.mtu, id) {
			if err := st.link.WritePacket(p); err != nil {
				if ctx.Err() != nil {
					return
				}
				st.drop(errLink) // not err, which may say anything
				break
			}
		}
	}
}

func (st *Stack) inbound() {
	defer st.wg.Done()
	buf := make([]byte, 65536)
	for {
		n, err := st.link.ReadPacket(buf)
		if err != nil {
			return
		}
		st.mu.Lock()
		p, err := st.in.add(buf[:n])
		st.mu.Unlock()
		if err == nil && p != nil {
			p, err = st.sadb.Inbound(p)
		}
		if err != nil {
			st.drop(err)
			continue
		}
		if p == nil {
			continue
		}
		pkt := stack.NewPacketBuffer(stack.PacketBufferOptions{Payload: buffer.MakeWithData(p)})
		st.ep.InjectInbound(ipv6.ProtocolNumber, pkt)
		pkt.DecRef()
	}
}

// SADB returns the stack's security associations.
func (st *Stack) SADB() *SADB { return st.sadb }

// Addr returns the stack's address.
func (st *Stack) Addr() netip.Addr { return st.addr }

// MTU returns the link MTU the stack was started with.
func (st *Stack) MTU() int { return st.mtu }

func (st *Stack) full(port uint16) tcpip.FullAddress {
	return tcpip.FullAddress{NIC: nicID, Addr: tcpip.AddrFrom16(st.addr.As16()), Port: port}
}

func remote(ap netip.AddrPort) tcpip.FullAddress {
	return tcpip.FullAddress{NIC: nicID, Addr: tcpip.AddrFrom16(ap.Addr().As16()), Port: ap.Port()}
}

func (st *Stack) tcpEndpoint() (tcpip.Endpoint, *waiter.Queue, error) {
	wq := new(waiter.Queue)
	ep, err := st.s.NewEndpoint(tcp.ProtocolNumber, ipv6.ProtocolNumber, wq)
	if err != nil {
		return nil, nil, errors.New(err.String())
	}
	// SIP uses the same protected port to listen and to connect from.
	ep.SocketOptions().SetReuseAddress(true)
	ep.SocketOptions().SetReusePort(true)
	return ep, wq, nil
}

// keepAlive has a connection notice by itself that the other end is gone: a
// registration's is idle for most of an hour, and whatever is sent over a dead
// one is lost.
func (st *Stack) keepAlive(ep tcpip.Endpoint) error {
	const probes = 3
	idle := tcpip.KeepaliveIdleOption(st.alive)
	interval := tcpip.KeepaliveIntervalOption(st.alive / 2 / probes)
	unanswered := tcpip.TCPUserTimeoutOption(st.alive + st.alive/2)
	for _, o := range []tcpip.SettableSocketOption{&idle, &interval, &unanswered} {
		if err := ep.SetSockOpt(o); err != nil {
			return fmt.Errorf("设置 TCP 保活：%s", err)
		}
	}
	if err := ep.SetSockOptInt(tcpip.KeepaliveCountOption, probes); err != nil {
		return fmt.Errorf("设置 TCP 保活：%s", err)
	}
	ep.SocketOptions().SetKeepAlive(true)
	return nil
}

// DialTCP connects from localPort to remote.
func (st *Stack) DialTCP(ctx context.Context, localPort uint16, to netip.AddrPort) (net.Conn, error) {
	ep, wq, err := st.tcpEndpoint()
	if err != nil {
		return nil, err
	}
	if err := st.keepAlive(ep); err != nil {
		ep.Close()
		return nil, err
	}
	entry, notify := waiter.NewChannelEntry(waiter.WritableEvents)
	wq.EventRegister(&entry)
	defer wq.EventUnregister(&entry)
	if err := ep.Bind(st.full(localPort)); err != nil {
		ep.Close()
		return nil, fmt.Errorf("绑定 TCP 端口 %d：%s", localPort, err)
	}
	terr := ep.Connect(remote(to))
	if _, started := terr.(*tcpip.ErrConnectStarted); started {
		select {
		case <-ctx.Done():
			ep.Close()
			return nil, ctx.Err()
		case <-notify:
		}
		terr = ep.LastError()
	}
	if terr != nil {
		ep.Close()
		return nil, fmt.Errorf("连接 %s：%s", to, terr)
	}
	return dialed{fixAddrs(gonet.NewTCPConn(wq, ep)), ep}, nil
}

// dialed is a TCP connection made here.
type dialed struct {
	net.Conn
	ep tcpip.Endpoint
}

// Abort ends the connection at once with a RST, so that its ports are free
// again.
func (d dialed) Abort() { d.ep.Abort() }

// ListenTCP accepts connections on port.
func (st *Stack) ListenTCP(port uint16) (net.Listener, error) {
	ep, wq, err := st.tcpEndpoint()
	if err != nil {
		return nil, err
	}
	if err := ep.Bind(st.full(port)); err != nil {
		ep.Close()
		return nil, fmt.Errorf("绑定 TCP 端口 %d：%s", port, err)
	}
	if err := ep.Listen(16); err != nil {
		ep.Close()
		return nil, fmt.Errorf("监听 TCP 端口 %d：%s", port, err)
	}
	return listener{gonet.NewTCPListener(st.s, wq, ep)}, nil
}

// ListenUDP opens a UDP socket on port.
func (st *Stack) ListenUDP(port uint16) (net.PacketConn, error) {
	local := st.full(port)
	c, err := gonet.DialUDP(st.s, &local, nil, ipv6.ProtocolNumber)
	if err != nil {
		return nil, fmt.Errorf("打开 UDP 端口 %d：%w", port, err)
	}
	return packetConn{c, c.LocalAddr()}, nil
}

// gVisor's sockets report a nil address once closed. Callers such as sipgo
// read the addresses while tearing a connection down, so the wrappers below
// keep the ones the socket had when it opened.

type conn struct {
	net.Conn
	local, remote net.Addr
}

func fixAddrs(c net.Conn) net.Conn { return conn{c, c.LocalAddr(), c.RemoteAddr()} }

func (c conn) LocalAddr() net.Addr  { return c.local }
func (c conn) RemoteAddr() net.Addr { return c.remote }

type listener struct{ *gonet.TCPListener }

func (l listener) Accept() (net.Conn, error) {
	c, err := l.TCPListener.Accept()
	if err != nil {
		return nil, err
	}
	return fixAddrs(c), nil
}

type packetConn struct {
	*gonet.UDPConn
	local net.Addr
}

func (c packetConn) LocalAddr() net.Addr { return c.local }

// ReadFrom reports a closed socket as net.ErrClosed, as the system's UDP
// sockets do; gVisor says io.EOF.
func (c packetConn) ReadFrom(b []byte) (int, net.Addr, error) {
	n, addr, err := c.UDPConn.ReadFrom(b)
	if errors.Is(err, io.EOF) {
		err = net.ErrClosed
	}
	return n, addr, err
}

// Close stops the stack, closing every socket and, if it is an io.Closer,
// the link.
func (st *Stack) Close() error {
	st.closeOnce.Do(func() {
		st.cancel()
		st.ep.Close()
		if c, ok := st.link.(io.Closer); ok {
			c.Close()
		}
		st.s.Close()
		st.s.Wait()
		st.wg.Wait()
	})
	return nil
}
