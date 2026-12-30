package simmodem

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/emiago/sipgo/sip"

	"github.com/f0rmatting/haobot/internal/agent/aka"
	"github.com/f0rmatting/haobot/internal/agent/ims"
	"github.com/f0rmatting/haobot/internal/agent/imsnet"
	"github.com/f0rmatting/haobot/internal/agent/qmi"
)

// setSIP is for the whole run: what a test leaves behind still reads these.
var setSIP = sync.OnceFunc(func() {
	// A transaction ends after 64 T1, so T1 leaves room for a slow machine.
	sip.SetTimers(100*time.Millisecond, 160*time.Millisecond, 200*time.Millisecond)
	sip.SetDefaultLogger(slog.New(slog.NewTextHandler(io.Discard, nil)))
})

func qmiHub(t *testing.T, n int) *Hub {
	t.Helper()
	setSIP()
	h := NewHub(n)
	t.Cleanup(func() { h.Close() })
	return h
}

func openQMI(t *testing.T, h *Hub, name string) qmi.Link {
	t.Helper()
	l, err := h.OpenQMI(name)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	return l
}

func startIMS(t *testing.T, l qmi.Link) *qmi.DataSession {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	s, err := qmi.StartData(ctx, l, "ims", 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		s.Stop(ctx)
	})
	return s
}

func TestQMIStartDataOnSim(t *testing.T) {
	h := qmiHub(t, 1)
	h.Device("sim0").setIMSMode("2")
	s := startIMS(t, openQMI(t, h, "sim0"))
	if s.Addr != netip.MustParsePrefix("fd8a:2::1/64") || s.MTU != 1400 {
		t.Fatalf("addr %v MTU %d", s.Addr, s.MTU)
	}
	if h.Core() == nil {
		t.Fatal("no core")
	}
}

func TestQMIRefusesWhileModuleIMSOn(t *testing.T) {
	h := qmiHub(t, 1)
	l := openQMI(t, h, "sim0")
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if _, err := qmi.StartData(ctx, l, "ims", 0); err == nil {
		t.Fatal("ims connection while the module's VoLTE is on")
	}
	h.Device("sim0").setIMSMode("2")
	if _, err := qmi.StartData(ctx, l, "cmnet", 0); err == nil {
		t.Fatal("cmnet connection")
	}
	if _, err := qmi.StartData(ctx, l, "ims", 0); err != nil {
		t.Fatal(err)
	}
}

func TestQMIOneOpenAtATime(t *testing.T) {
	h := qmiHub(t, 1)
	l, err := h.OpenQMI("sim0")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.OpenQMI("sim0"); err == nil {
		t.Fatal("opened twice")
	}
	if _, err := h.OpenQMI("sim9"); err == nil {
		t.Fatal("opened an unknown device")
	}
	l.Close()
	openQMI(t, h, "sim0")
}

// packet is a bare IPv6 header from src to dst.
func packet(src, dst string) []byte {
	p := make([]byte, 40)
	p[0], p[6], p[7] = 0x60, 59, 64 // version 6, no next header, hop limit
	s, d := netip.MustParseAddr(src).As16(), netip.MustParseAddr(dst).As16()
	copy(p[8:], s[:])
	copy(p[24:], d[:])
	return p
}

func readPackets(l qmi.Link) <-chan []byte {
	ch := make(chan []byte, 8)
	go func() {
		buf := make([]byte, 2048)
		for {
			n, err := l.ReadPacket(buf)
			if err != nil {
				close(ch)
				return
			}
			ch <- append([]byte(nil), buf[:n]...)
		}
	}()
	return ch
}

func TestRouterByAddress(t *testing.T) {
	h := qmiHub(t, 2)
	links := []qmi.Link{openQMI(t, h, "sim0"), openQMI(t, h, "sim1")}
	for i, l := range links {
		h.Device([]string{"sim0", "sim1"}[i]).setIMSMode("2")
		startIMS(t, l)
	}
	got0, got1 := readPackets(links[0]), readPackets(links[1])
	h.net.peer.WritePacket(packet("fd8a:1::1", "fd8a:2::2"))
	h.net.peer.WritePacket(packet("fd8a:1::1", "fd8a:2::9"))
	select {
	case p := <-got1:
		if dst, _ := ipv6Addr(p, 24); dst != netip.MustParseAddr("fd8a:2::2") {
			t.Fatalf("sim1 got a packet for %v", dst)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("sim1 got nothing")
	}
	select {
	case p := <-got0:
		t.Fatalf("sim0 got %x", p)
	case p := <-got1:
		t.Fatalf("sim1 got a second packet %x", p)
	case <-time.After(100 * time.Millisecond):
	}
}

type simAuth struct{ sim *aka.SoftSIM }

func (s simAuth) Authenticate(_ context.Context, rand, autn [16]byte) (aka.Result, error) {
	return s.sim.Authenticate(rand, autn)
}

func TestControlRoutesToCore(t *testing.T) {
	h := qmiHub(t, 2)
	d := h.Device("sim0")
	d.setIMSMode("2")
	s := startIMS(t, openQMI(t, h, "sim0"))
	l := h.Device("sim0").qmiLinkForTest()
	st, err := imsnet.New(l, imsnet.Config{Addr: s.Addr.Addr(), MTU: s.MTU})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	ua, err := ims.New(ims.Config{
		Identity: ims.Identity{IMSI: d.IMSI(), IMEI: d.IMEI()}, Net: st,
		PCSCF: []netip.Addr{netip.MustParseAddr("fd8a:1::1")}, Auth: simAuth{d.usim},
		Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- ua.Run(ctx) }()
	t.Cleanup(func() {
		cancel()
		select {
		case <-done:
		case <-time.After(15 * time.Second):
			t.Error("UA did not stop")
		}
	})
	// The core has it first; the UA takes calls once it knows as well.
	waitUntil(t, "registration", func() bool { return h.Core().Registered(d.Number()) && ua.State().Registered })

	handler := ControlHandler(h)
	hostControl(t, handler, "POST", "/devices/sim0/call", `{"from":"13900000002"}`, 200)
	waitUntil(t, "core call", func() bool { return h.Core().CallState(d.Number()) == "ringing" })
	waitUntil(t, "UA call", func() bool { return len(ua.Calls()) == 1 && ua.Calls()[0].State == ims.Incoming })
	if got := snapshot(t, handler, "sim0"); got != "ringing" {
		t.Fatalf("sim0 call %q", got)
	}
	if d.ATOpen() || d.controlCall() != nil {
		t.Fatal("the call went to the module")
	}
	// Answer call 1 so a 2nd incoming call becomes waiting; a 3rd gets 409.
	if err := ua.Answer(ctx); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, "call active", func() bool { return len(ua.Calls()) == 1 && ua.Calls()[0].State == ims.Active })
	hostControl(t, handler, "POST", "/devices/sim0/call", `{"from":"13900000003"}`, 200)
	waitUntil(t, "second call waiting", func() bool { return len(ua.Calls()) == 2 })
	hostControl(t, handler, "POST", "/devices/sim0/call", `{"from":"13900000004"}`, 409)
	hostControl(t, handler, "POST", "/devices/sim0/hangup", `{"from":"13900000003"}`, 200)
	waitUntil(t, "second call over", func() bool { return len(ua.Calls()) == 1 })
	hostControl(t, handler, "POST", "/devices/sim0/hangup", "", 200)
	waitUntil(t, "call over", func() bool { return len(ua.Calls()) == 0 && h.Core().CallState(d.Number()) == "" })
	hostControl(t, handler, "POST", "/devices/sim0/hangup", "", 409)

	// sim1 has no host registration: the module rings as before.
	hostControl(t, handler, "POST", "/devices/sim1/call", `{"from":"13900000002"}`, 200)
	if got := snapshot(t, handler, "sim1"); got != "ringing" {
		t.Fatalf("sim1 call %q", got)
	}
	if h.Device("sim1").controlCall() == nil {
		t.Fatal("sim1's call did not go to the module")
	}
}

func hostControl(t *testing.T, handler http.Handler, method, path, body string, status int) []byte {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Host = "127.0.0.1:9082"
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, req)
	if w.Code != status {
		t.Fatalf("%s %s: status %d, want %d: %s", method, path, w.Code, status, w.Body.String())
	}
	return w.Body.Bytes()
}

func snapshot(t *testing.T, handler http.Handler, name string) string {
	t.Helper()
	var devices []controlDevice
	if err := json.Unmarshal(hostControl(t, handler, "GET", "/devices", "", 200), &devices); err != nil {
		t.Fatal(err)
	}
	for _, d := range devices {
		if d.Name == name {
			return d.Call
		}
	}
	t.Fatalf("no %s", name)
	return ""
}

func waitUntil(t *testing.T, what string, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// qmiLinkForTest is the device's open QMI port.
func (d *Device) qmiLinkForTest() qmi.Link {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.qmi
}

// controlCall is the module's own call, if any.
func (d *Device) controlCall() *voiceCall {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.call
}
