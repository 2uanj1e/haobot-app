// Package hostvoice runs host voice lines: the host brings up the module's
// ims data connection over QMI, runs its own network stack on it and
// registers IMS there, so calls go through the host and not the module's
// own VoLTE. SMS go over IMS with them, out and in: a module whose own VoLTE is
// off hangs when it is to send one. It still receives those the network sends
// its way.
package hostvoice

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/f0rmatting/haobot/internal/agent/media"
	"github.com/f0rmatting/haobot/internal/agent/modem"
	"github.com/f0rmatting/haobot/internal/agent/pcm"
	"github.com/f0rmatting/haobot/internal/agent/service"
	"github.com/f0rmatting/haobot/internal/agent/transport"
)

// openQMI opens a module's QMI port; tests replace it.
var openQMI = transport.OpenQMI

// modeRetry is the pause between reads of the VoLTE setting that failed.
var modeRetry = time.Second

// How long the factory waits, after the module took the reboot, for it to
// drop off, and how often it looks: the session that follows must not
// find the old module still there.
var dropWait, dropPoll = 30 * time.Second, time.Second

// waitDrop waits until the module that took the reboot stops answering,
// for dropWait at most.
func waitDrop(ctx context.Context, m *modem.Modem) {
	giveUp := time.After(dropWait)
	for {
		if _, err := m.Ping(ctx, time.Second); err != nil {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-giveUp:
			return
		case <-time.After(dropPoll):
		}
	}
}

// readIMSMode reads the module's VoLTE setting, three times at most: just
// after a reboot a module may not answer every command yet.
func readIMSMode(ctx context.Context, m *modem.Modem) (int, error) {
	var err error
	for i := range 3 {
		if i > 0 {
			select {
			case <-ctx.Done():
				return 0, ctx.Err()
			case <-time.After(modeRetry):
			}
		}
		var mode int
		if mode, _, err = m.IMSMode(ctx); err == nil {
			return mode, nil
		}
	}
	return 0, err
}

// Endpoint names a modem the way the host voice list does: a simulated
// modem by its name, a USB one by its port path.
func Endpoint(cfg transport.Config) string {
	if cfg.Kind == transport.KindSim {
		return cfg.Device
	}
	if cfg.Location != "" {
		return cfg.Location
	}
	return cfg.Device
}

// switches remembers the reboots a factory made to switch modules, so a
// module that comes back unswitched is not rebooted again until the owner
// chooses again.
type switches struct {
	mu   sync.Mutex
	done map[string]switched // by endpoint
}

type switched struct {
	mode int
	at   int64 // when the owner chose it, in µs; the same for every default
}

// Quality is how good the voice of host calls is to be.
type Quality string

const (
	High     Quality = "high"     // AMR-WB, ours going up to 23.85 kbit/s
	Standard Quality = "standard" // ours no better than the 12.65 kbit/s a call starts with
	EVS      Quality = "evs"      // EVS with phones that have it, else as High
)

// voiceRate is the quality lines can have here and the sample rate of their
// voice: 48 kHz for the super-wideband of EVS, where the codec keeps up with it.
func voiceRate(log *slog.Logger, quality Quality, ready func(rate int) (time.Duration, error)) (Quality, int) {
	if quality != EVS {
		return quality, pcm.Wide
	}
	var err error
	for _, rate := range []int{pcm.Full, pcm.Wide} {
		var each time.Duration
		if each, err = ready(rate); err == nil {
			log.Info("主机通话可以用 EVS", "采样率", rate, "编解码一帧", each.Round(10*time.Microsecond))
			return EVS, rate
		}
		log.Warn("EVS 自检没过", "采样率", rate, "err", err)
	}
	log.Warn("主机通话用不了 EVS，仍用 AMR-WB", "err", err)
	return High, pcm.Wide
}

// Factory makes host voice lines for the devices whose calls should go
// through the host (env.Choice).
//
// A module whose own VoLTE is not off (setting 2) then is switched once: the
// factory sets 2 and reboots it, since the setting takes effect only at a
// reboot, and the line comes with the session after it. A module that comes
// back without 2 is not rebooted again. One whose QMI port does not open
// keeps its own calls, unless its own VoLTE is off already: then the line
// opens the port itself, retrying.
//
// A module whose calls should be its own again is switched back the same
// way, to setting 1 (once off, 0 does not bring its VoLTE back), but only
// when the owner chose so: one that is just not on the -host-voice list
// stays as it is, with a warning. Lines never put the setting back.
//
// quality is that of the lines' calls. With EVS in a build whose codec does not
// work, they do without it.
func Factory(log *slog.Logger, quality Quality) service.HostVoiceFactory {
	if log == nil {
		log = slog.Default()
	}
	quality, rate := voiceRate(log, quality, media.EVSReady)
	sw := &switches{done: map[string]switched{}}
	asked := &waits{}
	return func(ctx context.Context, env service.HostVoiceEnv) (service.HostVoice, error) {
		name := Endpoint(env.Transport)
		if !env.Choice.Host {
			return nil, sw.toModule(ctx, env, name)
		}
		link, qerr := openQMI(env.Transport, env.Port)
		mode, err := readIMSMode(ctx, env.Modem)
		if err != nil {
			if link != nil {
				link.Close()
			}
			return nil, fmt.Errorf("%s：读不到模组的 VoLTE 设置：%w", name, err)
		}
		if qerr != nil {
			link = nil
			if mode != modem.IMSOff {
				env.Note("warn", fmt.Sprintf("%s：主机通话的数据口打不开（%v），继续用模块通话", name, qerr))
				return nil, nil
			}
			env.Note("warn", fmt.Sprintf("%s：主机通话的数据口打不开（%v），稍后再试；模组自带的 VoLTE 关着，这期间打不了电话，也发不了短信", name, qerr))
		}
		if mode != modem.IMSOff {
			link.Close() // before the reboot drops the USB device under it
			return nil, sw.reboot(ctx, env, name, mode, modem.IMSOff)
		}
		// The SIM's identity is read by the line itself, which retries
		// while the SIM is not ready; it also checks that the module's own
		// IMS stays off before it registers.
		settle := settleUSB
		if env.Transport.Kind == transport.KindSim {
			settle = settleSim
		}
		l := newLine(name, link, env, settle, asked, log.With("line", name))
		l.quality, l.rate = quality, rate
		go l.run()
		return l, nil
	}
}

// toModule leaves the calls to the module, whose own VoLTE has to be on.
func (sw *switches) toModule(ctx context.Context, env service.HostVoiceEnv, name string) error {
	if !env.Choice.Set {
		if mode, _, err := env.Modem.IMSMode(ctx); err == nil && mode == modem.IMSOff {
			env.Note("warn", name+"：模组自带的 VoLTE 关着（设置 2），这块不走主机通话，现在打不了电话，也发不了短信；要用模组自带的，在网页或 App 的「通话线路」里点「再试一次」（或者运行 ims-mode module）")
		}
		return nil
	}
	mode, err := readIMSMode(ctx, env.Modem)
	if err != nil {
		// Its VoLTE is on unless it was switched off, and the session
		// goes on reading the setting.
		env.Note("warn", name+"：读不到模组的 VoLTE 设置："+err.Error())
		return nil
	}
	if mode != modem.IMSOff {
		return nil
	}
	return sw.reboot(ctx, env, name, mode, modem.IMSOn)
}

// reboot sets the module's own VoLTE to another mode and reboots it, which
// ends the session (ErrHostVoiceRebooting). A module already rebooted for
// the same choice keeps the calls as they are: nil.
func (sw *switches) reboot(ctx context.Context, env service.HostVoiceEnv, name string, from, to int) error {
	want := switched{mode: to, at: env.Choice.At.UnixMicro()}
	sw.mu.Lock()
	again := sw.done[name] == want
	sw.mu.Unlock()
	toHost := to == modem.IMSOff
	if again {
		msg := "%s：设成 1 重启后 VoLTE 设置还是 %d，不再重启；现在打不了电话，也发不了短信"
		if toHost {
			msg = "%s：设成 2 重启后 VoLTE 设置是 %d，不再重启，这次继续用模块通话"
		}
		env.Note("warn", fmt.Sprintf(msg, name, from))
		return nil
	}
	if err := env.Modem.SetIMSMode(ctx, to); err != nil {
		verb := "打不开"
		if toHost {
			verb = "关不掉"
		}
		return fmt.Errorf("%s：%s模组自带的 VoLTE：%w", name, verb, err)
	}
	sw.mu.Lock()
	sw.done[name] = want
	sw.mu.Unlock()
	word, way := "开", "切回模组通话"
	if toHost {
		word, way = "关", "切到主机通话"
	}
	env.Note("info", fmt.Sprintf("%s：%s，模组自带的 VoLTE 设为%s，重启模组（约 30 秒）", name, way, word))
	if err := env.Modem.Reboot(ctx); err != nil {
		// Refused, so the new setting has not taken effect: put the old
		// one back rather than leave it for the next power cycle. A
		// reboot that only went unanswered may be under way.
		var refused *modem.CommandError
		if errors.As(err, &refused) {
			if uerr := env.Modem.SetIMSMode(ctx, from); uerr == nil {
				sw.mu.Lock()
				delete(sw.done, name)
				sw.mu.Unlock()
				return fmt.Errorf("%s：模组拒绝重启，VoLTE 设置改回 %d：%w", name, from, err)
			}
		}
		return fmt.Errorf("%s：VoLTE 已设为%s，重启指令没得到确认（重启后才生效）：%w", name, word, err)
	}
	// The session ends once the module has dropped off USB; what comes next
	// starts with the next one.
	waitDrop(ctx, env.Modem)
	return service.ErrHostVoiceRebooting
}
