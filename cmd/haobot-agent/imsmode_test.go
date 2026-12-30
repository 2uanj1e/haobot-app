package main

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/f0rmatting/haobot/internal/agent/modem"
	"github.com/f0rmatting/haobot/internal/agent/simmodem"
)

// modeHub is probeHub with a module that takes the VoLTE setting only at a
// quick reboot, as a real EC20 does, and ims-mode's waits shortened.
func modeHub(t *testing.T) (*simmodem.Hub, *simmodem.Device) {
	t.Helper()
	hub, d := probeHub(t)
	d.SetIMSNeedsRestart(true)
	d.SetRebootTime(50 * time.Millisecond)
	poll, reopen, drop := modePoll, modeReopen, modeDrop
	modePoll, modeReopen, modeDrop = 20*time.Millisecond, 20*time.Millisecond, 10*time.Second
	t.Cleanup(func() { modePoll, modeReopen, modeDrop = poll, reopen, drop })
	return hub, d
}

func runMode(t *testing.T, ctx context.Context, action string, out *probeOut) error {
	t.Helper()
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	return imsMode(ctx, modeOptions{Transport: simProbe, Action: action, Settle: 300 * time.Millisecond, Wait: 2 * time.Second}, out)
}

// simIMS reads the module's VoLTE setting and readiness once it is back.
func simIMS(t *testing.T, hub *simmodem.Hub) (int, bool) {
	t.Helper()
	d := hub.Device("sim0")
	deadline := time.Now().Add(3 * time.Second)
	for d.Rebooting() || d.ATOpen() {
		if time.Now().After(deadline) {
			t.Fatal("the module stays away")
		}
		time.Sleep(5 * time.Millisecond)
	}
	port, err := hub.Open("sim0")
	if err != nil {
		t.Fatal(err)
	}
	s := modem.NewSession(port)
	defer s.Close()
	mode, ready, err := modem.New(s).IMSMode(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return mode, ready
}

func TestIMSModeShow(t *testing.T) {
	hub, d := modeHub(t)
	var out probeOut
	if err := runMode(t, context.Background(), "show", &out); err != nil {
		t.Fatal(err)
	}
	mustSay(t, out.String(), "VoLTE 设置 0，模组自带 IMS 就绪", "cid 5（ims", "运营商配置：Volte_OpenMkt-Commercial-CMCC")
	if d.Reboots() != 0 {
		t.Fatal("show rebooted the module")
	}
	if mode, ready := simIMS(t, hub); mode != 0 || !ready {
		t.Fatalf("after show: %d,%v", mode, ready)
	}
}

func TestIMSModeHostSwitches(t *testing.T) {
	hub, d := modeHub(t)
	var out probeOut
	if err := runMode(t, context.Background(), "host", &out); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	mustSay(t, out.String(), "VoLTE 设成 2", "重启模组", "模组回来了", "已切到主机方式")
	if mode, ready := simIMS(t, hub); mode != 2 || ready {
		t.Fatalf("after host: %d,%v, want 2,false", mode, ready)
	}
	if d.Reboots() != 1 {
		t.Fatalf("%d reboots, want 1", d.Reboots())
	}
}

func TestIMSModeHostAlready(t *testing.T) {
	_, d := modeHub(t)
	d.SetIMSNeedsRestart(false)
	var out probeOut
	if err := runMode(t, context.Background(), "host", &out); err != nil {
		t.Fatal(err)
	}
	if err := runMode(t, context.Background(), "host", &out); err != nil {
		t.Fatal(err)
	}
	mustSay(t, out.String(), "已经是主机方式，不重启")
	if d.Reboots() != 1 {
		t.Fatalf("%d reboots, want only the first switch's", d.Reboots())
	}
}

func TestIMSModeHostStillReady(t *testing.T) {
	_, d := modeHub(t)
	d.ForceIMSOn(true)
	var out probeOut
	err := runMode(t, context.Background(), "host", &out)
	if err == nil {
		t.Fatalf("switched although the module's IMS stays on:\n%s", out.String())
	}
	mustSay(t, out.String(), "还就绪，没切过去")
	if d.Reboots() != 1 {
		t.Fatalf("%d reboots, want 1", d.Reboots())
	}
}

func TestIMSModeModuleUsesOne(t *testing.T) {
	hub, d := modeHub(t)
	d.ZeroKeepsIMSOff(true)
	var out probeOut
	if err := runMode(t, context.Background(), "host", &out); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	if err := runMode(t, context.Background(), "module", &out); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	mustSay(t, out.String(), "VoLTE 设成 1", "模组自带 VoLTE 回来了")
	if mode, ready := simIMS(t, hub); mode != 1 || !ready {
		t.Fatalf("after module: %d,%v, want 1,true", mode, ready)
	}
	if d.Reboots() != 2 {
		t.Fatalf("%d reboots, want 2", d.Reboots())
	}
	if err := runMode(t, context.Background(), "module", &out); err != nil {
		t.Fatal(err)
	}
	mustSay(t, out.String(), "已经是模组方式，不重启")
}

func TestIMSModeInterruptedBeforeReboot(t *testing.T) {
	hub, d := modeHub(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	d.OnIMSSet(func() {
		d.OnIMSSet(nil) // the put-back must not cancel again
		cancel()
	})
	var out probeOut
	if err := runMode(t, ctx, "host", &out); err == nil {
		t.Fatalf("no error after the interruption:\n%s", out.String())
	}
	mustSay(t, out.String(), "被打断，VoLTE 设回 0，没重启")
	time.Sleep(200 * time.Millisecond)
	if d.Reboots() != 0 || d.Rebooting() {
		t.Fatal("the module rebooted")
	}
	if mode, ready := simIMS(t, hub); mode != 0 || !ready {
		t.Fatalf("after the interruption: %d,%v, want 0,true", mode, ready)
	}
}

func TestIMSModeInterruptedAfterReboot(t *testing.T) {
	hub, d := modeHub(t)
	d.SetRebootTime(300 * time.Millisecond)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	out := probeOut{want: "重启模组", seen: make(chan struct{})}
	go func() {
		<-out.seen
		cancel()
	}()
	if err := runMode(t, ctx, "host", &out); err == nil {
		t.Fatalf("no error after the interruption:\n%s", out.String())
	}
	if !strings.Contains(out.String(), "要切回用 ims-mode module") {
		t.Fatalf("output:\n%s", out.String())
	}
	if mode, ready := simIMS(t, hub); mode != 2 || ready {
		t.Fatalf("after the reboot: %d,%v, want 2,false", mode, ready)
	}
}

// A real EC20 answers OK and keeps answering a moment before it drops off
// USB: the old port must not be taken for the rebooted module.
func TestIMSModeWaitsForDrop(t *testing.T) {
	hub, d := modeHub(t)
	d.SetDropDelay(300 * time.Millisecond)
	var out probeOut
	if err := runMode(t, context.Background(), "host", &out); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	mustSay(t, out.String(), "已切到主机方式")
	if d.Reboots() != 1 {
		t.Fatalf("%d reboots, want 1", d.Reboots())
	}
	if mode, ready := simIMS(t, hub); mode != 2 || ready {
		t.Fatalf("after host: %d,%v, want 2,false", mode, ready)
	}
}

func TestIMSModeRebootRefused(t *testing.T) {
	hub, d := modeHub(t)
	d.RefuseReboot(true)
	var out probeOut
	if err := runMode(t, context.Background(), "host", &out); err == nil {
		t.Fatalf("no error:\n%s", out.String())
	}
	mustSay(t, out.String(), "模组拒绝重启", "VoLTE 设回 0，没重启")
	if d.Reboots() != 0 {
		t.Fatalf("%d reboots", d.Reboots())
	}
	d.RefuseReboot(false)
	if mode, _ := simIMS(t, hub); mode != 0 {
		t.Fatalf("setting %d, want 0 back", mode)
	}
}

func TestIMSModeNoDrop(t *testing.T) {
	_, d := modeHub(t)
	modeDrop = 200 * time.Millisecond
	d.SetDropDelay(time.Second)
	var out probeOut
	if err := runMode(t, context.Background(), "host", &out); err == nil {
		t.Fatalf("no error:\n%s", out.String())
	}
	mustSay(t, out.String(), "内没掉线")
	deadline := time.Now().Add(3 * time.Second)
	for d.Reboots() == 0 && time.Now().Before(deadline) { // let the late reboot finish
		time.Sleep(10 * time.Millisecond)
	}
}

func TestIMSModeRebootRefusedNothingToUndo(t *testing.T) {
	hub, d := modeHub(t)
	port, err := hub.Open("sim0")
	if err != nil {
		t.Fatal(err)
	}
	s := modem.NewSession(port)
	if err := modem.New(s).SetIMSMode(context.Background(), modem.IMSOff); err != nil {
		t.Fatal(err)
	}
	s.Close()
	d.RefuseReboot(true)
	var out probeOut
	if err := runMode(t, context.Background(), "host", &out); err == nil {
		t.Fatalf("no error:\n%s", out.String())
	}
	mustSay(t, out.String(), "模组拒绝重启", "什么都没改")
	d.RefuseReboot(false)
	if mode, ready := simIMS(t, hub); mode != 2 || !ready {
		t.Fatalf("%d,%v, want 2 not yet in effect", mode, ready)
	}
}
