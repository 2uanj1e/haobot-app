package service

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/f0rmatting/haobot/internal/agent/modem"
	"github.com/f0rmatting/haobot/internal/agent/store"
)

func TestCallLine(t *testing.T) {
	up := func(change func(*Snapshot)) Snapshot {
		s := Snapshot{Connected: true, Device: store.Device{ID: "d", Enabled: true},
			Modem: modem.Status{SIM: modem.SIMReady, Registered: true, Functionality: modem.FunFull, UpdatedAt: time.Now()},
			Voice: VoiceState{Checked: true, Module: ModuleIMSReady}}
		change(&s)
		return s
	}
	host := func(hv *HostVoiceState, problem string, module ModuleIMS) func(*Snapshot) {
		return func(s *Snapshot) {
			s.HostVoice, s.Voice.Choice.Host, s.Voice.Problem, s.Voice.Module = hv, true, problem, module
		}
	}
	for name, tc := range map[string]struct {
		snap   Snapshot
		state  LineState
		host   bool
		reason string
	}{
		"module":            {up(func(*Snapshot) {}), LineOK, false, ""},
		"module, no VoLTE":  {up(func(s *Snapshot) { s.Voice.Module = ModuleIMSWaiting }), LineOK, false, "VoLTE 还没就绪"},
		"module, unknown":   {up(func(s *Snapshot) { s.Voice.Module = ModuleIMSUnknown }), LineOK, false, ""},
		"module, VoLTE off": {up(func(s *Snapshot) { s.Voice.Module, s.Voice.Problem = ModuleIMSOff, "去点再试一次" }), LineDown, false, "VoLTE 关着"},
		"not switched back": {up(func(s *Snapshot) {
			s.Voice.Module, s.Voice.Problem, s.Voice.Choice.Set = ModuleIMSOff, "模组拒绝重启", true
		}), LineDown, false, "没切回模组通话：模组拒绝重启"},
		"host":               {up(host(&HostVoiceState{Registered: true}, "", ModuleIMSOff)), LineOK, true, ""},
		"host registering":   {up(host(&HostVoiceState{}, "", ModuleIMSOff)), LineStarting, true, "正在登记"},
		"host refused":       {up(host(&HostVoiceState{Error: "403"}, "", ModuleIMSOff)), LineDown, true, "主机没登记上，还在重试：403"},
		"host starting":      {up(host(nil, "", "")), LineStarting, true, "正在启动"},
		"host not made":      {up(host(nil, "数据口打不开", ModuleIMSReady)), LineOK, false, "暂时走模组：数据口打不开"},
		"host not made, off": {up(host(nil, "数据口打不开", ModuleIMSOff)), LineDown, true, "没启动：数据口打不开"},
		"unplugged":          {up(func(s *Snapshot) { s.Connected = false }), LineDown, false, "模组没连上"},
		"just connected":     {up(func(s *Snapshot) { s.Voice.Checked = false }), LineStarting, false, "正在读"},
		"disabled":           {up(func(s *Snapshot) { s.Device.Enabled, s.Connected = false, false }), LineOff, false, "已停用"},
		"airplane":           {up(func(s *Snapshot) { s.Modem.Functionality, s.Modem.Registered = 4, false }), LineOff, false, "飞行模式"},
		"no SIM":             {up(func(s *Snapshot) { s.Modem.SIM = modem.SIMAbsent }), LineDown, false, "SIM"},
		"PIN":                {up(func(s *Snapshot) { s.Modem.SIM = modem.SIMPIN }), LineDown, false, "PIN"},
		"no network":         {up(func(s *Snapshot) { s.Modem.Registered = false; host(&HostVoiceState{Registered: true}, "", "")(s) }), LineDown, true, "没连上运营商"},
	} {
		got := tc.snap.CallLine()
		if got.State != tc.state || got.Host != tc.host || !strings.Contains(got.Reason, tc.reason) || (tc.reason == "") != (got.Reason == "") {
			t.Errorf("%s: %+v", name, got)
		}
	}
}

func TestOutageLook(t *testing.T) {
	times := OutageTimes{Grace: 5 * time.Minute, Steady: time.Minute}
	start := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)
	ok, down := CallLine{State: LineOK}, CallLine{State: LineDown, Reason: "断了"}
	starting, off := CallLine{State: LineStarting, Reason: "正在登记"}, CallLine{State: LineOff}
	type at struct {
		min  float64
		line CallLine
		tell string // "", down or up
	}
	for name, steps := range map[string][]at{
		"a restart":       {{0, ok, ""}, {1, down, ""}, {2, starting, ""}, {4, ok, ""}, {5, ok, ""}, {20, ok, ""}},
		"down and up":     {{0, down, ""}, {4.9, down, ""}, {5, down, "down"}, {9, down, ""}, {30, ok, ""}, {30.5, ok, ""}, {31, ok, "up"}, {40, ok, ""}},
		"never starts":    {{0, starting, ""}, {5, starting, "down"}},
		"flapping":        {{0, down, ""}, {2, ok, ""}, {2.5, down, ""}, {5, down, "down"}, {6, ok, ""}, {6.5, down, ""}, {7, ok, ""}, {8, ok, "up"}},
		"short, twice":    {{0, down, ""}, {3, ok, ""}, {4, ok, ""}, {5, down, ""}, {9, down, ""}, {9.5, ok, ""}, {11, ok, ""}},
		"turned off":      {{0, down, ""}, {6, down, "down"}, {7, off, ""}, {8, ok, ""}, {10, ok, ""}},
		"off, never told": {{0, down, ""}, {3, off, ""}, {4, down, ""}, {8, down, ""}, {9, down, "down"}},
	} {
		c := &outageCard{}
		var id string
		for _, s := range steps {
			o := c.look(start.Add(time.Duration(s.min*float64(time.Minute))), times, s.line)
			got := ""
			switch {
			case o != nil && o.Until.IsZero():
				got, id = "down", o.ID
				if o.Reason != s.line.Reason && s.line.State == LineDown {
					t.Errorf("%s at %v: reason %q", name, s.min, o.Reason)
				}
			case o != nil:
				got = "up"
				if o.ID != id || id == "" {
					t.Errorf("%s: ended as %q, began as %q", name, o.ID, id)
				}
				if name == "down and up" && (!o.Since.Equal(start) || !o.Until.Equal(start.Add(30*time.Minute))) {
					t.Errorf("%s: %v to %v", name, o.Since, o.Until)
				}
			}
			if got != s.tell {
				t.Errorf("%s at %v min: told %q, want %q", name, s.min, got, s.tell)
			}
		}
	}
}

// The reason told is the last failure, not the try under way.
func TestOutageReason(t *testing.T) {
	times := OutageTimes{Grace: 5 * time.Minute, Steady: time.Minute}
	start, c := time.Now(), &outageCard{}
	c.look(start, times, CallLine{State: LineStarting, Reason: "正在登记"})
	c.look(start.Add(time.Minute), times, CallLine{State: LineDown, Reason: "网络拒绝"})
	if o := c.look(start.Add(6*time.Minute), times, CallLine{State: LineStarting, Reason: "正在登记"}); o == nil || o.Reason != "网络拒绝" {
		t.Fatalf("%+v", o)
	}
}

// An outage told before a restart of the program is not told again, and its
// end is; a spare module and a removed one are not watched.
func TestOutagesAcrossRestart(t *testing.T) {
	ctx := context.Background()
	times := OutageTimes{Grace: 5 * time.Minute, Steady: time.Minute}
	m, st := managerWith(t, "card", "spare")
	st.SeeDevice(ctx, store.Device{ID: "card", Name: "主号"}, time.Now())
	st.SeeDevice(ctx, store.Device{ID: "spare", Name: "备用"}, time.Now())
	set := func(m *Manager, id string, ok bool) {
		m.Device(id).update(func(s *Snapshot) {
			s.Device = store.Device{ID: id, Name: map[string]string{"card": "主号", "spare": "备用"}[id], Enabled: true}
			s.Connected = true
			s.Modem = modem.Status{SIM: modem.SIMAbsent, UpdatedAt: time.Now()}
			if ok {
				s.Modem.SIM, s.Modem.Registered = modem.SIMReady, true
			}
			s.Voice = VoiceState{Checked: true}
		})
	}
	set(m, "card", true)
	set(m, "spare", false)
	now := time.Now()
	m.loadOutages(ctx)
	look := func(m *Manager, min int) []Outage {
		return m.checkOutages(ctx, now.Add(time.Duration(min)*time.Minute), times)
	}
	if got := look(m, 0); got != nil || !m.Outage("card").IsZero() {
		t.Fatalf("told %+v", got)
	}
	set(m, "card", false)
	look(m, 1)
	if m.Outage("card").IsZero() || !m.Outage("spare").IsZero() {
		t.Fatal("the outage does not show, or the spare one's does")
	}
	got := look(m, 6)
	if len(got) != 1 || got[0].DeviceID != "card" || got[0].Device != "主号" || !strings.Contains(got[0].Reason, "SIM") {
		t.Fatalf("told %+v", got)
	}

	restarted := func(ids ...string) *Manager {
		m2, _ := managerWith(t, ids...)
		m2.store = st
		m2.loadOutages(ctx)
		return m2
	}
	m2 := restarted("card")
	set(m2, "card", false)
	if again := append(look(m2, 7), look(m2, 20)...); again != nil {
		t.Fatalf("told again %+v", again)
	}
	set(m2, "card", true)
	look(m2, 21)
	if up := look(m2, 22); len(up) != 1 || up[0].ID != got[0].ID || !up[0].Until.Equal(now.Add(21*time.Minute)) {
		t.Fatalf("its end: %+v", up)
	}

	// Unplugged across a restart: the card still counts.
	m3 := restarted()
	look(m3, 30)
	if down := look(m3, 35); len(down) != 1 || down[0].Device != "主号" || !strings.Contains(down[0].Reason, "找不到模组") {
		t.Fatalf("unplugged: %+v", down)
	}
	if err := st.ForgetDevice(ctx, "card"); err != nil {
		t.Fatal(err)
	}
	if left := look(m3, 40); left != nil || len(m3.outages.cards) != 0 {
		t.Fatalf("a removed card is still watched: %+v", left)
	}
}

// A module left with its own VoLTE off gets no calls from the first start
// on, and the outage says how to mend it. A card disabled while its module
// hangs stays silent, although its session has not heard of it.
func TestOutageFromTheStart(t *testing.T) {
	ctx := context.Background()
	times := OutageTimes{Grace: 5 * time.Minute, Steady: time.Minute}
	m, st := managerWith(t, "off", "hangs")
	now := time.Now()
	for _, id := range []string{"off", "hangs"} {
		st.SeeDevice(ctx, store.Device{ID: id, Name: id}, now)
		m.Device(id).update(func(s *Snapshot) {
			s.Device, s.Connected = store.Device{ID: id, Name: "旧名字", Enabled: true}, true
			s.Modem = modem.Status{SIM: modem.SIMReady, Registered: true, Functionality: modem.FunFull}
			s.Voice = VoiceState{Known: true, Checked: true, Module: ModuleIMSReady}
			if id == "off" {
				s.Voice.Module = ModuleIMSOff
			}
		})
	}
	m.loadOutages(ctx)
	look := func(min int) []Outage { return m.checkOutages(ctx, now.Add(time.Duration(min)*time.Minute), times) }
	look(0)
	m.Device("hangs").update(func(s *Snapshot) { s.Connected = false })
	look(1)
	disabled := false
	if err := st.UpdateDevice(ctx, "hangs", nil, &disabled); err != nil {
		t.Fatal(err)
	}
	got := append(look(5), look(7)...)
	if len(got) != 1 || got[0].DeviceID != "off" || got[0].Device != "off" || !got[0].CanRetry || got[0].CanSwitch {
		t.Fatalf("told %+v", got)
	}
	m.Device("off").update(func(s *Snapshot) { s.Voice.Module = ModuleIMSWaiting })
	look(8)
	if got := look(9); len(got) != 1 || !strings.Contains(got[0].Left, "还没就绪") || got[0].CanRetry {
		t.Fatalf("its end %+v", got)
	}
}
