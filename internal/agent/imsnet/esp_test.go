package imsnet

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha1"
	"encoding/binary"
	"errors"
	"net/netip"
	"testing"
)

var (
	ueAddr = netip.MustParseAddr("fd8a:2::5")
	pcAddr = netip.MustParseAddr("fd8a:1::1")
	testCK = bytes.Repeat([]byte{0xC1}, 16)
	testIK = bytes.Repeat([]byte{0x1C}, 16)
)

// udpPacket builds an IPv6/UDP packet. The checksum is left zero: these
// tests only look at ESP.
func udpPacket(src, dst netip.AddrPort, payload []byte) []byte {
	p := make([]byte, ipv6Header+8+len(payload))
	p[0] = 0x60
	binary.BigEndian.PutUint16(p[4:], uint16(8+len(payload)))
	p[6], p[7] = protoUDP, 64
	s, d := src.Addr().As16(), dst.Addr().As16()
	copy(p[8:], s[:])
	copy(p[24:], d[:])
	binary.BigEndian.PutUint16(p[40:], src.Port())
	binary.BigEndian.PutUint16(p[42:], dst.Port())
	binary.BigEndian.PutUint16(p[44:], uint16(8+len(payload)))
	copy(p[48:], payload)
	return p
}

// pair returns the UE's outbound SA database and the P-CSCF's inbound one
// for UE port 31000 to P-CSCF port 5102.
func pair(t *testing.T, a AuthAlg, e EncAlg) (ue, pc *SADB, src, dst netip.AddrPort) {
	t.Helper()
	src, dst = netip.AddrPortFrom(ueAddr, 31000), netip.AddrPortFrom(pcAddr, 5102)
	ak, ek := ESPKeys(testCK, testIK, a, e)
	ue, pc = NewSADB(), NewSADB()
	if err := ue.Add(SA{SPI: 0x1001, Local: src, Remote: dst, Auth: a, Enc: e, AuthKey: ak, EncKey: ek}); err != nil {
		t.Fatal(err)
	}
	if err := pc.Add(SA{SPI: 0x1001, Inbound: true, Local: dst, Remote: src, Auth: a, Enc: e, AuthKey: ak, EncKey: ek}); err != nil {
		t.Fatal(err)
	}
	return ue, pc, src, dst
}

func TestESPRoundTrip(t *testing.T) {
	for _, a := range []AuthAlg{HMACSHA196, HMACMD596} {
		for _, e := range []EncAlg{EncNull, EncAESCBC} {
			ue, pc, src, dst := pair(t, a, e)
			for _, size := range []int{0, 1, 13, 100, 1200} {
				plain := udpPacket(src, dst, bytes.Repeat([]byte{byte(size)}, size))
				sealed, err := ue.Outbound(plain)
				if err != nil {
					t.Fatal(err)
				}
				if sealed[6] != protoESP {
					t.Fatalf("alg %d/%d: next header %d", a, e, sealed[6])
				}
				got, err := pc.Inbound(sealed)
				if err != nil {
					t.Fatalf("alg %d/%d size %d: %v", a, e, size, err)
				}
				if !bytes.Equal(got, plain) {
					t.Fatalf("alg %d/%d size %d: round trip differs", a, e, size)
				}
			}
		}
	}
}

func TestESPLayoutNullSHA1(t *testing.T) {
	ue, _, src, dst := pair(t, HMACSHA196, EncNull)
	plain := udpPacket(src, dst, []byte("hello"))
	sealed, _ := ue.Outbound(plain)
	if binary.BigEndian.Uint32(sealed[40:]) != 0x1001 || binary.BigEndian.Uint32(sealed[44:]) != 1 {
		t.Fatalf("SPI/seq = %x", sealed[40:48])
	}
	inner := plain[ipv6Header:]
	if !bytes.Equal(sealed[48:48+len(inner)], inner) {
		t.Fatal("payload not in clear at offset 48")
	}
	trailer := sealed[48+len(inner) : len(sealed)-icvLen]
	padLen := (4 - (len(inner)+2)%4) % 4
	if len(trailer) != padLen+2 || int(trailer[padLen]) != padLen || trailer[padLen+1] != protoUDP {
		t.Fatalf("trailer = %x", trailer)
	}
	for i := 0; i < padLen; i++ {
		if trailer[i] != byte(i+1) {
			t.Fatalf("padding = %x", trailer)
		}
	}
	h := hmac.New(sha1.New, append(append([]byte{}, testIK...), 0, 0, 0, 0))
	h.Write(sealed[40 : len(sealed)-icvLen])
	if !bytes.Equal(sealed[len(sealed)-icvLen:], h.Sum(nil)[:icvLen]) {
		t.Fatal("ICV is not HMAC-SHA1(IK||0000) truncated to 12 bytes")
	}
	if int(binary.BigEndian.Uint16(sealed[4:])) != len(sealed)-ipv6Header {
		t.Fatal("payload length not updated")
	}
}

func TestESPRejects(t *testing.T) {
	ue, pc, src, dst := pair(t, HMACSHA196, EncAESCBC)
	sealed, _ := ue.Outbound(udpPacket(src, dst, []byte("x")))

	bad := append([]byte{}, sealed...)
	bad[len(bad)-1] ^= 1
	if _, err := pc.Inbound(bad); !errors.Is(err, ErrBadICV) {
		t.Fatalf("bad ICV: %v", err)
	}
	if _, err := pc.Inbound(sealed); err != nil {
		t.Fatal(err)
	}
	if _, err := pc.Inbound(sealed); !errors.Is(err, ErrReplay) {
		t.Fatalf("replay: %v", err)
	}
	unknown := append([]byte{}, sealed...)
	binary.BigEndian.PutUint32(unknown[40:], 0x9999)
	if _, err := pc.Inbound(unknown); !errors.Is(err, ErrUnknownSPI) {
		t.Fatalf("unknown SPI: %v", err)
	}
	// Out of order within the window is fine; far behind is not.
	var packets [][]byte
	for i := 0; i < 70; i++ {
		p, _ := ue.Outbound(udpPacket(src, dst, []byte("y")))
		packets = append(packets, p)
	}
	if _, err := pc.Inbound(packets[69]); err != nil {
		t.Fatal(err)
	}
	if _, err := pc.Inbound(packets[60]); err != nil {
		t.Fatalf("in window: %v", err)
	}
	if _, err := pc.Inbound(packets[1]); !errors.Is(err, ErrReplay) {
		t.Fatalf("too old: %v", err)
	}
}

func TestESPPlainToProtectedPort(t *testing.T) {
	_, pc, src, dst := pair(t, HMACSHA196, EncNull)
	if _, err := pc.Inbound(udpPacket(src, dst, []byte("plain"))); !errors.Is(err, ErrUnprotected) {
		t.Fatalf("plain to protected port: %v", err)
	}
	rtp := udpPacket(src, netip.AddrPortFrom(pcAddr, 40000), []byte("rtp"))
	got, err := pc.Inbound(rtp)
	if err != nil || !bytes.Equal(got, rtp) {
		t.Fatalf("RTP: %v", err)
	}
}

// A protected port sends nothing in the clear, even to where it has no
// SA; other ports are left alone.
func TestESPNoPlainFromProtectedPort(t *testing.T) {
	ue, _, src, _ := pair(t, HMACSHA196, EncNull)
	if _, err := ue.Outbound(udpPacket(src, netip.AddrPortFrom(pcAddr, 5100), []byte("x"))); !errors.Is(err, ErrNoSA) {
		t.Fatalf("plain from a protected port: %v", err)
	}
	rtp := udpPacket(netip.AddrPortFrom(ueAddr, 40000), netip.AddrPortFrom(pcAddr, 40002), []byte("rtp"))
	if got, err := ue.Outbound(rtp); err != nil || !bytes.Equal(got, rtp) {
		t.Fatalf("RTP: %v", err)
	}
}

func TestESPKeys(t *testing.T) {
	ak, ek := ESPKeys(testCK, testIK, HMACSHA196, EncAESCBC)
	if len(ak) != 20 || !bytes.Equal(ak[:16], testIK) || !bytes.Equal(ak[16:], []byte{0, 0, 0, 0}) {
		t.Fatalf("sha1 key = %x", ak)
	}
	if !bytes.Equal(ek, testCK) {
		t.Fatalf("aes key = %x", ek)
	}
	ak, ek = ESPKeys(testCK, testIK, HMACMD596, EncNull)
	if !bytes.Equal(ak, testIK) || ek != nil {
		t.Fatalf("md5/null = %x %x", ak, ek)
	}
	if a, e, err := ParseAlgs("hmac-sha-1-96", ""); err != nil || a != HMACSHA196 || e != EncNull {
		t.Fatalf("ParseAlgs = %v %v %v", a, e, err)
	}
	if _, _, err := ParseAlgs("des-ede3-cbc", "null"); err == nil {
		t.Fatal("unknown alg accepted")
	}
}
