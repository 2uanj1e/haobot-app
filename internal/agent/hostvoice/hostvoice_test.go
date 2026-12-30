package hostvoice

import (
	"context"
	"encoding/binary"
	"errors"
	"io"
	"log/slog"
	"math"
	"net/netip"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/emiago/sipgo/sip"

	"github.com/f0rmatting/haobot/internal/agent/media"
	"github.com/f0rmatting/haobot/internal/agent/modem"
	"github.com/f0rmatting/haobot/internal/agent/qmi"
	"github.com/f0rmatting/haobot/internal/agent/service"
	"github.com/f0rmatting/haobot/internal/agent/simmodem"
	"github.com/f0rmatting/haobot/internal/agent/transport"
)

func TestMain(m *testing.M) {
	// A request gets 64 times the first of these: long enough for a slow machine.
	sip.SetTimers(100*time.Millisecond, 160*time.Millisecond, 200*time.Millisecond)
	settleSim, settlePoll = 200*time.Millisecond, 20*time.Millisecond
	dropPoll = 20 * time.Millisecond
	if os.Getenv("SIP_LOG") == "" {
		// As in production, so the identity test sees what it would log.
		UseSIPLogger(slog.New(slog.NewTextHandler(sinkWriter{}, &slog.HandlerOptions{Level: slog.LevelDebug})))
	}
	os.Exit(m.Run())
}

var quiet = slog.New(slog.NewTextHandler(io.Discard, nil))

// bench is a simulated modem opened the way a session opens it. Like a
// real EC20 it takes the VoLTE setting only at a (quick) reboot.
type bench struct {
	hub    *simmodem.Hub
	dev    *simmodem.Device
	m      *modem.Modem
	env    service.HostVoiceEnv
	mu     sync.Mutex
	notes  []string
	failDo bool // Do fails, as a module that stopped answering
}

func newBench(t *testing.T) *bench {
	t.Helper()
	old := simmodem.Default
	hub := simmodem.NewHub(1)
	simmodem.Default = hub
	t.Cleanup(func() {
		simmodem.Default = old
		hub.Close()
	})
	b := &bench{hub: hub, dev: hub.Device("sim0")}
	b.dev.SetIMSNeedsRestart(true)
	b.dev.SetRebootTime(50 * time.Millisecond)
	b.open(t)
	return b
}

// open opens sim0's AT port as a new session does.
func (b *bench) open(t *testing.T) {
	t.Helper()
	port, err := b.hub.Open("sim0")
	if err != nil {
		t.Fatal(err)
	}
	session := modem.NewSession(port)
	t.Cleanup(func() { session.Close() })
	m := modem.New(session)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := m.Init(ctx); err != nil {
		t.Fatal(err)
	}
	b.m = m
	var do sync.Mutex
	b.env = service.HostVoiceEnv{
		Transport: transport.Config{Kind: transport.KindSim, Device: "sim0"},
		Choice:    service.VoiceChoice{Host: true},
		Port:      port, Modem: m,
		Do: func(ctx context.Context, fn func(context.Context, *modem.Modem) error) error {
			do.Lock()
			defer do.Unlock()
			b.mu.Lock()
			fail := b.failDo
			b.mu.Unlock()
			if fail {
				return errors.New("模组没回话")
			}
			return fn(ctx, m)
		},
		Note: func(level, msg string) {
			b.mu.Lock()
			b.notes = append(b.notes, level+" "+msg)
			b.mu.Unlock()
		},
	}
}

// waitReboot waits until the module has come back from reboot number n.
func (b *bench) waitReboot(t *testing.T, n int) {
	t.Helper()
	waitFor(t, 3*time.Second, "the reboot", func() bool { return b.dev.Reboots() >= n && !b.dev.Rebooting() })
}

// toHost switches the module to host IMS as ims-mode host does (setting 2
// and a reboot) and opens it again.
func (b *bench) toHost(t *testing.T) {
	t.Helper()
	n := b.dev.Reboots()
	if err := b.m.SetIMSMode(ctxT(t), modem.IMSOff); err != nil {
		t.Fatal(err)
	}
	if err := b.m.Reboot(ctxT(t)); err != nil {
		t.Fatal(err)
	}
	b.waitReboot(t, n+1)
	waitFor(t, 3*time.Second, "the old port closed", func() bool { return !b.dev.ATOpen() })
	b.open(t)
}

func (b *bench) noted(s string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, n := range b.notes {
		if strings.Contains(n, s) {
			return true
		}
	}
	return false
}

func ctxT(t *testing.T) context.Context {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	t.Cleanup(cancel)
	return ctx
}

func waitFor(t *testing.T, d time.Duration, what string, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(d)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// start switches sim0 to host IMS, makes its line and waits for its
// registration.
func (b *bench) start(t *testing.T) service.HostVoice {
	t.Helper()
	b.toHost(t)
	hv, err := Factory(quiet, High)(ctxT(t), b.env)
	if err != nil || hv == nil {
		t.Fatalf("factory: %v %v", hv, err)
	}
	t.Cleanup(func() { hv.Close(context.Background(), nil) })
	waitFor(t, 5*time.Second, "registration", func() bool { return hv.State().Registered })
	return hv
}

func callIs(t *testing.T, hv service.HostVoice, s modem.CallState) modem.Call {
	t.Helper()
	var c modem.Call
	waitFor(t, 5*time.Second, "call state", func() bool {
		calls, _ := hv.Calls(context.Background())
		if len(calls) == 1 && calls[0].State == s {
			c = calls[0]
			return true
		}
		return false
	})
	return c
}

func TestFactoryLeavesModuleCalls(t *testing.T) {
	b := newBench(t)
	b.env.Choice = service.VoiceChoice{}
	hv, err := Factory(quiet, High)(ctxT(t), b.env)
	if hv != nil || err != nil {
		t.Fatalf("%v %v", hv, err)
	}
	if b.dev.IMSMode() != 0 {
		t.Fatal("touched the module's VoLTE")
	}
}

func TestStatsLine(t *testing.T) {
	saved := statsEvery
	statsEvery = 100 * time.Millisecond
	t.Cleanup(func() { statsEvery = saved })
	var buf syncBuffer
	b := newBench(t)
	b.toHost(t)
	hv, err := Factory(slog.New(slog.NewTextHandler(&buf, nil)), High)(ctxT(t), b.env)
	if err != nil || hv == nil {
		t.Fatalf("factory: %v %v", hv, err)
	}
	t.Cleanup(func() { hv.Close(context.Background(), nil) })
	waitFor(t, 5*time.Second, "registration", func() bool { return hv.State().Registered })
	waitFor(t, 3*time.Second, "a stats line", func() bool {
		return strings.Contains(buf.String(), "主机 IMS：已登记，这一小时登记") && strings.Contains(buf.String(), "收 ")
	})
	st := hv.State()
	if st.BytesIn == 0 || st.BytesOut == 0 || st.Registrations < 1 {
		t.Fatalf("state %+v", st)
	}
}

func TestUnlistedHostSettingNoted(t *testing.T) {
	b := newBench(t)
	b.toHost(t)
	b.env.Choice = service.VoiceChoice{}
	hv, err := Factory(quiet, High)(ctxT(t), b.env)
	if hv != nil || err != nil {
		t.Fatalf("%v %v", hv, err)
	}
	if !b.noted("warn sim0：模组自带的 VoLTE 关着") || !b.noted("ims-mode module") {
		t.Fatalf("notes %q", b.notes)
	}
	if b.dev.IMSMode() != modem.IMSOff || b.dev.Reboots() != 1 {
		t.Fatal("touched the module")
	}
}

func TestFactorySwitchesAndReboots(t *testing.T) {
	b := newBench(t)
	hv, err := Factory(quiet, High)(ctxT(t), b.env)
	if hv != nil || !errors.Is(err, service.ErrHostVoiceRebooting) {
		t.Fatalf("%v %v", hv, err)
	}
	b.waitReboot(t, 1)
	if b.dev.IMSMode() != modem.IMSOff {
		t.Fatalf("setting %d, want 2", b.dev.IMSMode())
	}
	if !b.noted("info sim0：切到主机通话") || !b.noted("重启模组") {
		t.Fatalf("notes %q", b.notes)
	}
	// The QMI port was let go before the reboot.
	waitFor(t, 3*time.Second, "the old port closed", func() bool { return !b.dev.ATOpen() })
	b.open(t)
	if _, ready, err := b.m.IMSMode(ctxT(t)); err != nil || ready {
		t.Fatalf("after the reboot: ready %v, %v", ready, err)
	}
	l, err := b.hub.OpenQMI("sim0")
	if err != nil {
		t.Fatal(err)
	}
	l.Close()
}

func TestFactoryNoRebootWhenAlreadyHost(t *testing.T) {
	b := newBench(t)
	b.toHost(t)
	began := time.Now()
	hv, err := Factory(quiet, High)(ctxT(t), b.env)
	if err != nil || hv == nil {
		t.Fatalf("factory: %v %v", hv, err)
	}
	t.Cleanup(func() { hv.Close(context.Background(), nil) })
	time.Sleep(settleSim * 3 / 4)
	n, registered := len(b.hub.Core().Requests(b.dev.Number())), hv.State().Registered
	if took := time.Since(began); (n != 0 || registered) && took < settleSim { // after that it may
		t.Fatalf("%d requests in the first %v of the line, before the module's IMS had settled", n, took)
	}
	waitFor(t, 5*time.Second, "registration", func() bool { return hv.State().Registered })
	if b.dev.Reboots() != 1 {
		t.Fatalf("%d reboots, want only toHost's", b.dev.Reboots())
	}
}

func TestFactoryDoesNotRebootTwice(t *testing.T) {
	t.Run("module IMS stays on", func(t *testing.T) {
		b := newBench(t)
		b.dev.ForceIMSOn(true)
		b.toHost(t)
		hv, err := Factory(quiet, High)(ctxT(t), b.env)
		if err != nil || hv == nil {
			t.Fatalf("factory: %v %v", hv, err)
		}
		t.Cleanup(func() { hv.Close(context.Background(), nil) })
		waitFor(t, 3*time.Second, "refusal", func() bool { return strings.Contains(hv.State().Error, "还就绪") })
		if !b.noted("两边会抢同一个号") {
			t.Fatalf("notes %q", b.notes)
		}
		if got := b.hub.Core().Requests(b.dev.Number()); len(got) != 0 {
			t.Fatalf("registered anyway: %q", got)
		}
		if b.dev.Reboots() != 1 {
			t.Fatalf("%d reboots, want only toHost's", b.dev.Reboots())
		}
	})
	t.Run("setting not kept", func(t *testing.T) {
		b := newBench(t)
		factory := Factory(quiet, High)
		if hv, err := factory(ctxT(t), b.env); hv != nil || !errors.Is(err, service.ErrHostVoiceRebooting) {
			t.Fatalf("%v %v", hv, err)
		}
		b.waitReboot(t, 1)
		waitFor(t, 3*time.Second, "the old port closed", func() bool { return !b.dev.ATOpen() })
		b.open(t)
		// As a module that forgets the setting across the reboot.
		if err := b.m.SetIMSMode(ctxT(t), modem.IMSByMBN); err != nil {
			t.Fatal(err)
		}
		if hv, err := factory(ctxT(t), b.env); hv != nil || err != nil {
			t.Fatalf("%v %v", hv, err)
		}
		time.Sleep(100 * time.Millisecond)
		if b.dev.Reboots() != 1 || b.dev.Rebooting() {
			t.Fatalf("rebooted again: %d", b.dev.Reboots())
		}
		if !b.noted("不再重启") {
			t.Fatalf("notes %q", b.notes)
		}
	})
}

func TestLineRefusesWhileModuleIMSReady(t *testing.T) {
	saved := backoff
	backoff = []time.Duration{50 * time.Millisecond}
	t.Cleanup(func() { backoff = saved })
	b := newBench(t)
	hv := b.start(t)
	// Someone sets 1 by hand on a module that takes it at once.
	b.dev.SetIMSNeedsRestart(false)
	if err := b.env.Do(ctxT(t), func(ctx context.Context, m *modem.Modem) error { return m.SetIMSMode(ctx, modem.IMSOn) }); err != nil {
		t.Fatal(err)
	}
	if !b.dev.DetachIMS() {
		t.Fatal("no data connection to drop")
	}
	waitFor(t, 10*time.Second, "refusal", func() bool { return strings.Contains(hv.State().Error, "设置变成了 1") })
	before := len(b.hub.Core().Requests(b.dev.Number()))
	time.Sleep(300 * time.Millisecond) // several backoffs
	if got := b.hub.Core().Requests(b.dev.Number()); len(got) != before {
		t.Fatalf("requests after the refusal: %q", got[before:])
	}
	if hv.State().Registered {
		t.Fatal("still registered")
	}
}

func TestCloseLeavesSetting(t *testing.T) {
	b := newBench(t)
	hv := b.start(t)
	if err := hv.Close(ctxT(t), nil); err != nil {
		t.Fatal(err)
	}
	if b.hub.Core().Registered(b.dev.Number()) {
		t.Fatal("still registered at the core")
	}
	if b.dev.IMSMode() != modem.IMSOff || b.dev.Reboots() != 1 {
		t.Fatalf("setting %d after %d reboots, want 2 after toHost's only", b.dev.IMSMode(), b.dev.Reboots())
	}
	if err := hv.Dial(ctxT(t), "13800009999"); err == nil {
		t.Fatal("dialled on a closed line")
	}
	// The QMI port is free for the next session.
	l, err := b.hub.OpenQMI("sim0")
	if err != nil {
		t.Fatal(err)
	}
	l.Close()
}

func TestPickPCSCF(t *testing.T) {
	v6, v4 := netip.MustParseAddr("fd8a:2::1"), netip.MustParseAddr("10.0.0.1")
	asked := false
	at := func(list ...netip.Addr) func() ([]netip.Addr, error) {
		return func() ([]netip.Addr, error) { asked = true; return list, nil }
	}
	got, err := PickPCSCF([]netip.Addr{v4, v6}, at(netip.MustParseAddr("fd8a:2::9")))
	if err != nil || len(got) != 1 || got[0] != v6 || asked {
		t.Fatalf("QMI's: %v %v, AT asked %v", got, err, asked)
	}
	got, err = PickPCSCF(nil, at(v4, v6))
	if err != nil || len(got) != 1 || got[0] != v6 || !asked {
		t.Fatalf("AT's: %v %v", got, err)
	}
	if _, err := PickPCSCF([]netip.Addr{v4}, at(v4, netip.MustParseAddr("::ffff:10.0.0.2"))); err == nil || !strings.Contains(err.Error(), "IPv6") {
		t.Fatalf("IPv4 only: %v", err)
	}
	failed := errors.New("AT 读不到")
	if _, err := PickPCSCF(nil, func() ([]netip.Addr, error) { return nil, failed }); !errors.Is(err, failed) {
		t.Fatalf("AT error: %v", err)
	}
}

func TestFactoryUSBFallsBack(t *testing.T) {
	b := newBench(t)
	b.env.Transport = transport.Config{Kind: transport.KindUSB, VendorID: 0x2c7c, ProductID: 0x0125, Location: "1-2.3"}
	hv, err := Factory(quiet, High)(ctxT(t), b.env)
	if hv != nil || err != nil {
		t.Fatalf("%v %v", hv, err)
	}
	if !b.noted("4 号") || !b.noted("继续用模块通话") {
		t.Fatalf("notes %q", b.notes)
	}
}

func TestLineRegistersAndCalls(t *testing.T) {
	b := newBench(t)
	hv := b.start(t)
	if b.dev.IMSMode() != modem.IMSOff {
		t.Fatalf("module VoLTE %d", b.dev.IMSMode())
	}
	if p := b.dev.IMSProfile(); p != 5 {
		t.Fatalf("ims connection on profile %d, want 5", p)
	}
	waitFor(t, time.Second, "note", func() bool { return b.noted("sim0：主机已登记 IMS") })
	if b.noted(b.dev.IMSI()) {
		t.Fatal("a note shows the IMSI")
	}
	if err := hv.Dial(ctxT(t), "13800009999"); err != nil {
		t.Fatal(err)
	}
	callIs(t, hv, modem.CallAlerting)
	c := callIs(t, hv, modem.CallActive)
	if c.Incoming || c.Number != "13800009999" {
		t.Fatalf("call %+v", c)
	}
	a, err := hv.OpenAudio()
	if errors.Is(err, media.ErrNoCodec) {
		t.Skip("no AMR codec in this build")
	}
	if err != nil {
		t.Fatal(err)
	}
	frame := make([]byte, media.FrameBytes)
	deadline := time.Now().Add(3 * time.Second)
	for heard := false; !heard; {
		if time.Now().After(deadline) {
			t.Fatal("no 440 Hz heard")
		}
		if _, err := io.ReadFull(a, frame); err != nil {
			t.Fatal(err)
		}
		heard = tone(frame, 440) > 0.5
	}
	if err := hv.Hangup(ctxT(t)); err != nil {
		t.Fatal(err)
	}
	waitFor(t, 3*time.Second, "no call", func() bool {
		calls, _ := hv.Calls(context.Background())
		return len(calls) == 0
	})
}

func TestLineIncoming(t *testing.T) {
	b := newBench(t)
	hv := b.start(t)
	for len(hv.Changes()) > 0 {
		<-hv.Changes()
	}
	if err := b.hub.Core().Invite(b.dev.Number(), "+8613900000002"); err != nil {
		t.Fatal(err)
	}
	select {
	case <-hv.Changes():
	case <-time.After(3 * time.Second):
		t.Fatal("no change signalled")
	}
	c := callIs(t, hv, modem.CallIncoming)
	if !c.Incoming || c.Number != "+8613900000002" {
		t.Fatalf("call %+v", c)
	}
	if err := hv.Answer(ctxT(t)); err != nil {
		t.Fatal(err)
	}
	callIs(t, hv, modem.CallActive)
}

func TestNotRegisteredRefusesCalls(t *testing.T) {
	b := newBench(t)
	saved := backoff
	backoff = []time.Duration{time.Hour}
	t.Cleanup(func() { backoff = saved })
	b.toHost(t)
	b.setFailDo(true)
	hv, err := Factory(quiet, High)(ctxT(t), b.env)
	if err != nil || hv == nil {
		t.Fatalf("factory: %v %v", hv, err)
	}
	t.Cleanup(func() { hv.Close(context.Background(), nil) })
	waitFor(t, 5*time.Second, "failure", func() bool { return hv.State().Error != "" })
	if err := hv.Dial(ctxT(t), "13800009999"); !errors.Is(err, errNotRegistered) {
		t.Fatalf("Dial: %v", err)
	}
	if !b.noted("sim0：主机登记失败") || b.noted("已登记") {
		t.Fatalf("notes %q", b.notes)
	}
	if st := hv.State(); st.Registered || !strings.Contains(st.Error, "VoLTE 设置") {
		t.Fatalf("state %+v", st)
	}
}

func TestLineComesBackAfterDetach(t *testing.T) {
	saved := backoff
	backoff = []time.Duration{50 * time.Millisecond}
	t.Cleanup(func() { backoff = saved })
	b := newBench(t)
	hv := b.start(t)
	before := hv.State().Registrations
	if !b.dev.DetachIMS() {
		t.Fatal("no data connection to drop")
	}
	waitFor(t, 15*time.Second, "registered again", func() bool { st := hv.State(); return st.Registered && st.Registrations > before })
	if err := hv.Dial(ctxT(t), "13800009999"); err != nil {
		t.Fatal(err)
	}
	callIs(t, hv, modem.CallActive)
}

// tone is how much of a 20 ms frame's energy is at hz (Goertzel), 0 to about
// 1.
func tone(frame []byte, hz float64) float64 {
	n := len(frame) / 2
	coeff := 2 * math.Cos(2*math.Pi*hz/float64(50*n))
	var s1, s2, energy float64
	for i := range n {
		x := float64(int16(binary.LittleEndian.Uint16(frame[2*i:])))
		energy += x * x
		s1, s2 = x+coeff*s1-s2, s1
	}
	if energy < 1e6 {
		return 0
	}
	power := s1*s1 + s2*s2 - coeff*s1*s2
	return 2 * power / (float64(n) * energy)
}

// endedStream is a call's media after the call ended.
type endedStream struct{ closed bool }

func (*endedStream) ReadFrame(<-chan struct{}) ([]byte, error) { return nil, io.EOF }
func (*endedStream) Write([]byte) (int, error)                 { return 0, io.ErrClosedPipe }
func (s *endedStream) Close() error                            { s.closed = true; return nil }

func TestCallAudioQuietAfterEnd(t *testing.T) {
	s := &endedStream{}
	a := &callAudio{s: s, closed: make(chan struct{})}
	if n, err := a.Write(make([]byte, media.FrameBytes)); n != media.FrameBytes || err != nil {
		t.Fatalf("write after the call = %d, %v", n, err)
	}
	read := make(chan error, 1)
	go func() {
		_, err := a.Read(make([]byte, media.FrameBytes))
		read <- err
	}()
	select {
	case err := <-read:
		t.Fatalf("read returned %v before the service closed the port", err)
	case <-time.After(50 * time.Millisecond):
	}
	a.Close()
	select {
	case err := <-read:
		if err == nil {
			t.Fatal("read after close succeeded")
		}
	case <-time.After(time.Second):
		t.Fatal("read still blocked after close")
	}
	if s.closed {
		t.Fatal("detaching callAudio must not close the underlying stream")
	}
	if _, err := a.Write(make([]byte, 2)); err == nil {
		t.Fatal("write after close succeeded")
	}
}

func (b *bench) setFailDo(fail bool) {
	b.mu.Lock()
	b.failDo = fail
	b.mu.Unlock()
}

// A module that does not answer the line at first does not lose host voice
// for the session: the line tries again.
func TestLineWaitsForModule(t *testing.T) {
	saved := backoff
	backoff = []time.Duration{50 * time.Millisecond}
	t.Cleanup(func() { backoff = saved })
	b := newBench(t)
	b.toHost(t)
	b.setFailDo(true)
	hv, err := Factory(quiet, High)(ctxT(t), b.env)
	if err != nil || hv == nil {
		t.Fatalf("factory: %v %v", hv, err)
	}
	t.Cleanup(func() { hv.Close(context.Background(), nil) })
	waitFor(t, 3*time.Second, "failure", func() bool { return strings.Contains(hv.State().Error, "VoLTE 设置") })
	b.setFailDo(false)
	waitFor(t, 5*time.Second, "registration", func() bool { return hv.State().Registered })
}

func TestSIPLoggerRedacts(t *testing.T) {
	var buf syncBuffer
	log := SIPLogger(slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug})))
	raw := "INVITE tel:13800009999 SIP/2.0\r\nContact: <sip:460000000001001@[fd8a:2::1]:5060>"
	log.Info("request", "msg", raw)
	log.With("data", raw).Warn("failed to parse 460000000001001", "data", raw, "err", errors.New("bad header from +8613900000002"))
	log.Warn("TCP ref went negative", "ip", "[2409:8a00::5]:31000", "err", errors.New("write tcp [2409:8a00:1:2::5]:31000->[2409:8a00::9]:5060: broken pipe; via 10.1.2.3"))
	out := buf.String()
	for _, leak := range []string{"460000000001001", "13800009999", "13900000002", "INVITE", "data=", "2409", "10.1.2.3", "ip="} {
		if strings.Contains(out, leak) {
			t.Fatalf("log shows %q: %s", leak, out)
		}
	}
	if strings.Contains(out, "request") || !strings.Contains(out, "failed to parse") || !strings.Contains(out, "bad header") || !strings.Contains(out, "broken pipe") {
		t.Fatalf("log %s", out)
	}
}

func TestFactoryRebootRefusedPutsBack(t *testing.T) {
	b := newBench(t)
	b.dev.RefuseReboot(true)
	factory := Factory(quiet, High)
	hv, err := factory(ctxT(t), b.env)
	if hv != nil || err == nil || !strings.Contains(err.Error(), "模组拒绝重启，VoLTE 设置改回 0") {
		t.Fatalf("%v %v", hv, err)
	}
	if b.dev.IMSMode() != modem.IMSByMBN || b.dev.Reboots() != 0 {
		t.Fatalf("setting %d, %d reboots", b.dev.IMSMode(), b.dev.Reboots())
	}
	// Not taken for a module that forgot the setting: the next session
	// tries again.
	b.dev.RefuseReboot(false)
	if hv, err := factory(ctxT(t), b.env); hv != nil || !errors.Is(err, service.ErrHostVoiceRebooting) {
		t.Fatalf("second try: %v %v", hv, err)
	}
	b.waitReboot(t, 1)
}

func TestFactoryQMIFailsKeepsModule(t *testing.T) {
	saved := openQMI
	openQMI = func(transport.Config, io.ReadWriteCloser) (qmi.Link, error) {
		return nil, errors.New("4 号口认领不了")
	}
	t.Cleanup(func() { openQMI = saved })
	b := newBench(t)
	hv, err := Factory(quiet, High)(ctxT(t), b.env)
	if hv != nil || err != nil {
		t.Fatalf("%v %v", hv, err)
	}
	if !b.noted("4 号口认领不了），继续用模块通话") {
		t.Fatalf("notes %q", b.notes)
	}
	time.Sleep(100 * time.Millisecond)
	if b.dev.IMSMode() != modem.IMSByMBN || b.dev.Reboots() != 0 || b.dev.Rebooting() {
		t.Fatal("switched a module the host cannot run")
	}
}

// With the module's own VoLTE off already, the card has no calls without
// the host: the line opens the QMI port itself, retrying.
func TestLineRetriesQMI(t *testing.T) {
	savedBackoff, savedOpen := backoff, openQMI
	backoff = []time.Duration{50 * time.Millisecond}
	var fails atomic.Int32
	openQMI = func(cfg transport.Config, port io.ReadWriteCloser) (qmi.Link, error) {
		if fails.Add(1) <= 3 {
			return nil, errors.New("4 号口认领不了")
		}
		return savedOpen(cfg, port)
	}
	t.Cleanup(func() { backoff, openQMI = savedBackoff, savedOpen })
	b := newBench(t)
	b.toHost(t)
	hv, err := Factory(quiet, High)(ctxT(t), b.env)
	if err != nil || hv == nil {
		t.Fatalf("factory: %v %v", hv, err)
	}
	t.Cleanup(func() { hv.Close(context.Background(), nil) })
	if !b.noted("稍后再试；模组自带的 VoLTE 关着") {
		t.Fatalf("notes %q", b.notes)
	}
	waitFor(t, 3*time.Second, "the error", func() bool { return strings.Contains(hv.State().Error, "数据口打不开") })
	waitFor(t, 5*time.Second, "registration", func() bool { return hv.State().Registered })
}

// The module's own IMS coming back while the host is registered ends the
// host's registration at the next REGISTER: here a fresh one, after the
// network ended the registration.
func TestLineChecksAgainBeforeRegistering(t *testing.T) {
	saved := backoff
	backoff = []time.Duration{50 * time.Millisecond}
	t.Cleanup(func() { backoff = saved })
	b := newBench(t)
	b.toHost(t)
	hv, err := Factory(quiet, High)(ctxT(t), b.env)
	if err != nil || hv == nil {
		t.Fatalf("factory: %v %v", hv, err)
	}
	t.Cleanup(func() { hv.Close(context.Background(), nil) })
	waitFor(t, 5*time.Second, "registration", func() bool { return hv.State().Registered })
	// The network tells of the end only on the reg-event subscription.
	waitFor(t, 3*time.Second, "the subscription", func() bool {
		return slices.ContainsFunc(b.hub.Core().Requests(b.dev.Number()), func(r string) bool { return strings.HasPrefix(r, "SUBSCRIBE") })
	})
	before := len(b.hub.Core().Requests(b.dev.Number()))
	b.dev.ForceIMSOn(true)
	b.hub.Core().Deregister(b.dev.Number())
	waitFor(t, 3*time.Second, "the refusal", func() bool { return strings.Contains(hv.State().Error, "还就绪") })
	time.Sleep(200 * time.Millisecond)
	for _, r := range b.hub.Core().Requests(b.dev.Number())[before:] {
		if strings.HasPrefix(r, "REGISTER") {
			t.Fatalf("registered again while the module's IMS is ready: %q", r)
		}
	}
	if b.hub.Core().Registered(b.dev.Number()) {
		t.Fatal("registered")
	}
}

func TestLineErrorsMaskAddresses(t *testing.T) {
	l := &line{}
	got := l.scrub("TCP 连不上 [fd8a:1::99]:5060：read udp 10.1.2.3:5060")
	if strings.Contains(got, "fd8a") || strings.Contains(got, "10.1.2.3") {
		t.Fatal(got)
	}
}

// The factory ends the session only once the module that took the reboot
// has dropped off, so the next one does not find the old module.
func TestFactoryWaitsForDrop(t *testing.T) {
	b := newBench(t)
	b.dev.SetDropDelay(300 * time.Millisecond)
	start := time.Now()
	hv, err := Factory(quiet, High)(ctxT(t), b.env)
	if hv != nil || !errors.Is(err, service.ErrHostVoiceRebooting) {
		t.Fatalf("%v %v", hv, err)
	}
	if d := time.Since(start); d < 250*time.Millisecond {
		t.Fatalf("returned after %v, before the module dropped off", d)
	}
	if !b.dev.Rebooting() && b.dev.Reboots() == 0 {
		t.Fatal("not rebooting")
	}
	b.waitReboot(t, 1)
}

// A new reason is logged at once, more of a known one only after the pause.
func TestWatchDropsPause(t *testing.T) {
	var buf syncBuffer
	l := &line{log: slog.New(slog.NewTextHandler(&buf, nil))}
	looks := make(chan map[string]int)
	stop, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		l.watchDrops(stop, func() map[string]int { return <-looks }, time.Millisecond, time.Hour)
	}()
	see := func(drops map[string]int) int {
		for range 4 {
			looks <- drops
		}
		return strings.Count(buf.String(), "主机网络丢了包")
	}
	if n := see(map[string]int{"校验": 1}); n != 1 {
		t.Fatalf("the first: %d lines", n)
	}
	if n := see(map[string]int{"校验": 5}); n != 1 {
		t.Fatalf("more of the same: %d lines", n)
	}
	if n := see(map[string]int{"校验": 5, "分片": 1}); n != 2 || !strings.Contains(buf.String(), "分片，1 个；校验，5 个") {
		t.Fatalf("a new reason: %d lines\n%s", n, buf.String())
	}
	close(stop)
	for {
		select {
		case looks <- map[string]int{}:
			continue
		case <-done:
		}
		return
	}
}

// Packets the host's network dropped are logged once they hold for two
// looks, again only when there are more, and at the end.
func TestWatchDrops(t *testing.T) {
	var buf syncBuffer
	l := &line{log: slog.New(slog.NewTextHandler(&buf, nil))}
	looks := make(chan map[string]int) // what each look finds
	stop, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		l.watchDrops(stop, func() map[string]int { return <-looks }, time.Millisecond, 0)
	}()
	none := map[string]int{"来不及": 0}
	lines := func() []string { return strings.Split(strings.TrimSpace(buf.String()), "\n") }
	looks <- none
	looks <- map[string]int{"来不及": 0, "分片": 1} // the rest of the packet then came
	looks <- none
	looks <- none
	if buf.String() != "" {
		t.Fatalf("a packet on its way in: %s", buf.String())
	}
	two := map[string]int{"来不及": 0, "校验": 2}
	for range 5 {
		looks <- two
	}
	if got := lines(); len(got) != 1 || !strings.Contains(got[0], "主机网络丢了包") || !strings.Contains(got[0], "校验，2 个") || strings.Contains(got[0], "来不及") {
		t.Fatalf("log %q", got)
	}
	close(stop)
	for last := map[string]int{"校验": 2, "分片": 4}; ; {
		select {
		case looks <- last:
			continue
		case <-done:
		}
		break
	}
	if got := lines(); len(got) != 2 || !strings.Contains(got[1], "分片，4 个；校验，2 个") {
		t.Fatalf("log %q", got)
	}
}

// The owner moves the calls back to the module: its VoLTE is set on, once.
func TestFactorySwitchesBack(t *testing.T) {
	back := func(b *bench, at time.Time) { b.env.Choice = service.VoiceChoice{Set: true, At: at} }
	at := time.Now()
	t.Run("switched", func(t *testing.T) {
		b := newBench(t)
		b.toHost(t)
		factory := Factory(quiet, High)
		back(b, at)
		if hv, err := factory(ctxT(t), b.env); hv != nil || !errors.Is(err, service.ErrHostVoiceRebooting) {
			t.Fatalf("%v %v", hv, err)
		}
		b.waitReboot(t, 2)
		if b.dev.IMSMode() != modem.IMSOn || !b.noted("info sim0：切回模组通话") {
			t.Fatalf("setting %d, notes %q", b.dev.IMSMode(), b.notes)
		}
		waitFor(t, 3*time.Second, "the old port closed", func() bool { return !b.dev.ATOpen() })
		b.open(t)
		back(b, at)
		if hv, err := factory(ctxT(t), b.env); hv != nil || err != nil || b.dev.Reboots() != 2 {
			t.Fatalf("%v %v, %d reboots", hv, err, b.dev.Reboots())
		}
		waitFor(t, 3*time.Second, "the module's own VoLTE", func() bool {
			_, ready, err := b.m.IMSMode(ctxT(t))
			return err == nil && ready
		})
	})
	t.Run("setting not kept", func(t *testing.T) {
		b := newBench(t)
		b.toHost(t)
		factory := Factory(quiet, High)
		again := func(at time.Time) error {
			waitFor(t, 3*time.Second, "the old port closed", func() bool { return !b.dev.ATOpen() })
			b.open(t)
			if err := b.m.SetIMSMode(ctxT(t), modem.IMSOff); err != nil {
				t.Fatal(err)
			}
			back(b, at)
			_, err := factory(ctxT(t), b.env)
			return err
		}
		back(b, at)
		if _, err := factory(ctxT(t), b.env); !errors.Is(err, service.ErrHostVoiceRebooting) {
			t.Fatal(err)
		}
		b.waitReboot(t, 2)
		if err := again(at); err != nil || !b.noted("warn sim0：设成 1 重启后 VoLTE 设置还是 2，不再重启") {
			t.Fatalf("%v, notes %q", err, b.notes)
		}
		b.env.Port.Close()
		// Asked again, it tries again.
		if err := again(at.Add(time.Second)); !errors.Is(err, service.ErrHostVoiceRebooting) {
			t.Fatal(err)
		}
		b.waitReboot(t, 3)
	})
	t.Run("reboot refused", func(t *testing.T) {
		b := newBench(t)
		b.toHost(t)
		b.dev.RefuseReboot(true)
		back(b, at)
		hv, err := Factory(quiet, High)(ctxT(t), b.env)
		if hv != nil || err == nil || errors.Is(err, service.ErrHostVoiceRebooting) || !strings.Contains(err.Error(), "模组拒绝重启") {
			t.Fatalf("%v %v", hv, err)
		}
		if b.dev.IMSMode() != modem.IMSOff || b.dev.Reboots() != 1 {
			t.Fatalf("setting %d, %d reboots", b.dev.IMSMode(), b.dev.Reboots())
		}
	})
}

// A service centre the module could not tell at first is read when an SMS is
// to go, and only then.
func TestSMSCentreReadLate(t *testing.T) {
	b := newBench(t)
	l := &line{env: b.env}
	b.setFailDo(true)
	if _, err := l.smsCentre(ctxT(t)); err == nil || !strings.Contains(err.Error(), "暂时读不到") {
		t.Errorf("error %v", err)
	}
	b.setFailDo(false)
	if got, err := l.smsCentre(ctxT(t)); err != nil || got != "+8613800000000" {
		t.Fatalf("%q, %v", got, err)
	}
	b.setFailDo(true)
	if got, err := l.smsCentre(ctxT(t)); err != nil || got != "+8613800000000" {
		t.Errorf("the second time: %q, %v", got, err)
	}
}
