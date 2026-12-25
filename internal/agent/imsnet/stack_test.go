package imsnet

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"net/netip"
	"sync/atomic"
	"testing"
	"time"
)

// tap counts what the UE puts on the link.
type tap struct {
	*PipeEnd
	esp, plain atomic.Int32
	cut        atomic.Bool // drops everything
}

func (t *tap) WritePacket(p []byte) error {
	if t.cut.Load() {
		return nil
	}
	if len(p) > 6 {
		switch p[6] {
		case protoESP:
			t.esp.Add(1)
		case protoTCP, protoUDP:
			t.plain.Add(1)
		}
	}
	return t.PipeEnd.WritePacket(p)
}

// protect installs the four SAs of one registration on both stacks: UE
// client port uc to P-CSCF server port ps, and P-CSCF client port pc to UE
// server port us.
func protect(t *testing.T, ue, pc *Stack, uc, us, pcPort, ps uint16) {
	t.Helper()
	ak, ek := ESPKeys(testCK, testIK, HMACSHA196, EncAESCBC)
	u := func(p uint16) netip.AddrPort { return netip.AddrPortFrom(ue.Addr(), p) }
	p := func(p uint16) netip.AddrPort { return netip.AddrPortFrom(pc.Addr(), p) }
	sa := func(spi uint32, in bool, local, remote netip.AddrPort) SA {
		return SA{SPI: spi, Inbound: in, Local: local, Remote: remote, Auth: HMACSHA196, Enc: EncAESCBC, AuthKey: ak, EncKey: ek}
	}
	for _, x := range []struct {
		db *SADB
		sa SA
	}{
		{ue.SADB(), sa(0x2002, false, u(uc), p(ps))}, // to ps: P-CSCF's spi-s
		{pc.SADB(), sa(0x2002, true, p(ps), u(uc))},
		{pc.SADB(), sa(0x1001, false, p(ps), u(uc))}, // from ps: UE's spi-c
		{ue.SADB(), sa(0x1001, true, u(uc), p(ps))},
		{ue.SADB(), sa(0x2001, false, u(us), p(pcPort))}, // to pc: P-CSCF's spi-c
		{pc.SADB(), sa(0x2001, true, p(pcPort), u(us))},
		{pc.SADB(), sa(0x1002, false, p(pcPort), u(us))}, // from pc: UE's spi-s
		{ue.SADB(), sa(0x1002, true, u(us), p(pcPort))},
	} {
		if err := x.db.Add(x.sa); err != nil {
			t.Fatal(err)
		}
	}
}

func newPair(t *testing.T) (*Stack, *Stack, *tap) {
	t.Helper()
	a, b := Pipe()
	tp := &tap{PipeEnd: a}
	ue, err := New(tp, Config{Addr: ueAddr, MTU: 1400})
	if err != nil {
		t.Fatal(err)
	}
	pc, err := New(b, Config{Addr: pcAddr, MTU: 1400})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ue.Close(); pc.Close() })
	return ue, pc, tp
}

func TestStackTCPAndUDPOverESP(t *testing.T) {
	ue, pc, tp := newPair(t)
	protect(t, ue, pc, 31000, 31100, 5100, 5102)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	ln, err := pc.ListenTCP(5102)
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		io.Copy(c, c)
		c.Close()
	}()
	conn, err := ue.DialTCP(ctx, 31000, netip.AddrPortFrom(pcAddr, 5102))
	if err != nil {
		t.Fatal(err)
	}
	data := bytes.Repeat([]byte("0123456789"), 1024)
	go conn.Write(data)
	got := make([]byte, len(data))
	conn.SetReadDeadline(time.Now().Add(10 * time.Second))
	if _, err := io.ReadFull(conn, got); err != nil || !bytes.Equal(got, data) {
		t.Fatalf("TCP echo: %v", err)
	}
	conn.Close()

	pcUDP, err := pc.ListenUDP(5100)
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		buf := make([]byte, 2000)
		n, from, err := pcUDP.ReadFrom(buf)
		if err == nil {
			pcUDP.WriteTo(buf[:n], from)
		}
	}()
	ueUDP, err := ue.ListenUDP(31100)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ueUDP.WriteTo([]byte("ping"), net.UDPAddrFromAddrPort(netip.AddrPortFrom(pcAddr, 5100))); err != nil {
		t.Fatal(err)
	}
	ueUDP.SetReadDeadline(time.Now().Add(5 * time.Second))
	buf := make([]byte, 100)
	n, from, err := ueUDP.ReadFrom(buf)
	if err != nil || string(buf[:n]) != "ping" || from.(*net.UDPAddr).Port != 5100 {
		t.Fatalf("UDP echo: %q from %v, %v", buf[:n], from, err)
	}
	if tp.plain.Load() != 0 || tp.esp.Load() == 0 {
		t.Fatalf("UE sent %d plain and %d ESP packets", tp.plain.Load(), tp.esp.Load())
	}
}

func TestDialFromListeningPort(t *testing.T) {
	ue, pc, _ := newPair(t)
	if _, err := ue.ListenTCP(31000); err != nil {
		t.Fatal(err)
	}
	ln, err := pc.ListenTCP(5060)
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		if c, err := ln.Accept(); err == nil {
			c.Write([]byte("hi"))
			c.Close()
		}
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn, err := ue.DialTCP(ctx, 31000, netip.AddrPortFrom(pcAddr, 5060))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	b, _ := io.ReadAll(conn)
	if string(b) != "hi" {
		t.Fatalf("read %q", b)
	}
	if conn.LocalAddr().(*net.TCPAddr).Port != 31000 {
		t.Fatalf("local %v", conn.LocalAddr())
	}
}

func TestPlainToProtectedPortDropped(t *testing.T) {
	a, b := Pipe()
	ue, err := New(a, Config{Addr: ueAddr, MTU: 1400})
	if err != nil {
		t.Fatal(err)
	}
	defer ue.Close()
	pcEnd, _ := Pipe()
	pc, err := New(pcEnd, Config{Addr: pcAddr, MTU: 1400})
	if err != nil {
		t.Fatal(err)
	}
	defer pc.Close()
	protect(t, ue, pc, 31000, 31100, 5100, 5102)
	ueUDP, _ := ue.ListenUDP(31000)
	b.WritePacket(udpPacket(netip.AddrPortFrom(pcAddr, 5102), netip.AddrPortFrom(ueAddr, 31000), []byte("spoof")))
	ueUDP.SetReadDeadline(time.Now().Add(300 * time.Millisecond))
	if n, _, err := ueUDP.ReadFrom(make([]byte, 100)); err == nil {
		t.Fatalf("UE accepted %d unprotected bytes", n)
	}
	dropsAre(t, ue, map[string]int{ErrUnprotected.Error(): 1})
}

// Once its SAs are gone a port sends nothing in the clear: TCP goes on
// sending what was never acknowledged. New SAs open it again.
func TestRetiredPortStaysQuiet(t *testing.T) {
	ue, pc, tp := newPair(t)
	protect(t, ue, pc, 31000, 31100, 5100, 5102)
	ln, err := pc.ListenTCP(5102)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn, err := ue.DialTCP(ctx, 31000, netip.AddrPortFrom(pcAddr, 5102))
	if err != nil {
		t.Fatal(err)
	}
	pc.SADB().Remove(0x2002, true) // the P-CSCF hears no more
	conn.Write([]byte("REGISTER sip:secret"))
	ue.SADB().Remove(0x2002, false)
	ue.SADB().Remove(0x1001, true)
	conn.Close()
	time.Sleep(700 * time.Millisecond) // TCP tries again after 200 ms
	if n := tp.plain.Load(); n != 0 {
		t.Fatalf("%d packets in the clear", n)
	}
	if d := ue.Drops(); len(d) != 0 { // nothing to report
		t.Fatalf("dropped %v", d)
	}
	db := NewSADB()
	src, dst := netip.AddrPortFrom(ueAddr, 31000), netip.AddrPortFrom(pcAddr, 5102)
	ak, ek := ESPKeys(testCK, testIK, HMACSHA196, EncAESCBC)
	sa := SA{SPI: 1, Local: src, Remote: dst, Auth: HMACSHA196, Enc: EncAESCBC, AuthKey: ak, EncKey: ek}
	pkt := udpPacket(src, dst, []byte("x"))
	for _, c := range []struct {
		do   func()
		want byte // next header, or 0 for nothing
	}{
		{func() {}, protoUDP},
		{func() { db.Add(sa) }, protoESP},
		{func() { db.Remove(1, false) }, 0},
		{func() { db.Add(sa) }, protoESP},
		{func() { db.Remove(1, false); db.retired[flow{src, dst}] = time.Now().Add(-2 * retiredFor) }, protoUDP},
	} {
		c.do()
		got, err := db.Outbound(pkt)
		if err != nil || (got == nil) != (c.want == 0) || got != nil && got[6] != c.want {
			t.Fatalf("want protocol %d: %v, %v", c.want, got, err)
		}
	}
	// While the port has other SAs, only what is left over is let go quietly.
	next := sa
	next.SPI, next.Remote = 2, netip.AddrPortFrom(pcAddr, 5104)
	db.Add(sa)
	db.Add(next)
	db.Remove(1, false)
	if got, err := db.Outbound(pkt); got != nil || err != nil {
		t.Fatalf("left over: %v, %v", got, err)
	}
	if got, err := db.Outbound(udpPacket(src, netip.AddrPortFrom(pcAddr, 5106), []byte("x"))); got != nil || !errors.Is(err, ErrNoSA) {
		t.Fatalf("to a port with no SA: %v, %v", got, err)
	}
	if got, _ := db.Outbound(udpPacket(src, next.Remote, []byte("x"))); got == nil || got[6] != protoESP {
		t.Fatalf("over the other SA: %v", got)
	}
}

// A connection stays while the other end answers, however idle, and ends by
// itself once it does not, with nothing sent or with data on the way.
func TestDeadConnectionEnds(t *testing.T) {
	for _, sending := range []bool{false, true} {
		a, b := Pipe()
		tp := &tap{PipeEnd: a}
		ue, err := New(tp, Config{Addr: ueAddr, MTU: 1400, KeepAlive: 400 * time.Millisecond})
		if err != nil {
			t.Fatal(err)
		}
		defer ue.Close()
		pc, err := New(b, Config{Addr: pcAddr, MTU: 1400})
		if err != nil {
			t.Fatal(err)
		}
		defer pc.Close()
		ln, err := pc.ListenTCP(5102)
		if err != nil {
			t.Fatal(err)
		}
		go func() {
			if c, err := ln.Accept(); err == nil {
				io.Copy(io.Discard, c)
			}
		}()
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		conn, err := ue.DialTCP(ctx, 31000, netip.AddrPortFrom(pcAddr, 5102))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := conn.Write([]byte("hello")); err != nil { // the clock starts with the first answer
			t.Fatal(err)
		}
		ended := make(chan error, 1)
		go func() {
			_, err := conn.Read(make([]byte, 1))
			ended <- err
		}()
		select {
		case err := <-ended:
			t.Fatalf("idle connection ended: %v", err)
		case <-time.After(1500 * time.Millisecond):
		}
		tp.cut.Store(true)
		if sending {
			if _, err := conn.Write([]byte("hello")); err != nil {
				t.Fatal(err)
			}
		}
		select {
		case <-ended:
		case <-time.After(5 * time.Second):
			t.Fatalf("dead connection still open (sending %v)", sending)
		}
	}
}

// brokenLink takes no packets.
type brokenLink struct{ *PipeEnd }

func (brokenLink) WritePacket([]byte) error { return errors.New("write to [fd8a:1::1]: broken") }

func TestLinkFailureCounted(t *testing.T) {
	a, _ := Pipe()
	st, err := New(brokenLink{a}, Config{Addr: ueAddr, MTU: 1400})
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	u, err := st.ListenUDP(31000)
	if err != nil {
		t.Fatal(err)
	}
	u.WriteTo(make([]byte, 3000), net.UDPAddrFromAddrPort(netip.AddrPortFrom(pcAddr, 5100)))
	dropsAre(t, st, map[string]int{errLink.Error(): 1}) // one packet, though in pieces
}

func TestCloseStops(t *testing.T) {
	a, _ := Pipe()
	st, err := New(a, Config{Addr: ueAddr, MTU: 1400})
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { st.Close(); close(done) }()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("Close hangs")
	}
	if _, err := New(nil, Config{Addr: netip.MustParseAddr("192.0.2.1")}); err == nil {
		t.Fatal("IPv4 accepted")
	}
}

func TestAddressesSurviveClose(t *testing.T) {
	a, b := Pipe()
	ue, err := New(a, Config{Addr: netip.MustParseAddr("fd8a:2::1"), MTU: 1400})
	if err != nil {
		t.Fatal(err)
	}
	defer ue.Close()
	pcscf, err := New(b, Config{Addr: netip.MustParseAddr("fd8a:1::1"), MTU: 1400})
	if err != nil {
		t.Fatal(err)
	}
	defer pcscf.Close()

	l, err := pcscf.ListenTCP(5060)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	accepted := make(chan net.Conn, 1)
	go func() {
		c, _ := l.Accept()
		accepted <- c
	}()
	c, err := ue.DialTCP(context.Background(), 5100, netip.MustParseAddrPort("[fd8a:1::1]:5060"))
	if err != nil {
		t.Fatal(err)
	}
	server := <-accepted
	u, err := ue.ListenUDP(5102)
	if err != nil {
		t.Fatal(err)
	}
	for _, x := range []interface{ Close() error }{c, server, u} {
		x.Close()
	}
	if _, _, err := u.ReadFrom(make([]byte, 16)); !errors.Is(err, net.ErrClosed) {
		t.Fatalf("read after close: %v", err)
	}
	if c.LocalAddr().String() != "[fd8a:2::1]:5100" || c.RemoteAddr().String() != "[fd8a:1::1]:5060" ||
		server.RemoteAddr().String() != "[fd8a:2::1]:5100" || u.LocalAddr().String() != "[fd8a:2::1]:5102" {
		t.Fatalf("after close: %v %v %v %v", c.LocalAddr(), c.RemoteAddr(), server.RemoteAddr(), u.LocalAddr())
	}
}
