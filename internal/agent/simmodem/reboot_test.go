package simmodem_test

import (
	"context"
	"io"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/f0rmatting/haobot/internal/agent/modem"
	"github.com/f0rmatting/haobot/internal/agent/simmodem"
)

// rebootHub is a one-device hub whose reboots are quick.
func rebootHub(t *testing.T) (*simmodem.Hub, *simmodem.Device) {
	t.Helper()
	h := simmodem.NewHub(1)
	d := h.Device("sim0")
	d.SetRebootTime(50 * time.Millisecond)
	return h, d
}

// rebootAndReopen reboots through m, waits for the device to come back and
// opens it again.
func rebootAndReopen(t *testing.T, h *simmodem.Hub, m *modem.Modem) *modem.Modem {
	t.Helper()
	d := h.Device("sim0")
	before := d.Reboots()
	if err := m.Reboot(context.Background()); err != nil {
		t.Fatalf("Reboot: %v", err)
	}
	// The old port may close after the device is back.
	deadline := time.Now().Add(10 * time.Second)
	for d.Reboots() == before || d.ATOpen() {
		if time.Now().After(deadline) {
			t.Fatal("the device did not come back")
		}
		time.Sleep(5 * time.Millisecond)
	}
	return openSimModem(t, h, "sim0")
}

func imsState(t *testing.T, m *modem.Modem) (int, bool) {
	t.Helper()
	mode, ready, err := m.IMSMode(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return mode, ready
}

func TestRebootDropsPorts(t *testing.T) {
	h, d := rebootHub(t)
	defer h.Close()
	// The simulated core starts with the first QMI port; its goroutines stay
	// out of the bubble, whose clock holds the reboot until all has been tried.
	link, err := h.OpenQMI("sim0")
	if err != nil {
		t.Fatal(err)
	}
	link.Close()
	synctest.Test(t, func(t *testing.T) {
		port, err := h.Open("sim0")
		if err != nil {
			t.Fatal(err)
		}
		defer port.Close()
		if _, err := io.WriteString(port, "AT+CFUN=1,1\r"); err != nil {
			t.Fatal(err)
		}
		var got strings.Builder
		buf := make([]byte, 64)
		for {
			n, err := port.Read(buf)
			got.Write(buf[:n])
			if err != nil {
				break
			}
		}
		if !strings.Contains(got.String(), "OK") {
			t.Fatalf("read %q before the drop, want the OK", got.String())
		}
		if _, err := h.Open("sim0"); err == nil || !strings.Contains(err.Error(), "正在重启") {
			t.Fatalf("Open while rebooting: %v", err)
		}
		if _, err := h.OpenQMI("sim0"); err == nil || !strings.Contains(err.Error(), "正在重启") {
			t.Fatalf("OpenQMI while rebooting: %v", err)
		}
		time.Sleep(50 * time.Millisecond)
		synctest.Wait()
		if d.Reboots() != 1 {
			t.Fatal("no reboot finished")
		}
		again, err := h.Open("sim0")
		if err != nil {
			t.Fatalf("Open after the reboot: %v", err)
		}
		again.Close()
	})
}

func TestRebootClosesQMI(t *testing.T) {
	h, _ := rebootHub(t)
	defer h.Close()
	m := openSimModem(t, h, "sim0")
	link, err := h.OpenQMI("sim0")
	if err != nil {
		t.Fatal(err)
	}
	defer link.Close()
	rebootAndReopen(t, h, m)
	if _, err := link.ReadPacket(make([]byte, 1500)); err == nil {
		t.Fatal("the QMI port still reads after the reboot")
	}
	l2, err := h.OpenQMI("sim0")
	if err != nil {
		t.Fatalf("OpenQMI after the reboot: %v", err)
	}
	l2.Close()
}

func TestIMSSettingAppliesAtReboot(t *testing.T) {
	h, d := rebootHub(t)
	d.SetIMSNeedsRestart(true)
	m := openSimModem(t, h, "sim0")
	if err := m.SetIMSMode(context.Background(), modem.IMSOff); err != nil {
		t.Fatal(err)
	}
	if mode, ready := imsState(t, m); mode != 2 || !ready {
		t.Fatalf("before the reboot: %d,%v, want 2,true", mode, ready)
	}
	m = rebootAndReopen(t, h, m)
	if mode, ready := imsState(t, m); mode != 2 || ready {
		t.Fatalf("after the reboot: %d,%v, want 2,false", mode, ready)
	}
}

func TestZeroKeepsIMSOff(t *testing.T) {
	h, d := rebootHub(t)
	d.SetIMSNeedsRestart(true)
	d.ZeroKeepsIMSOff(true)
	m := openSimModem(t, h, "sim0")
	ctx := context.Background()
	if err := m.SetIMSMode(ctx, modem.IMSOff); err != nil {
		t.Fatal(err)
	}
	m = rebootAndReopen(t, h, m)
	if err := m.SetIMSMode(ctx, modem.IMSByMBN); err != nil {
		t.Fatal(err)
	}
	m = rebootAndReopen(t, h, m)
	if mode, ready := imsState(t, m); mode != 0 || ready {
		t.Fatalf("0 after off: %d,%v, want 0,false", mode, ready)
	}
	if err := m.SetIMSMode(ctx, modem.IMSOn); err != nil {
		t.Fatal(err)
	}
	m = rebootAndReopen(t, h, m)
	if mode, ready := imsState(t, m); mode != 1 || !ready {
		t.Fatalf("1: %d,%v, want 1,true", mode, ready)
	}
}

func TestForceIMSOn(t *testing.T) {
	h, d := rebootHub(t)
	d.SetIMSNeedsRestart(true)
	d.ForceIMSOn(true)
	m := openSimModem(t, h, "sim0")
	if err := m.SetIMSMode(context.Background(), modem.IMSOff); err != nil {
		t.Fatal(err)
	}
	m = rebootAndReopen(t, h, m)
	if mode, ready := imsState(t, m); mode != 2 || !ready {
		t.Fatalf("forced on: %d,%v, want 2,true", mode, ready)
	}
}

func TestIMSSettingAtOnceByDefault(t *testing.T) {
	h, _ := rebootHub(t)
	m := openSimModem(t, h, "sim0")
	if err := m.SetIMSMode(context.Background(), modem.IMSOff); err != nil {
		t.Fatal(err)
	}
	if mode, ready := imsState(t, m); mode != 2 || ready {
		t.Fatalf("%d,%v, want 2,false at once", mode, ready)
	}
}
