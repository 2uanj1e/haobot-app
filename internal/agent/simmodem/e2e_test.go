package simmodem_test

import (
	"context"
	"log/slog"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/f0rmatting/haobot/internal/agent/notify"
	"github.com/f0rmatting/haobot/internal/agent/service"
	"github.com/f0rmatting/haobot/internal/agent/simmodem"
	"github.com/f0rmatting/haobot/internal/agent/store"
	"github.com/f0rmatting/haobot/internal/agent/transport"
)

func eventually(t *testing.T, timeout time.Duration, condition func() bool) {
	t.Helper()
	deadline := time.NewTimer(timeout)
	defer deadline.Stop()
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	for !condition() {
		select {
		case <-tick.C:
		case <-deadline.C:
			t.Fatal("condition still false after", timeout)
		}
	}
}

func online(m *service.Manager) int {
	n := 0
	for _, svc := range m.Services() {
		if snap := svc.Snapshot(); snap.Connected && snap.SMSReady {
			n++
		}
	}
	return n
}

func serviceFor(m *service.Manager, imei string) *service.Service {
	for _, svc := range m.Services() {
		if svc.Snapshot().Identity.IMEI == imei {
			return svc
		}
	}
	return nil
}

func startSimulator(t *testing.T, n int, notifier *notify.Notifier, onCall func(service.CallEvent)) (context.Context, *service.Manager, *store.Store) {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "sim.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	previous := simmodem.Default
	hub := simmodem.NewHub(n)
	simmodem.Default = hub
	log := slog.New(slog.DiscardHandler)
	opts := service.Options{
		PollInterval: time.Second, Storage: "ME", ScanStorages: []string{"ME"}, DeleteAfterSave: true,
		OnCall:        onCall,
		VoiceRecovery: 200 * time.Millisecond,
	}
	ctx, cancel := context.WithCancel(context.Background())
	var workers sync.WaitGroup
	if notifier != nil {
		notifier.Store, notifier.Log = st, log
		opts.OnMessages = notifier.Messages
		workers.Go(func() { notifier.Run(ctx) })
	}
	m := service.NewManager(opts, nil, transport.KindSim, st, log)
	workers.Go(func() { m.Run(ctx) })
	t.Cleanup(func() {
		cancel()
		workers.Wait()
		// Services may still be opening a port when discovery stops.
		eventually(t, 10*time.Second, func() bool { return len(m.Services()) == 0 })
		for _, name := range hub.Names() {
			dev := hub.Device(name)
			eventually(t, 10*time.Second, func() bool { return !dev.ATOpen() && !dev.AudioOpen() })
		}
		simmodem.Default = previous
	})
	return ctx, m, st
}

// TestBackendOnSimulator checks device discovery and SMS delivery through the manager.
func TestBackendOnSimulator(t *testing.T) {
	ctx, m, st := startSimulator(t, 2, nil, nil)
	eventually(t, 10*time.Second, func() bool { return online(m) == 2 })
	configs, err := transport.Discover(transport.KindSim)
	if err != nil || len(configs) != 2 {
		t.Fatalf("discovery = %+v, error = %v", configs, err)
	}
	for i, name := range []string{"sim0", "sim1"} {
		cfg := configs[i]
		if cfg != (transport.Config{Kind: transport.KindSim, Device: name, Model: "EC20"}) ||
			cfg.Key() != "sim:"+name || cfg.Describe() != "sim "+name {
			t.Fatalf("unexpected endpoint: %+v, %q, %q", cfg, cfg.Key(), cfg.Describe())
		}
		if err := transport.Reset(cfg); err != nil {
			t.Fatal(err)
		}
	}
	dev := simmodem.Default.Device("sim0")
	svc := serviceFor(m, "866000000001001")
	if svc == nil {
		t.Fatal("sim0 IMEI missing from the manager")
	}
	snap := svc.Snapshot()
	if !snap.Connected || !snap.SMSReady || !snap.Modem.Registered || snap.LastError != "" {
		t.Fatalf("sim0 not healthy: %+v", snap)
	}
	if snap.Modem.Model != "Quectel EC20F" || snap.Modem.Revision != "EC20CEFAGR08A03M4G" {
		t.Fatalf("model %q revision %q", snap.Modem.Model, snap.Modem.Revision)
	}
	if snap.Identity.Number != "13800001001" || snap.Identity.IMSI != "460000000001001" || snap.Identity.ICCID != "89860000000000001001" {
		t.Fatalf("unexpected identity: %+v", snap.Identity)
	}

	const short = "【银行】验证码 654321，5 分钟内有效"
	long := strings.Repeat("长短信测试。", 40)
	if err := dev.ReceiveSMS("10690000", short); err != nil {
		t.Fatal(err)
	}
	if err := dev.ReceiveSMS("13900000001", long); err != nil {
		t.Fatal(err)
	}
	eventually(t, 10*time.Second, func() bool {
		msgs, total, err := st.ListMessages(ctx, store.Filter{}, 10, 0)
		if err != nil {
			t.Fatal(err)
		}
		if total != 2 {
			return false
		}
		var gotShort, gotLong bool
		for _, msg := range msgs {
			if msg.DeviceID != dev.IMEI() || msg.Direction != store.DirectionIn {
				t.Fatalf("unexpected message owner %q or direction %q", msg.DeviceID, msg.Direction)
			}
			switch msg.Sender {
			case "10690000":
				gotShort = msg.Body == short && msg.Complete
			case "13900000001":
				gotLong = msg.Body == long && msg.Parts > 1 && msg.Complete
			}
		}
		return gotShort && gotLong
	})
	eventually(t, 10*time.Second, func() bool { return dev.Stored() == 0 })

	out, err := svc.Send(ctx, "13900000001", "收到，谢谢")
	if err != nil {
		t.Fatal(err)
	}
	eventually(t, 10*time.Second, func() bool {
		msg, err := st.GetMessage(ctx, out.ID)
		if err != nil || msg.Status == store.StatusFailed {
			t.Fatalf("send failed: %v %s", err, msg.Error)
		}
		return msg.Status == store.StatusSent
	})
	sent := dev.Sent()
	if len(sent) != 1 || sent[0].To != "13900000001" || sent[0].Text != "收到，谢谢" || sent[0].At.IsZero() {
		t.Fatalf("unexpected send history: %+v", sent)
	}

	// A multipart send to our own number must come back as one complete message.
	if _, err := svc.Send(ctx, dev.Number(), long); err != nil {
		t.Fatal(err)
	}
	eventually(t, 10*time.Second, func() bool {
		msgs, total, err := st.ListMessages(ctx, store.Filter{DeviceID: dev.IMEI(), Sender: dev.Number()}, 10, 0)
		if err != nil {
			t.Fatal(err)
		}
		var incoming, outgoing bool
		for _, msg := range msgs {
			if msg.Body == long && msg.Direction == store.DirectionIn && msg.Parts > 1 && msg.Complete {
				incoming = true
			}
			if msg.Direction == store.DirectionOut && msg.Status == store.StatusSent {
				outgoing = true
			}
		}
		return total == 2 && incoming && outgoing
	})
	if sent := dev.Sent(); len(sent) != 2 || sent[1].To != dev.Number() || sent[1].Text != long {
		t.Fatalf("multipart send history: %+v", sent)
	}

	other := serviceFor(m, "866000000001002")
	if other == nil {
		t.Fatal("sim1 IMEI missing from the manager")
	}
	_, count, err := st.ListMessages(ctx, store.Filter{DeviceID: other.DeviceID()}, 10, 0)
	if err != nil || count != 0 || len(simmodem.Default.Device("sim1").Sent()) != 0 {
		t.Fatalf("sim1 messages = %d, error = %v, want empty inbox and send history", count, err)
	}
}
