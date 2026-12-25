package service

// handoff: which way a card's calls go, through the host's own line
// (host_voice.go) or the module's VoLTE, and whether calls can come in.

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/f0rmatting/haobot/internal/agent/modem"
)

// VoiceChoice is which way a device's calls should go.
type VoiceChoice struct {
	Host bool // through the host; else the module's own VoLTE
	// Set tells a choice the owner made, at At, from the default. A module
	// whose own VoLTE is off is switched back on only for the owner's.
	Set bool
	At  time.Time
}

// ModuleIMS is the module's own VoLTE.
type ModuleIMS string

const (
	ModuleIMSUnknown ModuleIMS = "" // not read yet, or the module does not say
	ModuleIMSOff     ModuleIMS = "off"
	ModuleIMSWaiting ModuleIMS = "waiting" // on, not registered
	ModuleIMSReady   ModuleIMS = "ready"
)

// VoiceState is what the session knows of the way its calls go.
type VoiceState struct {
	Choice VoiceChoice
	// Known is set once Choice has been asked for.
	Known bool
	// Problem is why the session could not follow Choice.
	Problem string
	Module  ModuleIMS
	// Checked is set once the session has read the module's status; what
	// the snapshot says of the module before that is from the last session.
	Checked bool
	// Worked is set once calls could come in after Choice was made, so what
	// follows is an outage and no longer the switch.
	Worked bool
}

// voiceWorked keeps Voice.Worked; was is Voice before the change.
func (s *Snapshot) voiceWorked(was VoiceState) {
	same := s.Voice.Choice.Host == was.Choice.Host && s.Voice.Choice.At.Equal(was.Choice.At)
	s.Voice.Worked = same && was.Worked || s.CallLine().State == LineOK
}

// LineState is whether calls can come in on a card.
type LineState string

const (
	LineOK       LineState = "ok"
	LineStarting LineState = "starting" // not yet, and nothing has failed
	LineDown     LineState = "down"
	LineOff      LineState = "off" // the owner turned the device or its radio off
)

// CallLine is the state of a card's calls.
type CallLine struct {
	State LineState
	// Host is set while calls go through the host, or would if it worked.
	Host bool
	// Reason says why State is not LineOK, or what is not as it should be
	// although calls can come in.
	Reason string
}

// CallLine sums up whether calls can come in on the card.
func (s Snapshot) CallLine() CallLine {
	host := s.Voice.Choice.Host
	is := func(state LineState, reason string) CallLine {
		return CallLine{State: state, Host: host, Reason: reason}
	}
	m := s.Modem
	switch {
	case s.Device.ID != "" && !s.Device.Enabled:
		return is(LineOff, "已停用")
	case !s.Connected:
		return is(LineDown, "模组没连上，电话和短信都收不到")
	case !s.Voice.Checked:
		return is(LineStarting, "正在读模组的状态")
	case m.Functionality == modem.FunAirplane:
		return is(LineOff, "飞行模式")
	case m.SIM == "":
		return is(LineStarting, "正在读 SIM 卡")
	case m.SIM == modem.SIMAbsent:
		return is(LineDown, "没检测到 SIM 卡")
	case m.SIM == modem.SIMPIN:
		return is(LineDown, "SIM 卡要输入 PIN 才能用")
	case m.SIM == modem.SIMPUK:
		return is(LineDown, "SIM 卡被 PUK 锁住了")
	case m.SIM != modem.SIMReady:
		return is(LineDown, "SIM 卡没就绪")
	case !m.Registered:
		return is(LineDown, "没连上运营商的网络，电话和短信都收不到")
	}
	hv := s.HostVoice
	switch {
	case !host && s.Voice.Module == ModuleIMSOff && s.Voice.Problem != "" && s.Voice.Choice.Set:
		return is(LineDown, "没切回模组通话："+s.Voice.Problem)
	case !host && s.Voice.Module == ModuleIMSOff:
		return is(LineDown, "模组自带的 VoLTE 关着")
	case !host && s.Voice.Module == ModuleIMSWaiting: // 2G or 3G may still take calls
		return is(LineOK, "模组自带的 VoLTE 还没就绪，可能接不到电话")
	case !host:
		return is(LineOK, "")
	case hv != nil && hv.Registered:
		return is(LineOK, "")
	case hv != nil && hv.Error != "":
		return is(LineDown, "主机没登记上，还在重试："+hv.Error)
	case hv != nil:
		return is(LineStarting, "主机正在登记")
	case s.Voice.Problem == "":
		return is(LineStarting, "主机线路正在启动")
	case s.Voice.Module == ModuleIMSWaiting || s.Voice.Module == ModuleIMSReady:
		return CallLine{State: LineOK, Reason: "主机线路没启动，暂时走模组：" + s.Voice.Problem}
	}
	return is(LineDown, "主机线路没启动："+s.Voice.Problem)
}

// SwitchBlocked says why the card's calls cannot be switched now, empty when
// they can.
func (s Snapshot) SwitchBlocked() string {
	switch {
	case s.Device.ID != "" && !s.Device.Enabled:
		return "这张卡停用了，启用后才能切换"
	case !s.Connected:
		return "模组没连上，连上后才能切换"
	case len(s.Calls) > 0:
		return ErrSwitchInCall.Error()
	case s.Modem.Functionality == modem.FunAirplane: // the restart would end it
		return "飞行模式开着，关掉后才能切换"
	case s.Modem.SIM != modem.SIMReady:
		return "SIM 卡没就绪，就绪后才能切换"
	}
	return ""
}

// CanRetry reports whether choosing the same way again may bring the calls
// back: the SIM and the network are fine, but that way does not work.
func (s Snapshot) CanRetry() bool {
	line := s.CallLine()
	return s.SwitchBlocked() == "" && s.Modem.Registered && (line.State == LineDown || line.Host != s.Voice.Choice.Host)
}

func (s *Service) voiceChoice(ctx context.Context) (VoiceChoice, error) {
	if s.opts.VoiceChoice == nil {
		return VoiceChoice{}, nil
	}
	return s.opts.VoiceChoice(ctx, s.DeviceID(), s.opts.Transport)
}

// readModuleIMS keeps the snapshot's word on the module's own VoLTE. With a
// host line the line itself makes sure it is off. Session goroutine, after
// each reading of the module's status.
func (s *Service) readModuleIMS(ctx context.Context, m *modem.Modem) {
	was := s.Snapshot().Voice
	state := was.Module
	if s.host == nil {
		if mode, ready, err := m.IMSMode(ctx); err == nil {
			switch {
			case ready:
				state = ModuleIMSReady
			case mode == modem.IMSOff:
				state = ModuleIMSOff
			default:
				state = ModuleIMSWaiting
			}
		}
	}
	if !was.Checked || was.Module != state {
		s.update(func(snap *Snapshot) { snap.Voice.Module, snap.Voice.Checked = state, true })
	}
}

// ErrSwitchInCall refuses to switch while a call is on: the module restarts.
var ErrSwitchInCall = errors.New("正在通话，挂断后才能切换")

// SwitchVoice makes the calls go through the host, or through the module
// again: it stores the choice with save and starts the session afresh, which
// restarts the module when its own VoLTE has to change. It returns once that
// is under way. Nothing happens when the calls already go that way and work.
func (s *Service) SwitchVoice(ctx context.Context, host bool, save func(context.Context, VoiceChoice) error) error {
	return s.Do(ctx, func(ctx context.Context, m *modem.Modem) error {
		if err := s.updateCalls(ctx, m); err != nil {
			return friendly(err)
		}
		if len(s.calls.tracked) > 0 || s.calls.redial != nil {
			return ErrSwitchInCall
		}
		snap := s.Snapshot()
		if why := snap.SwitchBlocked(); why != "" {
			return errors.New(why)
		}
		if line := snap.CallLine(); line.State == LineOK && line.Host == host && snap.Voice.Choice.Host == host {
			return nil
		}
		if _, _, err := m.IMSMode(ctx); err != nil {
			return fmt.Errorf("读不到模组的 VoLTE 设置，没有切换：%w", friendly(err))
		}
		choice := VoiceChoice{Host: host, Set: true, At: time.Now()}
		if err := save(ctx, choice); err != nil {
			return err
		}
		s.update(func(snap *Snapshot) { snap.Voice = VoiceState{Choice: choice, Known: true} })
		way := "模组"
		if host {
			way = "主机"
		}
		s.note(ctx, "info", "通话改走"+way+"，正在切换")
		s.again = true
		return nil
	})
}
