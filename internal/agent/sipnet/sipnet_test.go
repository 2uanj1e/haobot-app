package sipnet_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"net/netip"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/emiago/sipgo"
	"github.com/emiago/sipgo/sip"

	"github.com/f0rmatting/haobot/internal/agent/imsnet"
	"github.com/f0rmatting/haobot/internal/agent/sipnet"
)

func TestMain(m *testing.M) {
	sip.SetTimers(20*time.Millisecond, 160*time.Millisecond, 200*time.Millisecond)
	os.Exit(m.Run())
}

var (
	ueAddr  = netip.MustParseAddr("fd8a:2::1")
	netAddr = netip.MustParseAddr("fd8a:1::1")
)

// side is one end: a sipgo user agent on its own IMS stack.
type side struct {
	net    sipnet.Network
	ep     *sipnet.Endpoint
	client *sipgo.Client
	server *sipgo.Server
	got    chan *sip.Request
}

func pair(t *testing.T) (ue, network *side) {
	t.Helper()
	return filteredPair(t, nil)
}

// filteredPair is pair with a read filter on the UE side.
func filteredPair(t *testing.T, filter sip.TransportReadFilter) (ue, network *side) {
	t.Helper()
	a, b := imsnet.Pipe()
	ueStack, err := imsnet.New(a, imsnet.Config{Addr: ueAddr, MTU: 1400})
	if err != nil {
		t.Fatal(err)
	}
	netStack, err := imsnet.New(b, imsnet.Config{Addr: netAddr, MTU: 1400})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ueStack.Close(); netStack.Close() })
	ue = newSide(t, &ueDials{Network: ueStack}, ueAddr, filter)
	return ue, newSide(t, netStack, netAddr, nil)
}

// ueDials counts the TCP connections made.
type ueDials struct {
	sipnet.Network
	n atomic.Int32
}

func (d *ueDials) DialTCP(ctx context.Context, from uint16, to netip.AddrPort) (net.Conn, error) {
	d.n.Add(1)
	return d.Network.DialTCP(ctx, from, to)
}

func newSide(t *testing.T, n sipnet.Network, addr netip.Addr, filter sip.TransportReadFilter) *side {
	t.Helper()
	ua, ep, err := sipnet.New(n, addr, filter)
	if err != nil {
		t.Fatal(err)
	}
	client, err := sipgo.NewClient(ua)
	if err != nil {
		t.Fatal(err)
	}
	server, err := sipgo.NewServer(ua)
	if err != nil {
		t.Fatal(err)
	}
	s := &side{net: n, ep: ep, client: client, server: server, got: make(chan *sip.Request, 4)}
	answer := func(req *sip.Request, tx sip.ServerTransaction) {
		s.got <- req
		tx.Respond(sip.NewResponseFromRequest(req, 200, "OK", nil))
	}
	server.OnRegister(answer)
	server.OnMessage(answer)
	t.Cleanup(func() { ep.Close(); ua.Close() })
	return s
}

// request builds a complete request carrying a body of n bytes.
func request(method sip.RequestMethod, to netip.Addr, n int) *sip.Request {
	req := sip.NewRequest(method, sip.Uri{Scheme: "sip", Host: to.String()})
	from := sip.FromHeader{Address: sip.Uri{Scheme: "sip", User: "a", Host: "ims.example"}, Params: sip.NewParams()}
	from.Params.Add("tag", sip.GenerateTagN(8))
	req.AppendHeader(&from)
	req.AppendHeader(&sip.ToHeader{Address: sip.Uri{Scheme: "sip", User: "b", Host: "ims.example"}, Params: sip.NewParams()})
	callID := sip.CallIDHeader(sip.GenerateTagN(16))
	req.AppendHeader(&callID)
	req.AppendHeader(&sip.CSeqHeader{SeqNo: 1, MethodName: method})
	maxFwd := sip.MaxForwardsHeader(70)
	req.AppendHeader(&maxFwd)
	if n > 0 {
		req.AppendHeader(sip.NewHeader("Content-Type", "text/plain"))
	}
	req.SetBody(bytes.Repeat([]byte("x"), n))
	return req
}

func send(t *testing.T, s *side, req *sip.Request, ports sipnet.Ports, to netip.AddrPort) *sip.Response {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := s.ep.Route(ctx, req, ports, to, sipnet.MaxUDP(1400)); err != nil {
		t.Fatal(err)
	}
	res, err := s.client.Do(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func received(t *testing.T, s *side) *sip.Request {
	t.Helper()
	select {
	case req := <-s.got:
		return req
	case <-time.After(5 * time.Second):
		t.Fatal("request not received")
		return nil
	}
}

func listen(t *testing.T, s *side, ports ...uint16) {
	t.Helper()
	for _, p := range ports {
		if err := s.ep.Listen(p); err != nil {
			t.Fatal(err)
		}
	}
}

func TestMaxUDP(t *testing.T) {
	if sipnet.MaxUDP(1400) != 1200 || sipnet.MaxUDP(1500) != 1300 || sipnet.MaxUDP(9000) != 1300 {
		t.Fatal(sipnet.MaxUDP(1400), sipnet.MaxUDP(1500), sipnet.MaxUDP(9000))
	}
}

// A request leaves from the chosen client port with the chosen Via port,
// and the answer comes back to the client port.
func TestUDPFromFixedPort(t *testing.T) {
	ue, network := pair(t)
	listen(t, ue, 5100, 5102)
	listen(t, network, 5060)

	res := send(t, ue, request(sip.REGISTER, netAddr, 10), sipnet.Ports{UDP: 5100, TCP: 5100, Via: 5102}, netip.AddrPortFrom(netAddr, 5060))
	if res.StatusCode != 200 {
		t.Fatalf("status %d", res.StatusCode)
	}
	req := received(t, network)
	if req.Transport() != "UDP" || req.Source() != "[fd8a:2::1]:5100" {
		t.Fatalf("arrived over %s from %s", req.Transport(), req.Source())
	}
	if v := req.Via(); v.Host != "fd8a:2::1" || v.Port != 5102 || v.Transport != "UDP" {
		t.Fatalf("Via = %s", v.Value())
	}
}

// A request longer than the UDP limit goes over TCP from the same client
// port; the answer comes back on that connection.
func TestLargeRequestOverTCP(t *testing.T) {
	ue, network := pair(t)
	listen(t, ue, 5100, 5102)
	listen(t, network, 5060)

	res := send(t, ue, request(sip.MESSAGE, netAddr, 1500), sipnet.Ports{UDP: 5100, TCP: 5100, Via: 5102}, netip.AddrPortFrom(netAddr, 5060))
	if res.StatusCode != 200 {
		t.Fatalf("status %d", res.StatusCode)
	}
	req := received(t, network)
	if req.Transport() != "TCP" || req.Source() != "[fd8a:2::1]:5100" || req.Via().Transport != "TCP" {
		t.Fatalf("arrived over %s from %s, Via %s", req.Transport(), req.Source(), req.Via().Value())
	}

	// The connection is reused for the next large request.
	send(t, ue, request(sip.MESSAGE, netAddr, 1500), sipnet.Ports{UDP: 5100, TCP: 5100, Via: 5102}, netip.AddrPortFrom(netAddr, 5060))
	if req := received(t, network); req.Source() != "[fd8a:2::1]:5100" {
		t.Fatalf("second request from %s", req.Source())
	}
}

// The network can reach the UE's server port over TCP, and the UE answers
// on that connection.
func TestIncomingTCP(t *testing.T) {
	ue, network := pair(t)
	listen(t, ue, 5102)
	listen(t, network, 5103)

	res := send(t, network, request(sip.MESSAGE, ueAddr, 1500), sipnet.Ports{UDP: 5103, TCP: 5103, Via: 5103}, netip.AddrPortFrom(ueAddr, 5102))
	if res.StatusCode != 200 {
		t.Fatalf("status %d", res.StatusCode)
	}
	if req := received(t, ue); req.Transport() != "TCP" || req.Source() != "[fd8a:1::1]:5103" {
		t.Fatalf("arrived over %s from %s", req.Transport(), req.Source())
	}
}

// HangUp ends a connection that came in, and nothing else.
func TestHangUp(t *testing.T) {
	ue, network := pair(t)
	listen(t, network, 5100, 5104)
	listen(t, ue, 31100)
	for _, port := range []uint16{5100, 5104} {
		send(t, network, request(sip.MESSAGE, ueAddr, 3000), sipnet.Ports{UDP: port, TCP: port, Via: port}, netip.AddrPortFrom(ueAddr, 31100))
	}
	from := func(port uint16) netip.AddrPort { return netip.AddrPortFrom(netAddr, port) }
	if ue.ep.HangUp(from(5999)) || !ue.ep.HangUp(from(5100)) {
		t.Fatal("wrong about which connections there are")
	}
	for i := 0; ue.ep.HangUp(from(5100)); i++ {
		if i == 100 {
			t.Fatal("still connected")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !ue.ep.HangUp(from(5104)) {
		t.Fatal("the other connection is gone too")
	}
}

// Two connections to one remote address, from different ports, serve side by
// side, also for requests sent at once; reset replaces one of them.
func TestConnectionsSideBySide(t *testing.T) {
	ue, network := pair(t)
	listen(t, network, 5102)
	listen(t, ue, 31000, 31002)
	to := netip.AddrPortFrom(netAddr, 5102)
	do := func(port uint16) (reset func(), err error) {
		req := request(sip.MESSAGE, netAddr, 2000)
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := ue.ep.Route(ctx, req, sipnet.Ports{UDP: port, TCP: port, Via: port}, to, 1200); err != nil {
			return nil, err
		}
		var tx sip.ClientTransaction
		if reset, err = ue.ep.Send(req, func() (err error) {
			tx, err = ue.client.TransactionRequest(ctx, req, func(*sipgo.Client, *sip.Request) error { return nil })
			return err
		}); err != nil {
			return nil, err
		}
		defer tx.Terminate()
		select {
		case <-tx.Responses():
			return reset, nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	go func() {
		for range network.got { // or its handler blocks
		}
	}()
	errs := make(chan error)
	const n = 60
	for i := range n {
		go func() {
			_, err := do(31000 + uint16(i%2)*2)
			errs <- err
		}()
	}
	for range n {
		if err := <-errs; err != nil {
			t.Fatal(err)
		}
	}
	reset, err := do(31000)
	if err != nil {
		t.Fatal(err)
	}
	reset()
	for _, port := range []uint16{31000, 31000, 31002} {
		if _, err := do(port); err != nil {
			t.Fatal(err)
		}
		reset() // of the old one: the new one stays
	}
	if n := ue.net.(*ueDials).n.Load(); n != 3 {
		t.Fatalf("%d connections, want one for each port and one after the reset", n)
	}
}

func TestReadFilter(t *testing.T) {
	var mu sync.Mutex
	var seen []string
	ue, network := filteredPair(t, func(info sip.TransportReadProps, data []byte) ([]byte, error) {
		mu.Lock()
		defer mu.Unlock()
		seen = append(seen, strings.ToLower(info.Transport)+" "+info.LocalAddr.String())
		if bytes.Contains(data, []byte("drop-me")) {
			return nil, nil
		}
		return data, nil
	})
	listen(t, ue, 5102)
	listen(t, network, 5103)
	ports := sipnet.Ports{UDP: 5103, TCP: 5103, Via: 5103}
	to := netip.AddrPortFrom(ueAddr, 5102)
	for _, n := range []int{10, 1500} {
		if res := send(t, network, request(sip.MESSAGE, ueAddr, n), ports, to); res.StatusCode != 200 {
			t.Fatalf("body %d: status %d", n, res.StatusCode)
		}
	}
	mu.Lock()
	got := slices.Clone(seen)
	mu.Unlock()
	if !slices.Contains(got, "udp [fd8a:2::1]:5102") || !slices.Contains(got, "tcp [fd8a:2::1]:5102") {
		t.Fatalf("filter saw %q", got)
	}

	for _, n := range []int{10, 1500} {
		req := request(sip.MESSAGE, ueAddr, n)
		req.AppendHeader(sip.NewHeader("Subject", "drop-me"))
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		if err := network.ep.Route(ctx, req, ports, to, sipnet.MaxUDP(1400)); err != nil {
			t.Fatal(err)
		}
		_, err := network.client.Do(ctx, req)
		cancel()
		if !errors.Is(err, sip.ErrTransactionTimeout) {
			t.Fatalf("body %d: dropped request ended with %v", n, err)
		}
	}
}

// Requests cannot leave from a port that is not listening: sipgo would
// otherwise open a socket on the system's network.
func TestRouteNeedsListeningPort(t *testing.T) {
	ue, network := pair(t)
	listen(t, network, 5060)
	listen(t, ue, 5100)
	ue.ep.Unlisten(5100)
	for _, n := range []int{10, 1500} {
		err := ue.ep.Route(context.Background(), request(sip.REGISTER, netAddr, n), sipnet.Ports{UDP: 5100, Via: 5100}, netip.AddrPortFrom(netAddr, 5060), 1200)
		if err == nil {
			t.Fatalf("body %d: routed from a closed port", n)
		}
	}
}

// An unprotected request too long for UDP connects from a free port; after
// Unlisten that connection is closed and the next request dials again.
func TestTCPFromFreePort(t *testing.T) {
	ue, network := pair(t)
	listen(t, ue, 5060)
	listen(t, network, 5060)
	unprotected := sipnet.Ports{UDP: 5060, Via: 5060}
	send(t, ue, request(sip.MESSAGE, netAddr, 1500), unprotected, netip.AddrPortFrom(netAddr, 5060))
	first := received(t, network)
	if first.Transport() != "TCP" || first.Source() == "[fd8a:2::1]:5060" || first.Via().Port != 5060 {
		t.Fatalf("arrived over %s from %s, Via %s", first.Transport(), first.Source(), first.Via().Value())
	}

	ue.ep.Unlisten(5060)
	listen(t, ue, 5060)
	send(t, ue, request(sip.MESSAGE, netAddr, 1500), unprotected, netip.AddrPortFrom(netAddr, 5060))
	if again := received(t, network); again.Transport() != "TCP" || again.Source() == first.Source() {
		t.Fatalf("second request over %s from %s (first from %s)", again.Transport(), again.Source(), first.Source())
	}
}

// rawMessage is a MESSAGE from the network's port 5103 with a body of n
// bytes, as text.
func rawMessage(n int) string {
	return "MESSAGE sip:[fd8a:2::1]:5102 SIP/2.0\r\n" +
		"Via: SIP/2.0/TCP [fd8a:1::1]:5103;branch=z9hG4bK" + sip.GenerateTagN(10) + "\r\n" +
		"From: <sip:a@ims.example>;tag=" + sip.GenerateTagN(8) + "\r\n" +
		"To: <sip:b@ims.example>\r\n" +
		"Call-ID: " + sip.GenerateTagN(16) + "\r\n" +
		"CSeq: 1 MESSAGE\r\nMax-Forwards: 70\r\nContent-Type: text/plain\r\n" +
		"Content-Length: " + strconv.Itoa(n) + "\r\n\r\n" + strings.Repeat("x", n)
}

// TCP is a stream: a request split over several writes and two requests in
// one write each arrive whole, and a CRLF ping between messages gets its
// pong (RFC 5626 3.5.1).
func TestTCPFraming(t *testing.T) {
	a, b := imsnet.Pipe()
	ueStack, err := imsnet.New(a, imsnet.Config{Addr: ueAddr, MTU: 1400})
	if err != nil {
		t.Fatal(err)
	}
	netStack, err := imsnet.New(b, imsnet.Config{Addr: netAddr, MTU: 1400})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ueStack.Close(); netStack.Close() })
	ue := newSide(t, ueStack, ueAddr, nil)
	listen(t, ue, 5102)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn, err := netStack.DialTCP(ctx, 5103, netip.AddrPortFrom(ueAddr, 5102))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()

	if _, err := conn.Write([]byte("\r\n\r\n")); err != nil {
		t.Fatal(err)
	}
	conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	pong := make([]byte, 2)
	if _, err := io.ReadFull(conn, pong); err != nil || string(pong) != "\r\n" {
		t.Fatalf("pong %q, %v", pong, err)
	}

	m := rawMessage(30)
	for _, piece := range []string{m[:10], m[10 : len(m)-15], m[len(m)-15:]} {
		if _, err := conn.Write([]byte(piece)); err != nil {
			t.Fatal(err)
		}
		time.Sleep(20 * time.Millisecond)
	}
	if req := received(t, ue); len(req.Body()) != 30 {
		t.Fatalf("split request body %d bytes", len(req.Body()))
	}

	if _, err := conn.Write([]byte(rawMessage(5) + rawMessage(7))); err != nil {
		t.Fatal(err)
	}
	// sipgo hands each request to its own goroutine, so the two may reach
	// the handler in either order; each must still arrive whole.
	first, second := received(t, ue), received(t, ue)
	sizes := []int{len(first.Body()), len(second.Body())}
	slices.Sort(sizes)
	if sizes[0] != 5 || sizes[1] != 7 {
		t.Fatalf("bodies %d and %d bytes", len(first.Body()), len(second.Body()))
	}
}

// A detour sends what leaves a port from another one, elsewhere if it says
// so; the last one set counts.
func TestDivert(t *testing.T) {
	ue, network := pair(t)
	listen(t, network, 5100, 5102)
	via := func(from, port uint16) sipnet.Detour {
		return func(b []byte, to netip.AddrPort) (uint16, netip.AddrPort) {
			if !bytes.HasPrefix(b, []byte("SIP/2.0 200")) || to.Port() != 5100 {
				t.Errorf("%.20q to %v", b, to)
			}
			return from, netip.AddrPortFrom(to.Addr(), port)
		}
	}
	if err := ue.ep.Divert(31100, via(0, 5100)); err == nil {
		t.Fatal("a port nobody listens on diverted")
	}
	listen(t, ue, 31000, 31001, 31100)
	for _, c := range []struct {
		from, port uint16
		want       uint16
	}{{0, 5100, 31100}, {31000, 5102, 31000}, {31001, 5102, 31001}} {
		if err := ue.ep.Divert(31100, via(c.from, c.port)); err != nil {
			t.Fatal(err)
		}
		res := send(t, network, request(sip.MESSAGE, ueAddr, 10), sipnet.Ports{UDP: 5100, Via: 5102}, netip.AddrPortFrom(ueAddr, 31100))
		if from, _ := sipnet.Source(res); from != netip.AddrPortFrom(ueAddr, c.want) {
			t.Fatalf("answer from %v, want port %d", from, c.want)
		}
	}
}

func TestLongAnswerOverUDP(t *testing.T) {
	ue, network := pair(t)
	listen(t, ue, 5100)
	listen(t, network, 5060)
	network.server.OnOptions(func(req *sip.Request, tx sip.ServerTransaction) {
		tx.Respond(sip.NewResponseFromRequest(req, 200, "OK", bytes.Repeat([]byte("y"), 4000)))
	})
	res := send(t, ue, request(sip.OPTIONS, netAddr, 0), sipnet.Ports{UDP: 5100, Via: 5100}, netip.AddrPortFrom(netAddr, 5060))
	if len(res.Body()) != 4000 {
		t.Fatalf("%d bytes", len(res.Body()))
	}
}

func TestParamNames(t *testing.T) {
	na, err := sipnet.ParseNameAddr(`<sip:a@b.example>; Expires=30;+SIP.Instance="<urn:x>"`)
	if err != nil {
		t.Fatal(err)
	}
	if v, ok := na.Param("expires"); !ok || v != "30" {
		t.Errorf("expires %q in %v", v, na.Params)
	}
	if v, ok := na.Param("+sip.instance"); !ok || v != "<urn:x>" {
		t.Errorf("instance %q", v)
	}
	if _, ok := na.Param("q"); ok {
		t.Error("q found")
	}
}
