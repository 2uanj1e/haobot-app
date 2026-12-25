package simmodem_test

import (
	"bytes"
	"context"
	"errors"
	"net/netip"
	"testing"

	"github.com/f0rmatting/haobot/internal/agent/aka"
	"github.com/f0rmatting/haobot/internal/agent/modem"
	"github.com/f0rmatting/haobot/internal/agent/qmi"
	"github.com/f0rmatting/haobot/internal/agent/simmodem"
)

func openSimModem(t *testing.T, h *simmodem.Hub, name string) *modem.Modem {
	t.Helper()
	port, err := h.Open(name)
	if err != nil {
		t.Fatal(err)
	}
	s := modem.NewSession(port)
	t.Cleanup(func() { s.Close() })
	return modem.New(s)
}

func TestSimAuthenticateUSIM(t *testing.T) {
	h := simmodem.NewHub(1)
	m := openSimModem(t, h, "sim0")
	k, opc := h.Device("sim0").SIMKeys()
	rand := [16]byte{1, 2, 3}
	sqn, amf := aka.SQNBytes(0x20), [2]byte{0x80, 0}
	v := aka.Milenage(k, opc, rand, sqn, amf)
	autn := aka.MakeAUTN(sqn, v.AK, amf, v.MACA)
	ctx := context.Background()

	got, err := m.AuthenticateUSIM(ctx, rand, autn)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got.RES, v.RES[:]) || !bytes.Equal(got.CK, v.CK[:]) || !bytes.Equal(got.IK, v.IK[:]) {
		t.Fatalf("result = %x %x %x", got.RES, got.CK, got.IK)
	}

	again, err := m.AuthenticateUSIM(ctx, rand, autn)
	if err != nil || len(again.AUTS) != 14 {
		t.Fatalf("replay = %+v, %v", again, err)
	}
	if n, err := aka.ResyncSQN(k, opc, rand, again.AUTS); err != nil || n != 0x20 {
		t.Fatalf("resync = %x, %v", n, err)
	}

	bad := autn
	bad[9] ^= 0xFF
	if _, err := m.AuthenticateUSIM(ctx, rand, bad); !errors.Is(err, aka.ErrMACFailure) {
		t.Fatalf("bad MAC: err = %v", err)
	}
}

// Reading the card's application list leaves the USIM unselected, as on a
// real EC20: the next AUTHENTICATE selects it again.
func TestAuthenticateAfterReadISIM(t *testing.T) {
	h := simmodem.NewHub(1)
	m := openSimModem(t, h, "sim0")
	ctx := context.Background()
	if first, err := m.TryUSIM(ctx); err != nil || first != 0 {
		t.Fatalf("before = %04X, %v", first, err)
	}
	link, err := h.OpenQMI("sim0")
	if err != nil {
		t.Fatal(err)
	}
	defer link.Close()
	if _, err := qmi.ReadISIM(ctx, link); !errors.Is(err, qmi.ErrNoISIM) {
		t.Fatalf("ReadISIM: %v", err)
	}
	if first, err := m.TryUSIM(ctx); err != nil || first != 0x6985 {
		t.Fatalf("after = %04X, %v", first, err)
	}
	if first, err := m.TryUSIM(ctx); err != nil || first != 0 {
		t.Fatalf("again = %04X, %v", first, err)
	}
}

func TestSimIMSModeAndPCSCF(t *testing.T) {
	h := simmodem.NewHub(1)
	m := openSimModem(t, h, "sim0")
	ctx := context.Background()
	if mode, ready, err := m.IMSMode(ctx); err != nil || mode != 0 || !ready {
		t.Fatalf("default = %d, %v, %v", mode, ready, err)
	}
	if err := m.SetIMSMode(ctx, modem.IMSOff); err != nil {
		t.Fatal(err)
	}
	if mode, ready, err := m.IMSMode(ctx); err != nil || mode != 2 || ready {
		t.Fatalf("after off = %d, %v, %v", mode, ready, err)
	}
	if h.Device("sim0").IMSMode() != 2 {
		t.Fatal("device did not keep the setting")
	}
	got, err := m.PCSCF(ctx, 5)
	if err != nil || len(got) != 1 || got[0] != netip.MustParseAddr("fd8a:1::1") {
		t.Fatalf("PCSCF = %v, %v", got, err)
	}
	if a := h.Device("sim0").UEAddr(); a != netip.MustParseAddr("fd8a:2::1") {
		t.Fatalf("UEAddr = %v", a)
	}
}
