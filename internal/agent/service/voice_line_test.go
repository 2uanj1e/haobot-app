package service

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/f0rmatting/haobot/internal/agent/modem"
	"github.com/f0rmatting/haobot/internal/agent/store"
	"github.com/f0rmatting/haobot/internal/agent/transport"
)

func TestSwitchVoice(t *testing.T) {
	ctx := context.Background()
	saved := []VoiceChoice{}
	save := func(_ context.Context, c VoiceChoice) error { saved = append(saved, c); return nil }
	svc, _, fake, done := healthService(t, Options{})
	fake.set(func(f *healthModem) { f.ims = "1,1" })
	if err := svc.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the module's VoLTE", func() bool { return svc.Snapshot().Voice.Module == ModuleIMSReady })

	// Nothing to do: the calls go that way.
	if err := svc.SwitchVoice(ctx, false, save); err != nil || len(saved) != 0 {
		t.Fatalf("%v, saved %v", err, saved)
	}
	fake.ring(modem.Call{ID: 2, State: modem.CallIncoming, Incoming: true, Number: "13800001001"})
	waitFor(t, "the call", func() bool { return len(svc.Snapshot().Calls) == 1 })
	if err := svc.SwitchVoice(ctx, true, save); !errors.Is(err, ErrSwitchInCall) || len(saved) != 0 {
		t.Fatalf("in a call: %v, saved %v", err, saved)
	}
	fake.set(func(f *healthModem) { f.calls, f.ims = nil, "" })
	if err := svc.SwitchVoice(ctx, true, save); err == nil || !strings.Contains(err.Error(), "没有切换") || len(saved) != 0 {
		t.Fatalf("a module without the setting: %v, saved %v", err, saved)
	}
	fake.set(func(f *healthModem) { f.ims = "1,1" })
	broken := errors.New("存不了")
	if err := svc.SwitchVoice(ctx, true, func(context.Context, VoiceChoice) error { return broken }); !errors.Is(err, broken) {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		t.Fatalf("a refused switch ended the session: %v", err)
	case <-time.After(50 * time.Millisecond):
	}

	if err := svc.SwitchVoice(ctx, true, save); err != nil {
		t.Fatal(err)
	}
	if len(saved) != 1 || !saved[0].Host || !saved[0].Set || time.Since(saved[0].At) > time.Minute {
		t.Fatalf("saved %+v", saved)
	}
	select {
	case err := <-done:
		if !errors.Is(err, errRestarting) {
			t.Fatalf("the session ended with %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the session goes on")
	}
	if line := svc.Snapshot().CallLine(); !line.Host || line.State == LineOK {
		t.Fatalf("while switching: %+v", line)
	}
}

func TestSwitchBlocked(t *testing.T) {
	up := Snapshot{Connected: true, Device: store.Device{ID: "d", Enabled: true}, HostVoice: &HostVoiceState{Error: "403"},
		Modem: modem.Status{SIM: modem.SIMReady, Registered: true, Functionality: modem.FunFull},
		Voice: VoiceState{Known: true, Checked: true, Module: ModuleIMSOff, Choice: VoiceChoice{Host: true}}}
	for name, tc := range map[string]struct {
		change func(*Snapshot)
		why    string
		retry  bool
	}{
		"host down":    {func(*Snapshot) {}, "", true},
		"host fine":    {func(s *Snapshot) { s.HostVoice = &HostVoiceState{Registered: true} }, "", false},
		"registering":  {func(s *Snapshot) { s.HostVoice = &HostVoiceState{} }, "", false},
		"fallback":     {func(s *Snapshot) { s.HostVoice, s.Voice.Problem, s.Voice.Module = nil, "x", ModuleIMSReady }, "", true},
		"module off":   {func(s *Snapshot) { s.Voice.Choice.Host = false }, "", true},
		"no network":   {func(s *Snapshot) { s.Modem.Registered = false }, "", false},
		"in a call":    {func(s *Snapshot) { s.Calls = []CallInfo{{}} }, "挂断后", false},
		"airplane":     {func(s *Snapshot) { s.Modem.Functionality = modem.FunAirplane }, "飞行模式", false},
		"PIN":          {func(s *Snapshot) { s.Modem.SIM = modem.SIMPIN }, "SIM 卡没就绪", false},
		"disabled":     {func(s *Snapshot) { s.Device.Enabled = false }, "停用", false},
		"disconnected": {func(s *Snapshot) { s.Connected = false }, "没连上", false},
	} {
		s := up
		tc.change(&s)
		if why := s.SwitchBlocked(); !strings.Contains(why, tc.why) || (why == "") != (tc.why == "") || s.CanRetry() != tc.retry {
			t.Errorf("%s: %q, retry %v", name, why, s.CanRetry())
		}
	}
}

// An outage soon after a switch is an outage, and a new choice starts over.
func TestVoiceWorked(t *testing.T) {
	svc := &Service{hub: NewHub()}
	host := VoiceChoice{Host: true, Set: true, At: time.Now()}
	set := func(change func(*Snapshot)) bool {
		svc.update(change)
		return svc.Snapshot().Voice.Worked
	}
	set(func(s *Snapshot) {
		s.Connected, s.Modem = true, modem.Status{SIM: modem.SIMReady, Registered: true}
		s.Voice = VoiceState{Choice: host, Checked: true}
	})
	if set(func(s *Snapshot) { s.HostVoice = &HostVoiceState{} }) {
		t.Fatal("worked before the host registered")
	}
	if !set(func(s *Snapshot) { s.HostVoice = &HostVoiceState{Registered: true} }) || !set(func(s *Snapshot) { s.HostVoice = &HostVoiceState{Error: "x"} }) {
		t.Fatal("forgot that it worked")
	}
	// The next session reads the same choice from the store.
	host.At = host.At.Round(0).In(time.FixedZone("", 3600))
	if !set(func(s *Snapshot) { s.Voice = VoiceState{Choice: host} }) {
		t.Fatal("forgot it with the session")
	}
	if set(func(s *Snapshot) { s.Voice = VoiceState{Choice: VoiceChoice{Set: true, At: time.Now()}} }) {
		t.Fatal("a new choice has not worked yet")
	}
}

// Why there is no host line, and that the module's VoLTE is off, shows in
// the snapshot.
func TestHostLineProblem(t *testing.T) {
	for name, tc := range map[string]struct {
		opts   Options
		ims    string
		state  LineState
		reason string
	}{
		"error":  {Options{HostVoice: func(context.Context, HostVoiceEnv) (HostVoice, error) { return nil, errors.New("读不到设置") }}, "2,0", LineDown, "主机线路没启动：读不到设置"},
		"module": {Options{HostVoice: func(context.Context, HostVoiceEnv) (HostVoice, error) { return nil, errors.New("读不到设置") }}, "1,1", LineOK, "暂时走模组：读不到设置"},
		"note": {Options{HostVoice: func(_ context.Context, env HostVoiceEnv) (HostVoice, error) {
			env.Note("warn", "不再重启")
			return nil, nil
		}}, "1,0", LineOK, "暂时走模组：不再重启"},
		"choice": {Options{VoiceChoice: func(context.Context, string, transport.Config) (VoiceChoice, error) {
			return VoiceChoice{Host: true}, errors.New("设置坏了")
		}}, "2,0", LineDown, "设置坏了"},
	} {
		t.Run(name, func(t *testing.T) {
			if tc.opts.VoiceChoice == nil {
				tc.opts.VoiceChoice = hostChosen
			}
			svc, _, fake, _ := healthService(t, tc.opts)
			fake.set(func(f *healthModem) { f.ims = tc.ims })
			if err := svc.Refresh(context.Background()); err != nil {
				t.Fatal(err)
			}
			waitFor(t, "the module's VoLTE", func() bool { return svc.Snapshot().Voice.Module != "" })
			if got := svc.Snapshot().CallLine(); got.State != tc.state || !strings.Contains(got.Reason, tc.reason) {
				t.Fatalf("%+v", got)
			}
		})
	}
}
