package qmi_test

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"net/netip"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/f0rmatting/haobot/internal/agent/qmi"
	"github.com/f0rmatting/haobot/internal/agent/qmi/qmitest"
)

var simSettings = qmitest.Settings{
	Addr:    netip.MustParsePrefix("fd8a:2::5/64"),
	Gateway: netip.MustParseAddr("fd8a:2::ffff"),
	MTU:     1400,
}

func accept(string) (qmitest.Settings, error) { return simSettings, nil }

func start(t *testing.T, port *qmitest.Port) *qmi.DataSession {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	s, err := qmi.StartData(ctx, port, "ims", 0)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func stop(t *testing.T, s *qmi.DataSession) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := s.Stop(ctx); err != nil {
		t.Fatal(err)
	}
}

func TestStartDataSendsProfile(t *testing.T) {
	for _, profile := range []uint8{qmi.IMSProfile, 0} {
		port := qmitest.NewPort(accept)
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		s, err := qmi.StartData(ctx, port, "ims", profile)
		cancel()
		if err != nil {
			t.Fatal(err)
		}
		if got := port.StartProfile(); got != profile {
			t.Fatalf("profile %d sent as %d", profile, got)
		}
		stop(t, s)
		port.Close()
	}
}

func TestStartData(t *testing.T) {
	port := qmitest.NewPort(accept)
	defer port.Close()
	s := start(t, port)
	if s.Addr != simSettings.Addr || s.MTU != 1400 || s.Gateway != simSettings.Gateway {
		t.Fatalf("session = %+v", s)
	}
	format, _ := port.Find(0x1A, 0x0020)
	if v, _ := format.TLV(0x11); !bytes.Equal(v, []byte{2, 0, 0, 0}) {
		t.Fatalf("link layer = %x", v)
	}
	req, _ := port.Find(0x01, 0x0020)
	if apn, _ := req.TLV(0x14); string(apn) != "ims" {
		t.Fatalf("APN = %q", apn)
	}
	if fam, _ := req.TLV(0x19); !bytes.Equal(fam, []byte{6}) {
		t.Fatalf("family = %x", fam)
	}
	if !port.Connected() {
		t.Fatal("port not connected")
	}

	stop(t, s)
	end, ok := port.Find(0x01, 0x0021)
	if !ok {
		t.Fatal("no Stop Network")
	}
	if v, _ := end.TLV(0x01); binary.LittleEndian.Uint32(v) != 0x8000_0001 {
		t.Fatalf("stop handle = %x", v)
	}
	if port.Connected() || port.OpenClients() != 0 {
		t.Fatalf("after stop: connected %v, %d client ids still held", port.Connected(), port.OpenClients())
	}
	select {
	case <-s.Down():
		t.Fatal("Stop closed Down")
	default:
	}
}

func TestStartDataReportsPCSCF(t *testing.T) {
	want := netip.MustParseAddr("fd8a:1::1")
	port := qmitest.NewPort(func(string) (qmitest.Settings, error) {
		s := simSettings
		s.PCSCF = []netip.Addr{netip.MustParseAddr("10.0.0.1"), want}
		return s, nil
	})
	defer port.Close()
	s := start(t, port)
	defer stop(t, s)
	if s.PCSCFErr != nil || len(s.PCSCF) != 1 || s.PCSCF[0] != want {
		t.Fatalf("PCSCF = %v, %v", s.PCSCF, s.PCSCFErr)
	}

	plain := qmitest.NewPort(accept)
	defer plain.Close()
	s2 := start(t, plain)
	defer stop(t, s2)
	if s2.PCSCFErr != nil || len(s2.PCSCF) != 0 {
		t.Fatalf("no P-CSCF: %v, %v", s2.PCSCF, s2.PCSCFErr)
	}
}

func TestStartDataCallEndReason(t *testing.T) {
	port := qmitest.NewPort(func(string) (qmitest.Settings, error) { return qmitest.Settings{}, &qmitest.Refused{Reason: 14} })
	defer port.Close()
	_, err := qmi.StartData(context.Background(), port, "ims", 0)
	if err == nil || !strings.Contains(err.Error(), "结束原因 14") {
		t.Fatalf("err = %v", err)
	}
	if port.OpenClients() != 0 {
		t.Fatalf("%d client ids held after failure", port.OpenClients())
	}
}

func TestDataSessionDown(t *testing.T) {
	port := qmitest.NewPort(accept)
	defer port.Close()
	s := start(t, port)
	defer s.Stop(context.Background())
	port.Disconnect()
	select {
	case <-s.Down():
	case <-time.After(2 * time.Second):
		t.Fatal("Down not closed")
	}
}

func TestDownWhenLinkCloses(t *testing.T) {
	port := qmitest.NewPort(accept)
	s := start(t, port)
	port.Close()
	select {
	case <-s.Down():
	case <-time.After(2 * time.Second):
		t.Fatal("Down not closed")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	s.Stop(ctx) // the module is gone; Stop must still come back
	if ctx.Err() != nil {
		t.Fatal("Stop waited for the whole deadline")
	}
}

// A new session must start on the same link after the last one stopped or
// went down: the data connection is brought up again on the open port.
func TestRestartOnSameLink(t *testing.T) {
	port := qmitest.NewPort(accept)
	defer port.Close()
	stop(t, start(t, port))

	s := start(t, port)
	port.Disconnect()
	<-s.Down()
	stop(t, s)

	s = start(t, port)
	defer stop(t, s)
	if !port.Connected() || s.Addr != simSettings.Addr {
		t.Fatalf("third session: connected %v, %+v", port.Connected(), s)
	}
}

func TestStartDataGivesUpWhenModuleSilent(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
		defer cancel()
		began := time.Now()
		_, err := qmi.StartData(ctx, silentLink{}, "ims", 0)
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("err = %v", err)
		}
		if waited := time.Since(began); waited > 11*time.Second {
			t.Fatalf("StartData waited %v", waited)
		}
	})
}

func TestDataPath(t *testing.T) {
	port := qmitest.NewPort(accept)
	defer port.Close()
	up := make(chan []byte, 1)
	port.SetUplink(func(b []byte) { up <- b })
	s := start(t, port)
	defer stop(t, s)

	if err := port.WritePacket([]byte{0x60, 1}); err != nil {
		t.Fatal(err)
	}
	if got := <-up; !bytes.Equal(got, []byte{0x60, 1}) {
		t.Fatalf("uplink got %x", got)
	}
	if !port.Deliver([]byte{0x60, 2}) {
		t.Fatal("Deliver dropped the packet")
	}
	b := make([]byte, 64)
	n, err := port.ReadPacket(b)
	if err != nil || !bytes.Equal(b[:n], []byte{0x60, 2}) {
		t.Fatalf("ReadPacket = %x, %v", b[:n], err)
	}
}

// silentLink accepts every control message and never answers.
type silentLink struct{}

func (silentLink) WriteControl([]byte) error { return nil }
func (silentLink) ReadControl(ctx context.Context) ([]byte, error) {
	<-ctx.Done()
	return nil, ctx.Err()
}
func (silentLink) ReadPacket([]byte) (int, error) { return 0, qmi.ErrClosed }
func (silentLink) WritePacket([]byte) error       { return qmi.ErrClosed }
func (silentLink) Close() error                   { return nil }

func TestPing(t *testing.T) {
	port := qmitest.NewPort(accept)
	defer port.Close()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := qmi.Ping(ctx, port); err != nil {
		t.Fatal(err)
	}
	if _, ok := port.Find(0x00, 0x0021); !ok {
		t.Fatal("no Get Version Info")
	}
	// The port still starts a connection afterwards.
	stop(t, start(t, port))

	short, cancel2 := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel2()
	if err := qmi.Ping(short, silentLink{}); err == nil || !strings.Contains(err.Error(), "没有回应") {
		t.Fatalf("silent port: %v", err)
	}
}
