package service

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/f0rmatting/haobot/internal/agent/modem"
	"github.com/f0rmatting/haobot/internal/agent/pcm"
	"github.com/f0rmatting/haobot/internal/agent/store"
	"github.com/f0rmatting/haobot/internal/agent/transport"
)

// fakeLine is a host voice line that records what it was asked to do.
type fakeLine struct {
	mu      sync.Mutex
	calls   []modem.Call
	did     []string
	state   HostVoiceState
	audio   io.ReadWriteCloser
	rate    int // of audio
	closed  bool
	changes chan struct{}
	sent    [][]byte                    // the TPDUs of SendSMS
	send    func(context.Context) error // what it returns
}

func newFakeLine() *fakeLine {
	return &fakeLine{state: HostVoiceState{Registered: true, Since: time.Now()}, changes: make(chan struct{}, 1), rate: pcm.Wide}
}

func (f *fakeLine) AudioRate() int { return f.rate }

func (f *fakeLine) record(s string, change func(*fakeLine)) {
	f.mu.Lock()
	f.did = append(f.did, s)
	if change != nil {
		change(f)
	}
	f.mu.Unlock()
	f.signal()
}

func (f *fakeLine) signal() {
	select {
	case f.changes <- struct{}{}:
	default:
	}
}

func (f *fakeLine) set(change func(*fakeLine)) {
	f.mu.Lock()
	change(f)
	f.mu.Unlock()
	f.signal()
}

func (f *fakeLine) done(s string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Contains(f.did, s)
}

func (f *fakeLine) Calls(context.Context) ([]modem.Call, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.calls), nil
}

func (f *fakeLine) Dial(_ context.Context, number string) error {
	f.record("dial "+number, func(f *fakeLine) {
		f.calls = []modem.Call{{ID: 1, State: modem.CallAlerting, Number: number}}
	})
	return nil
}

func (f *fakeLine) Answer(context.Context) error {
	f.record("answer", func(f *fakeLine) {
		for i := range f.calls {
			f.calls[i].State = modem.CallActive
		}
	})
	return nil
}

func (f *fakeLine) Hangup(context.Context) error {
	f.record("hangup", func(f *fakeLine) { f.calls = nil })
	return nil
}

func (f *fakeLine) SendDTMF(_ context.Context, key string) error {
	f.record("dtmf "+key, nil)
	return nil
}

func (f *fakeLine) SendSMS(ctx context.Context, tpdu []byte) error {
	f.mu.Lock()
	f.sent = append(f.sent, tpdu)
	send := f.send
	f.mu.Unlock()
	if send == nil {
		return nil
	}
	return send(ctx)
}

func (f *fakeLine) Changes() <-chan struct{} { return f.changes }

func (f *fakeLine) OpenAudio() (io.ReadWriteCloser, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.did = append(f.did, "audio")
	for _, c := range f.calls {
		if c.State == modem.CallActive && f.audio != nil {
			return f.audio, nil
		}
	}
	return nil, errors.New("no call audio yet")
}

func (f *fakeLine) State() HostVoiceState {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.state
}

func (f *fakeLine) Close(context.Context, *modem.Modem) error {
	f.mu.Lock()
	f.closed = true
	f.mu.Unlock()
	return nil
}

func hostChosen(context.Context, string, transport.Config) (VoiceChoice, error) {
	return VoiceChoice{Host: true}, nil
}

// hostService serves the fake modem with a factory that gives line, or no
// factory when line is nil.
func hostService(t *testing.T, line *fakeLine) (*Service, *healthModem, context.CancelFunc, chan error) {
	t.Helper()
	var opts Options
	if line != nil {
		opts.HostVoice, opts.VoiceChoice = func(context.Context, HostVoiceEnv) (HostVoice, error) { return line, nil }, hostChosen
	}
	return hostServiceWith(t, opts)
}

func hostServiceWith(t *testing.T, opts Options) (*Service, *healthModem, context.CancelFunc, chan error) {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "h.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	fake := newHealthModem(t)
	host, device := net.Pipe()
	go fake.serve(device)
	opts.Storage, opts.ScanStorages, opts.DeleteAfterSave, opts.PollInterval = "ME", []string{"ME"}, true, time.Hour
	svc := New(opts, st, slog.New(slog.NewTextHandler(io.Discard, nil)))
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	done := make(chan error, 1)
	go func() { done <- svc.serve(ctx, host) }()
	waitFor(t, "SMS ready", func() bool { return svc.Snapshot().SMSReady })
	return svc, fake, cancel, done
}

// An SMS-DELIVER of "hellohello" from +31641600986, as a module lists it.
const helloPDU = "07911326040000F0040B911346610089F60000208062917314080AE8329BFD4697D9EC37"

func TestHostSMS(t *testing.T) {
	var announced atomic.Int32
	svc, _, _, _ := hostServiceWith(t, Options{
		HostVoice:   func(context.Context, HostVoiceEnv) (HostVoice, error) { return newFakeLine(), nil },
		VoiceChoice: hostChosen,
		OnMessages:  func(msgs []store.Message) { announced.Add(int32(len(msgs))) },
	})
	ctx := context.Background()
	total := func() int {
		t.Helper()
		_, n, err := svc.store.ListMessages(ctx, store.Filter{}, 10, 0)
		if err != nil {
			t.Fatal(err)
		}
		return n
	}

	// The network may send one again before we have answered the first.
	var wg sync.WaitGroup
	for range 10 {
		wg.Go(func() {
			if err := svc.hostSMS(ctx, ctx, helloPDU); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	waitFor(t, "the announcement", func() bool { return announced.Load() > 0 }) // the service itself may be at it
	if n := total(); n != 1 || announced.Load() != 1 {
		t.Fatalf("%d messages, %d announced, want one", n, announced.Load())
	}
	// Nor is it new when the module then lists it too.
	if incoming, err := svc.keepPDU(ctx, strings.ToLower(helloPDU), "ME 第 0 条短信", time.Now()); !incoming || err != nil {
		t.Fatalf("incoming %v, %v", incoming, err)
	}
	if err := svc.assemble(ctx, time.Now()); err != nil || total() != 1 {
		t.Fatalf("%d messages, %v", total(), err)
	}

	// A status report is no message, nor are a silent SMS and data for the
	// SIM card; one that cannot be read is in the log. The network must send
	// none of them again.
	const (
		silent  = "00040B911346610089F64000208062917314080AE8329BFD4697D9EC37"
		empty   = "00040B911346610089F640002080629173140800"
		simData = "00040B911346610089F67FF62080629173140804FF00FE01"
	)
	for _, raw := range []string{"0006D60B911326880736F4111011719551401110117195714000", "00040506", silent, empty, simData} {
		if err := svc.hostSMS(ctx, ctx, raw); err != nil {
			t.Errorf("%s: %v", raw, err)
		}
	}
	if n := total(); n != 1 {
		t.Errorf("%d messages, want one", n)
	}
	events, err := svc.store.RecentEvents(ctx, 10)
	if err != nil {
		t.Fatal(err)
	}
	for raw, says := range map[string]string{
		"00040506": "无法解码 IMS 短信：", silent: "已忽略来自 +31641600986 的静默短信", empty: "已忽略来自 +31641600986 的静默短信", simData: "给 SIM 卡本身的数据短信",
	} {
		if !slices.ContainsFunc(events, func(e store.Event) bool {
			return strings.Contains(e.Text, says) && strings.HasSuffix(e.Text, "；原始 PDU："+raw)
		}) {
			t.Errorf("%s: events %+v", raw, events)
		}
	}
	// Text with the card's identifier is still text.
	if err := svc.hostSMS(ctx, ctx, "00040B911346610089F67F00208062917314080AE8329BFD4697D9EC37"); err != nil || total() != 2 || announced.Load() != 2 {
		t.Errorf("%d messages, %d announced, %v", total(), announced.Load(), err)
	}

	// As the program stops nothing is announced any more: the message waits
	// for the next start.
	over, cancel := context.WithCancel(ctx)
	cancel()
	if err := svc.hostSMS(ctx, over, "00040B911346610089F60000208062917314080AE8329BFD4697D9EC37"); err != nil || total() != 2 || announced.Load() != 2 {
		t.Errorf("%d messages, %d announced, %v", total(), announced.Load(), err)
	}
	if err := svc.assemble(ctx, time.Now()); err != nil || total() != 3 || announced.Load() != 3 {
		t.Errorf("%d messages, %d announced, %v", total(), announced.Load(), err)
	}

	// Without the store the network must keep it.
	svc.store.Close()
	if err := svc.hostSMS(ctx, ctx, helloPDU); err == nil {
		t.Error("an SMS that was not stored counts as kept")
	}
}

func TestHostDialAnswerHangupDTMF(t *testing.T) {
	line := newFakeLine()
	svc, fake, _, _ := hostService(t, line)
	ctx := context.Background()

	if err := svc.Dial(ctx, "13900000000"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "dialing", func() bool { c := currentCalls(svc); return len(c) == 1 && c[0].State == modem.CallAlerting })
	if err := svc.Hangup(ctx); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "hung up", func() bool { return len(currentCalls(svc)) == 0 })

	line.set(func(f *fakeLine) {
		f.calls = []modem.Call{{ID: 2, Incoming: true, State: modem.CallIncoming, Number: "13900000002"}}
	})
	waitFor(t, "ringing", func() bool { c := currentCalls(svc); return len(c) == 1 && c[0].Incoming })
	if err := svc.Answer(ctx); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "answered", func() bool { c := currentCalls(svc); return len(c) == 1 && !c[0].AnsweredAt.IsZero() })
	if err := svc.SendDTMF(ctx, "5"); err != nil {
		t.Fatal(err)
	}
	if err := svc.Hangup(ctx); err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{"dial 13900000000", "answer", "dtmf 5", "hangup"} {
		if !line.done(s) {
			t.Fatalf("line was not asked to %s: %q", s, line.did)
		}
	}
	for _, cmd := range []string{"ATD", "ATA", "AT+CHUP", "AT+VTS"} {
		if fake.saw(cmd) {
			t.Fatalf("the module got %s", cmd)
		}
	}
}

func TestHostChangesTriggerUpdate(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		line := newFakeLine()
		svc, _, _, _ := hostService(t, line)
		synctest.Wait() // the service has nothing else to do
		line.set(func(f *fakeLine) {
			f.calls = []modem.Call{{ID: 4, Incoming: true, State: modem.CallIncoming, Number: "13900000002"}}
		})
		synctest.Wait() // no time passes: it is the change that has the service look
		if c := currentCalls(svc); len(c) != 1 {
			t.Fatalf("calls %+v", c)
		}
	})
}

func TestHostAudioUsesLine(t *testing.T) {
	line := newFakeLine()
	ours, theirs := net.Pipe()
	defer theirs.Close()
	line.audio = ours
	svc, fake, _, _ := hostService(t, line)
	go io.Copy(io.Discard, theirs)
	if err := svc.Dial(context.Background(), "13900000000"); err != nil {
		t.Fatal(err)
	}
	if svc.Snapshot().Audio.Error != "" {
		t.Fatalf("audio error before the answer: %q", svc.Snapshot().Audio.Error)
	}
	line.set(func(f *fakeLine) { f.calls[0].State = modem.CallActive })
	waitFor(t, "audio", func() bool { return svc.Snapshot().Audio.Active })
	stream := svc.AttachAudio()
	defer stream.Close()
	go theirs.Write(make([]byte, 2*audioFrame))
	select {
	case <-stream.Frames():
	case <-time.After(2 * time.Second):
		t.Fatal("no audio from the line")
	}
	if fake.saw("AT+QPCMV") {
		t.Fatal("the module got AT+QPCMV")
	}
}

func TestHostSnapshotState(t *testing.T) {
	line := newFakeLine()
	svc, _, cancel, done := hostService(t, line)
	if hv := svc.Snapshot().HostVoice; hv == nil || !hv.Registered {
		t.Fatalf("host voice %+v", hv)
	}
	line.set(func(f *fakeLine) { f.state = HostVoiceState{Error: "登记被拒", Since: time.Now()} })
	waitFor(t, "state", func() bool {
		hv := svc.Snapshot().HostVoice
		return hv != nil && !hv.Registered && hv.Error == "登记被拒"
	})
	cancel()
	<-done
	line.mu.Lock()
	closed := line.closed
	line.mu.Unlock()
	if !closed {
		t.Fatal("line not closed")
	}
	if svc.Snapshot().HostVoice != nil {
		t.Fatal("host voice state left after the session")
	}
}

func TestNoHostUnchanged(t *testing.T) {
	svc, fake, _, _ := hostService(t, nil)
	if svc.Snapshot().HostVoice != nil {
		t.Fatal("host voice state without a factory")
	}
	if err := svc.Dial(context.Background(), "13900000000"); err != nil {
		t.Fatal(err)
	}
	if !fake.saw("ATD13900000000;") {
		t.Fatal("no ATD")
	}
}

func TestHostFactoryErrorKeepsModule(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "h.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	fake := newHealthModem(t)
	host, device := net.Pipe()
	go fake.serve(device)
	opts := Options{Storage: "ME", ScanStorages: []string{"ME"}, DeleteAfterSave: true, PollInterval: time.Hour,
		HostVoice:   func(context.Context, HostVoiceEnv) (HostVoice, error) { return nil, errors.New("读不到 SIM 身份") },
		VoiceChoice: hostChosen}
	svc := New(opts, st, slog.New(slog.NewTextHandler(io.Discard, nil)))
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go svc.serve(ctx, host)
	waitFor(t, "SMS ready", func() bool { return svc.Snapshot().SMSReady })
	if err := svc.Dial(context.Background(), "13900000000"); err != nil {
		t.Fatal(err)
	}
	if !fake.saw("ATD13900000000;") {
		t.Fatal("no ATD")
	}
	events, err := st.RecentEvents(context.Background(), 20)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, e := range events {
		found = found || (e.Level == "warn" && strings.Contains(e.Text, "主机通话没有启用（读不到 SIM 身份），继续用模块通话"))
	}
	if !found {
		t.Fatalf("events %+v", events)
	}
}

// A factory that rebooted the module ends the session as a health reboot
// does: without the "connection lost" warning.
func TestHostFactoryRebootEndsSessionQuietly(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "h.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	fake := newHealthModem(t)
	host, device := net.Pipe()
	go fake.serve(device)
	opts := Options{Storage: "ME", ScanStorages: []string{"ME"}, DeleteAfterSave: true, PollInterval: time.Hour,
		HostVoice: func(context.Context, HostVoiceEnv) (HostVoice, error) { return nil, ErrHostVoiceRebooting }}
	svc := New(opts, st, slog.New(slog.NewTextHandler(io.Discard, nil)))
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	done := make(chan error, 1)
	go func() { done <- svc.serve(ctx, host) }()
	select {
	case err := <-done:
		if !errors.Is(err, errRestarting) {
			t.Fatalf("serve: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the session went on")
	}
	if svc.Snapshot().SMSReady {
		t.Fatal("SMS ready on a rebooting module")
	}
}
