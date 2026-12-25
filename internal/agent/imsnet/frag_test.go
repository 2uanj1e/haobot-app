package imsnet

import (
	"bytes"
	"encoding/binary"
	"maps"
	"net"
	"net/netip"
	"sync"
	"testing"
	"time"
)

func TestReassemble(t *testing.T) {
	data := make([]byte, 3000)
	for i := range data {
		data[i] = byte(i * 7)
	}
	pkt := udpPacket(netip.AddrPortFrom(pcAddr, 5100), netip.AddrPortFrom(ueAddr, 31100), data)
	cut := func() [][]byte { return split(pkt, 1280, 7) }
	if f := cut(); len(f) != 3 || len(f[0]) > 1280 || len(split(pkt, len(pkt), 7)) != 1 {
		t.Fatalf("%d fragments", len(f))
	}
	for name, c := range map[string]struct {
		order []int
		spoil func(f [][]byte)
		whole bool
		fails bool
	}{
		"in order":       {order: []int{0, 1, 2}, whole: true},
		"last first":     {order: []int{2, 0, 1}, whole: true},
		"middle last":    {order: []int{0, 2, 1}, whole: true},
		"one twice":      {order: []int{0, 0, 1, 1, 2}, whole: true},
		"one missing":    {order: []int{0, 2, 2}},
		"another packet": {order: []int{0, 1, 2}, spoil: func(f [][]byte) { f[1][47]++ }},
		"overlapping":    {order: []int{0, 1, 2}, spoil: func(f [][]byte) { binary.BigEndian.PutUint16(f[1][42:], 1224|1) }, fails: true},
		"past the end":   {order: []int{2, 1, 0}, spoil: func(f [][]byte) { binary.BigEndian.PutUint16(f[1][42:], 8000|1) }, fails: true},
		"two ends":       {order: []int{2, 1, 0}, spoil: func(f [][]byte) { binary.BigEndian.PutUint16(f[1][42:], 1232) }, fails: true},
		"cut short":      {order: []int{0}, spoil: func(f [][]byte) { f[0] = f[0][:1000] }, fails: true},
	} {
		f := cut()
		if c.spoil != nil {
			c.spoil(f)
		}
		var r reassembler
		var got []byte
		var failed bool
		for _, i := range c.order {
			b, err := r.add(f[i])
			failed = failed || err != nil
			if b != nil {
				got = b
			}
		}
		if (got != nil) != c.whole || failed != c.fails || c.whole && (!bytes.Equal(got, pkt) || len(r.waiting) != 0) {
			t.Errorf("%s: whole %v, failed %v, %d waiting", name, got != nil, failed, len(r.waiting))
		}
	}
}

func TestReassembleGivesUp(t *testing.T) {
	pkt := udpPacket(netip.AddrPortFrom(pcAddr, 5100), netip.AddrPortFrom(ueAddr, 31100), make([]byte, 2000))
	var r reassembler
	for id := range uint32(maxPartial + 3) {
		r.add(split(pkt, 1280, id)[0])
	}
	if len(r.waiting) != maxPartial || r.lost != 3 {
		t.Fatalf("%d waiting, %d lost", len(r.waiting), r.lost)
	}
	if b, _ := r.add(split(pkt, 1280, 3)[1]); b == nil {
		t.Fatal("a newer packet was given up")
	}
	for _, p := range r.waiting {
		p.since = p.since.Add(-2 * partialLife)
	}
	r.add(split(pkt, 1280, 99)[0])
	if len(r.waiting) != 1 || r.lost != 3+maxPartial-1 {
		t.Fatalf("%d waiting, %d lost", len(r.waiting), r.lost)
	}
	// A fragment header on a packet that is whole (RFC 6946).
	one := split(pkt, 1280, 5)[1]
	binary.BigEndian.PutUint16(one[42:], 0)
	if b, err := r.add(one); err != nil || b == nil || b[6] != protoUDP {
		t.Fatalf("atomic fragment: %v", err)
	}
}

// wire keeps the headers of what a stack puts on the link.
type wire struct {
	*PipeEnd
	mu   sync.Mutex
	sent [][]byte
}

func (w *wire) WritePacket(p []byte) error {
	w.mu.Lock()
	w.sent = append(w.sent, bytes.Clone(p[:48]))
	w.mu.Unlock()
	return w.PipeEnd.WritePacket(p)
}

// Datagrams too long for one packet are protected whole and split after,
// both ways: nothing of them is on the link in the clear.
func TestLongDatagramsOverESP(t *testing.T) {
	a, b := Pipe()
	link := &wire{PipeEnd: a}
	ue, err := New(link, Config{Addr: ueAddr, MTU: 1400})
	if err != nil {
		t.Fatal(err)
	}
	defer ue.Close()
	pc, err := New(b, Config{Addr: pcAddr, MTU: 1400})
	if err != nil {
		t.Fatal(err)
	}
	defer pc.Close()
	protect(t, ue, pc, 31000, 31100, 5100, 5102)
	pcUDP, err := pc.ListenUDP(5100)
	if err != nil {
		t.Fatal(err)
	}
	ueUDP, err := ue.ListenUDP(31100)
	if err != nil {
		t.Fatal(err)
	}
	for _, size := range []int{1330, 1400, 5000} {
		data := bytes.Repeat([]byte{byte(size), 1, 2}, size/3)
		buf := make([]byte, 9000)
		pcUDP.WriteTo(data, net.UDPAddrFromAddrPort(netip.AddrPortFrom(ueAddr, 31100)))
		ueUDP.SetReadDeadline(time.Now().Add(3 * time.Second))
		n, from, err := ueUDP.ReadFrom(buf)
		if err != nil || !bytes.Equal(buf[:n], data) {
			t.Fatalf("%d bytes in: %d, %v; dropped %v", size, n, err, ue.Drops())
		}
		ueUDP.WriteTo(buf[:n], from)
		pcUDP.SetReadDeadline(time.Now().Add(3 * time.Second))
		if n, _, err = pcUDP.ReadFrom(buf); err != nil || !bytes.Equal(buf[:n], data) {
			t.Fatalf("%d bytes out: %d, %v; dropped %v", size, n, err, pc.Drops())
		}
	}
	link.mu.Lock()
	defer link.mu.Unlock()
	fragments, ids := 0, map[uint32]bool{}
	for _, p := range link.sent {
		if int(binary.BigEndian.Uint16(p[4:]))+ipv6Header > 1400 {
			t.Fatal("a packet longer than the MTU")
		}
		if p[6] == protoFragment {
			fragments++
			ids[binary.BigEndian.Uint32(p[44:])] = true
		}
		if carries := map[bool]byte{true: p[40], false: p[6]}[p[6] == protoFragment]; carries != protoESP && carries != 58 {
			t.Fatalf("protocol %d in the clear", carries)
		}
	}
	if fragments != 2+2+4 || len(ids) != 3 {
		t.Fatalf("%d fragments of %d packets", fragments, len(ids))
	}
}

// The ways to reach a protected port without ESP.
func TestNoWayAroundESP(t *testing.T) {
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
	from, to := netip.AddrPortFrom(pcAddr, 5100), netip.AddrPortFrom(ueAddr, 31100)
	behind := func(pkt []byte) []byte { // an empty destination options header
		opts := []byte{pkt[6], 0, 1, 4, 0, 0, 0, 0}
		return whole(pkt[:ipv6Header], 60, opts, pkt[ipv6Header:])
	}
	long := udpPacket(from, to, make([]byte, 2000))
	sealed, err := pc.SADB().Outbound(udpPacket(from, to, []byte("hidden")))
	if err != nil {
		t.Fatal(err)
	}
	send := func(pkts ...[]byte) {
		for _, p := range pkts {
			b.WritePacket(p)
		}
	}
	send(split(long, 1280, 1)...)                             // in fragments
	send(behind(udpPacket(from, to, []byte("x"))))            // behind another header
	send(split(behind(long), 1280, 2)...)                     // both
	send(behind(sealed))                                      // not looked for there
	send(behind(split(long, 1280, 3)[0]))                     // nor here
	send(split(udpPacket(from, to, long[:1500]), 1280, 4)[0]) // never whole
	// gVisor skips a header it calls experimental, so any other is refused.
	others := 0
	for next := range 256 {
		switch byte(next) {
		case protoTCP, protoUDP, protoESP, protoICMPv6, protoNone, protoFragment, 0, 43, 60:
			continue
		}
		pkt := udpPacket(from, to, []byte("x"))
		opts := []byte{protoUDP, 0, 1, 4, 0, 0, 0, 0}
		send(whole(pkt[:ipv6Header], byte(next), opts, pkt[ipv6Header:]))
		others++
	}
	want := map[string]int{ErrUnprotected.Error(): 3, errProtocol.Error(): 2 + others, "IPv6 分片没有收齐": 1}
	dropsAre(t, ue, want)
}

func dropsAre(t *testing.T, st *Stack, want map[string]int) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for !maps.Equal(st.Drops(), want) {
		if time.Now().After(deadline) {
			t.Fatalf("dropped %v, want %v", st.Drops(), want)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// A packet from a protected port that no SA covers is dropped and counted.
func TestDropsCounted(t *testing.T) {
	ue, pc, _ := newPair(t)
	protect(t, ue, pc, 31000, 31100, 5100, 5102)
	if d := ue.Drops(); len(d) != 0 {
		t.Fatalf("dropped %v", d)
	}
	u, err := ue.ListenUDP(31100)
	if err != nil {
		t.Fatal(err)
	}
	u.WriteTo([]byte("x"), net.UDPAddrFromAddrPort(netip.AddrPortFrom(pcAddr, 5102)))
	dropsAre(t, ue, map[string]int{ErrNoSA.Error(): 1})
}
