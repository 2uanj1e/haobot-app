package service

import (
	"bufio"
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/warthog618/sms"
	"github.com/warthog618/sms/encoding/tpdu"

	"github.com/f0rmatting/haobot/internal/agent/modem"
	"github.com/f0rmatting/haobot/internal/agent/store"
)

// sendingModem is a ready modem with an empty inbox that accepts AT+CMGS.
type sendingModem struct {
	mu   sync.Mutex
	sent []string
	fail bool
}

func (f *sendingModem) serve(device net.Conn) {
	reader := bufio.NewReader(device)
	for {
		cmd, err := reader.ReadString('\r')
		if err != nil {
			return
		}
		cmd = strings.TrimSuffix(cmd, "\r")
		reply := "OK"
		switch {
		case cmd == "AT+CGSN":
			reply = "866123456789012\r\nOK"
		case cmd == "ATI":
			reply = "Quectel\r\nEC20F\r\nRevision: X\r\nOK"
		case cmd == "AT+CPIN?":
			reply = "+CPIN: READY\r\nOK"
		case strings.HasPrefix(cmd, "AT+CMGS="):
			io.WriteString(device, "\r\n> ")
			payload, err := reader.ReadString('\x1a')
			if err != nil {
				return
			}
			f.mu.Lock()
			f.sent = append(f.sent, payload)
			fail := f.fail
			f.mu.Unlock()
			reply = "+CMGS: 7\r\nOK"
			if fail {
				reply = "+CMS ERROR: 500"
			}
		}
		if _, err := io.WriteString(device, "\r\n"+reply+"\r\n"); err != nil {
			return
		}
	}
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestSendThroughRunningService(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "send.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	fake := &sendingModem{}
	host, device := net.Pipe()
	go fake.serve(device)
	svc := New(Options{Storage: "ME", ScanStorages: []string{"ME"}, PollInterval: time.Minute}, st, slog.New(slog.NewTextHandler(io.Discard, nil)))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go svc.serve(ctx, host)
	waitFor(t, "SMS ready", func() bool { return svc.Snapshot().SMSReady })

	if id := svc.DeviceID(); id != "866123456789012" {
		t.Fatalf("device id = %q", id)
	}
	if dev, _ := st.GetDevice(ctx, "866123456789012"); dev.Name != "EC20F-9012" {
		t.Fatalf("default device name = %q", dev.Name)
	}
	msg, err := svc.Send(ctx, "138 0013 8000", "你好，收到")
	if err != nil {
		t.Fatal(err)
	}
	if msg.Status != store.StatusSending || msg.Peer != "13800138000" {
		t.Fatalf("queued message = %+v", msg)
	}
	waitFor(t, "sent status", func() bool {
		m, _ := st.GetMessage(ctx, msg.ID)
		return m.Status == store.StatusSent
	})

	fake.mu.Lock()
	fake.fail = true
	fake.mu.Unlock()
	failed, _ := svc.Send(ctx, "13800138000", "再试一次")
	waitFor(t, "failed status", func() bool {
		m, _ := st.GetMessage(ctx, failed.ID)
		return m.Status == store.StatusFailed && m.Error != ""
	})
	fake.mu.Lock()
	fake.fail = false
	fake.mu.Unlock()
	m, _ := st.GetMessage(ctx, failed.ID)
	if _, err := svc.Resend(ctx, m); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "resent", func() bool {
		m, _ := st.GetMessage(ctx, failed.ID)
		return m.Status == store.StatusSent
	})
	if _, err := svc.Send(ctx, "not a number", "x"); err == nil {
		t.Fatal("invalid number accepted")
	}
}

// sendAndWait sends an SMS and returns how it went.
func sendAndWait(t *testing.T, svc *Service, to, text string) store.Message {
	t.Helper()
	msg, err := svc.Send(context.Background(), to, text)
	if err != nil {
		t.Fatal(err)
	}
	return outcomeOf(t, svc, msg.ID)
}

func outcomeOf(t *testing.T, svc *Service, id int64) store.Message {
	t.Helper()
	var msg store.Message
	waitFor(t, "how the SMS went", func() bool {
		msg, _ = svc.store.GetMessage(context.Background(), id)
		return msg.Status == store.StatusSent || msg.Status == store.StatusFailed
	})
	return msg
}

// With a host line the messages go through it, all parts in order and one
// message after the other, and never through the module.
func TestSendThroughHostLine(t *testing.T) {
	line := newFakeLine()
	svc, fake, _, _ := hostService(t, line)
	long := strings.Repeat("长短信测试。", 40)
	for _, text := range []string{"你好", long} {
		if m := sendAndWait(t, svc, "13800138000", text); m.Status != store.StatusSent {
			t.Fatalf("%.10s: %+v", text, m)
		}
	}
	line.mu.Lock()
	parts := make([]tpdu.TPDU, len(line.sent))
	for i, p := range line.sent {
		parts[i].Direction = tpdu.MO
		if err := parts[i].UnmarshalBinary(p); err != nil {
			t.Fatal(err)
		}
		if to := parts[i].DA.Number(); to != "13800138000" {
			t.Errorf("part %d is to %s", i, to)
		}
	}
	line.mu.Unlock()
	if len(parts) != 5 {
		t.Fatalf("%d parts, want 1 and 4", len(parts))
	}
	for i, want := range []string{"你好", long} {
		of := parts[:1]
		if i == 1 {
			of = parts[1:]
		}
		all := make([]*tpdu.TPDU, len(of))
		for j := range of {
			all[j] = &of[j]
			if _, seq, _, _ := of[j].ConcatInfo(); i == 1 && seq != j+1 {
				t.Errorf("part %d is the message's part %d", j+1, seq)
			}
		}
		if got, err := sms.Decode(all); err != nil || string(got) != want {
			t.Errorf("message %d: %q, %v", i, got, err)
		}
	}

	// The third part of the next one fails: what follows is not sent.
	n := 0
	line.set(func(f *fakeLine) {
		f.sent = nil
		f.send = func(context.Context) error {
			if n++; n == 3 {
				return errors.New("网络拥挤")
			}
			return nil
		}
	})
	if m := sendAndWait(t, svc, "13800138000", long); m.Status != store.StatusFailed || m.Error != "第 3/4 段发送失败：网络拥挤" || n != 3 {
		t.Errorf("%s %s after %d parts", m.Status, m.Error, n)
	}
	if m := sendAndWait(t, svc, "13800138000", "好"); m.Status != store.StatusSent {
		t.Errorf("the one after it: %+v", m)
	}
	line.set(func(f *fakeLine) { f.send = func(context.Context) error { return errors.New("网络拥挤") } })
	if m := sendAndWait(t, svc, "13800138000", "好"); m.Status != store.StatusFailed || m.Error != "网络拥挤" {
		t.Errorf("a single part: %s %s", m.Status, m.Error)
	}
	if fake.saw("AT+CMGS") {
		t.Error("the module was told to send")
	}
}

// Everything else goes on while the network takes its time over a message.
func TestHostSendDoesNotBlock(t *testing.T) {
	line := newFakeLine()
	release, sending := make(chan struct{}), make(chan struct{}, 8)
	line.send = func(context.Context) error {
		sending <- struct{}{}
		<-release
		return nil
	}
	svc, _, _, _ := hostService(t, line)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	first, err := svc.Send(ctx, "13800138000", "一")
	if err != nil {
		t.Fatal(err)
	}
	<-sending
	second, err := svc.Send(ctx, "13800138000", "二")
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.Dial(ctx, "13900000000"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "dialing", func() bool { return len(currentCalls(svc)) == 1 })
	line.set(func(f *fakeLine) { f.calls = nil })
	waitFor(t, "the end of the call", func() bool { return len(currentCalls(svc)) == 0 })
	line.mu.Lock()
	n := len(line.sent)
	line.mu.Unlock()
	if n != 1 {
		t.Errorf("%d messages at the line at once", n)
	}
	close(release)
	for _, id := range []int64{first.ID, second.ID} {
		if m := outcomeOf(t, svc, id); m.Status != store.StatusSent {
			t.Errorf("%+v", m)
		}
	}
}

// A message that waited long for its turn still gets the whole time to go, or
// it could be cut off with the network about to report, and be sent again; one
// whose turn does not come is not sent.
func TestHostSendQueue(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		was := sendTimeout
		sendTimeout = 600 * time.Millisecond
		defer func() { sendTimeout = was }()
		line := newFakeLine()
		sending := make(chan time.Duration, 8)
		hold := make(chan struct{})
		line.send = func(ctx context.Context) error {
			end, _ := ctx.Deadline()
			sending <- time.Until(end)
			<-hold
			return nil
		}
		svc, _, _, _ := hostService(t, line)
		send := func(text string) int64 {
			t.Helper()
			msg, err := svc.Send(context.Background(), "13800138000", text)
			if err != nil {
				t.Fatal(err)
			}
			return msg.ID
		}
		first := send("一")
		<-sending
		second := send("二")
		time.Sleep(400 * time.Millisecond)
		hold <- struct{}{}
		if left := <-sending; left < partTimeout-time.Second {
			t.Errorf("the second has %v left", left)
		}
		third := send("三")
		if m := outcomeOf(t, svc, third); m.Status != store.StatusFailed || m.Error != errSendQueue.Error() {
			t.Errorf("the third: %s %s", m.Status, m.Error)
		}
		close(hold)
		for _, id := range []int64{first, second} {
			if m := outcomeOf(t, svc, id); m.Status != store.StatusSent {
				t.Errorf("%+v", m)
			}
		}
		line.mu.Lock()
		defer line.mu.Unlock()
		if len(line.sent) != 2 {
			t.Errorf("%d messages sent, want 2", len(line.sent))
		}
	})
}

// Nothing is sent while the line has no registration.
func TestHostSendUnregistered(t *testing.T) {
	line := newFakeLine()
	svc, fake, _, _ := hostService(t, line)
	line.set(func(f *fakeLine) { f.state = HostVoiceState{Since: time.Now()} })
	waitFor(t, "the line's state", func() bool { hv := svc.Snapshot().HostVoice; return hv != nil && !hv.Registered })
	if _, err := svc.Send(context.Background(), "13800138000", "你好"); !errors.Is(err, errHostNoSMS) {
		t.Errorf("error %v", err)
	}
	if fake.saw("AT+CMGS") || len(line.sent) != 0 {
		t.Error("sent all the same")
	}
}

// A module whose own VoLTE is off hangs when it is to send: it gets nothing,
// whether the snapshot knows of the setting yet or not.
func TestNoSendByModuleWithoutIMS(t *testing.T) {
	svc, _, fake, _ := healthService(t, Options{})
	fake.set(func(f *healthModem) { f.ims = "2,0" })
	if m := sendAndWait(t, svc, "13800138000", "你好"); m.Status != store.StatusFailed || m.Error != errModuleNoSMS.Error() {
		t.Errorf("%s %s", m.Status, m.Error)
	}
	if err := svc.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the module's VoLTE", func() bool { return svc.Snapshot().Voice.Module == ModuleIMSOff })
	if _, err := svc.Send(context.Background(), "13800138000", "你好"); !errors.Is(err, errModuleNoSMS) {
		t.Errorf("error %v", err)
	}
	if fake.saw("AT+CMGS") {
		t.Error("the module was told to send")
	}
	// With its VoLTE on it sends, also before that is ready.
	for _, ims := range []string{"1,0", "1,1", "2,1"} {
		fake.set(func(f *healthModem) { f.ims = ims })
		if err := svc.Refresh(context.Background()); err != nil {
			t.Fatal(err)
		}
		waitFor(t, "the module's VoLTE", func() bool { return svc.Snapshot().Voice.Module != ModuleIMSOff })
		if m := sendAndWait(t, svc, "13800138000", "你好"); m.Status != store.StatusSent {
			t.Errorf("VoLTE %s: %s %s", ims, m.Status, m.Error)
		}
	}
	// Nor does it get one while a switch back to it did not work out and its
	// VoLTE is not ready.
	sent := fake.count("AT+CMGS")
	fake.set(func(f *healthModem) { f.ims = "1,0" })
	svc.update(func(snap *Snapshot) { snap.Voice.Problem = "重启模组没有回应" })
	if m := sendAndWait(t, svc, "13800138000", "你好"); m.Status != store.StatusFailed || m.Error != errModuleSoon.Error() {
		t.Errorf("not restarted: %s %s", m.Status, m.Error)
	}
	if n := fake.count("AT+CMGS"); n != sent {
		t.Errorf("%d messages given to the module", n-sent)
	}
	fake.set(func(f *healthModem) { f.ims = "1,1" })
	if m := sendAndWait(t, svc, "13800138000", "你好"); m.Status != store.StatusSent {
		t.Errorf("ready again: %s %s", m.Status, m.Error)
	}
}

// A module that does not say whether its VoLTE is on may be one that hangs.
func TestNoSendByMuteModule(t *testing.T) {
	svc, _, fake, _ := healthService(t, Options{})
	fake.set(func(f *healthModem) { f.mute = `AT+QCFG="ims"` })
	if m := sendAndWait(t, svc, "13800138000", "你好"); m.Status != store.StatusFailed || m.Error != errModuleMute.Error() {
		t.Errorf("%s %s", m.Status, m.Error)
	}
	if fake.saw("AT+CMGS") {
		t.Error("the module was told to send")
	}
}

// The network may take long over each forwarding setting. A call through the
// host shows between them.
func TestForwardingDoesNotHideCalls(t *testing.T) {
	line := newFakeLine()
	svc, fake, _, _ := hostService(t, line)
	fake.set(func(f *healthModem) { f.mute = "AT+CCFC=" }) // the test answers instead
	got := make(chan int, 1)
	go func() {
		all, _ := svc.Forwarding(context.Background())
		got <- len(all)
	}()
	for i := 1; i <= 4; i++ {
		waitFor(t, "a query", func() bool { return fake.count("AT+CCFC=") == i })
		switch i {
		case 1:
			line.set(func(f *fakeLine) {
				f.calls = []modem.Call{{ID: 1, Incoming: true, State: modem.CallIncoming, Number: "13900000000"}}
			})
		case 4:
			if len(currentCalls(svc)) != 1 {
				t.Error("the call does not show until the last query is over")
			}
		}
		fake.mu.Lock()
		device := fake.device
		fake.mu.Unlock()
		if _, err := io.WriteString(device, "\r\n+CCFC: 0,1\r\n\r\nOK\r\n"); err != nil {
			t.Fatal(err)
		}
	}
	if n := <-got; n != 4 {
		t.Errorf("%d settings", n)
	}
}
