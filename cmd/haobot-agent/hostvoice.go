package main

import (
	"cmp"
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"regexp"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/f0rmatting/haobot/internal/agent/hostvoice"
	"github.com/f0rmatting/haobot/internal/agent/service"
	"github.com/f0rmatting/haobot/internal/agent/settings"
	"github.com/f0rmatting/haobot/internal/agent/transport"
)

// hostVoiceList holds the -host-voice endpoints: the modems whose calls go
// through IMS registered by this host instead of the module's own VoLTE.
type hostVoiceList []string

var hostVoiceItem = regexp.MustCompile(`^(sim[0-9]+|[0-9]+-[0-9.]+)$`)

var errHostVoiceFlag = errors.New("-host-voice 写的是模拟模块名（如 sim0）或 USB 位置（如 1-1），用逗号分隔")

// parseHostVoice splits the flag value; an empty value means none.
func parseHostVoice(value string) (hostVoiceList, error) {
	if strings.TrimSpace(value) == "" {
		return nil, nil
	}
	var out hostVoiceList
	for item := range strings.SplitSeq(value, ",") {
		item = strings.TrimSpace(item)
		if !hostVoiceItem.MatchString(item) {
			return nil, errHostVoiceFlag
		}
		out = append(out, item)
	}
	return out, nil
}

func registerHostVoice(fs *flag.FlagSet) *hostVoiceList {
	list := &hostVoiceList{}
	if parsed, err := hostVoiceFromEnv(getenv("HOST_VOICE")); err != nil {
		// As a bad flag value does with flag.ExitOnError.
		fmt.Fprintln(fs.Output(), err)
		exit(2)
	} else {
		*list = parsed
	}
	fs.Func("host-voice", "这些模组的电话改由本机登记 IMS 来打（试验）：模拟模块名（如 sim0）或 USB 位置（如 1-1），用逗号分隔（环境变量 HAOBOT_HOST_VOICE）；在网页或 App 里给某张卡选过走主机还是走模组的，以选的为准。模组自带的 VoLTE 会设为关并重启一次，退出时不改回；改回用 ims-mode module", func(value string) error {
		parsed, err := parseHostVoice(value)
		if err != nil {
			return err
		}
		*list = parsed
		return nil
	})
	return list
}

// registerHostVoiceQuality returns how good host voice is to be. Standard is
// there in case a network drops packets at the higher bit rates.
func registerHostVoiceQuality(fs *flag.FlagSet) *hostvoice.Quality {
	quality := new(hostvoice.Quality)
	set := func(value string) error {
		switch q := hostvoice.Quality(cmp.Or(value, string(hostvoice.High))); q {
		case hostvoice.High, hostvoice.Standard, hostvoice.EVS:
			*quality = q
		default:
			return errors.New("只能是 high、standard 或 evs")
		}
		return nil
	}
	if err := set(getenv("HOST_VOICE_QUALITY")); err != nil {
		fmt.Fprintln(fs.Output(), "环境变量 HAOBOT_HOST_VOICE_QUALITY："+err.Error())
		exit(2)
	}
	fs.Func("host-voice-quality", "主机通话里发出去的声音用多高的码率：high 从 12.65 kbit/s 逐步升到 23.85（默认），standard 不高过 12.65，evs 在对方手机自己支持 EVS 时用 EVS、其余同 high（要编进了 EVS 的版本才行；环境变量 HAOBOT_HOST_VOICE_QUALITY）", set)
	return quality
}

// exit ends the program; tests replace it.
var exit = os.Exit

// hostVoiceFromEnv parses HAOBOT_HOST_VOICE, the default of -host-voice:
// with deploy/compose.yaml, the HOST_VOICE line of the .env file.
func hostVoiceFromEnv(value string) (hostVoiceList, error) {
	list, err := parseHostVoice(value)
	if err != nil {
		return nil, errors.New("环境变量 HAOBOT_HOST_VOICE：" + strings.TrimPrefix(err.Error(), "-host-voice "))
	}
	return list, nil
}

// hostVoice decides which way each modem's calls go: as the owner chose in
// the UI, else as the list says.
type hostVoice struct {
	list    hostVoiceList
	quality hostvoice.Quality
	line    func(ctx context.Context, deviceID string) (settings.VoiceLine, error)
	used    atomic.Bool // a modem's calls were to go through the host
}

// choice is the service option.
func (h *hostVoice) choice(ctx context.Context, deviceID string, cfg transport.Config) (service.VoiceChoice, error) {
	c := service.VoiceChoice{Host: slices.Contains(h.list, hostvoice.Endpoint(cfg))}
	v, err := h.line(ctx, deviceID)
	if err == nil && v.Line != "" {
		c = service.VoiceChoice{Host: v.Line == settings.LineHost, Set: true, At: v.At}
	}
	if c.Host {
		h.used.Store(true)
	}
	return c, err
}

// factory is the service option that carries the choice out.
func (h *hostVoice) factory(log *slog.Logger) service.HostVoiceFactory {
	hostvoice.UseSIPLogger(log) // the SIP library logs whole messages, IMSI and numbers included
	return hostvoice.Factory(log, h.quality)
}

// stopBudget is how long the program waits on exit for host voice lines:
// a session gives its line 20 s to deregister and stop the ims connection.
// The container's stop_grace_period must leave room for it.
const stopBudget = 22 * time.Second

// waitStopped waits, when host voice was used, for the device sessions to
// end, so each line deregisters and lets go of the module's ims connection
// before the program exits. The module's VoLTE setting stays host.
func (h *hostVoice) waitStopped(running func() int, log *slog.Logger) {
	if !h.used.Load() {
		return
	}
	if !waitStopped(running, stopBudget) {
		log.Warn("主机通话没在限时内停下，ims 连接可能没停干净（模组重启后会放掉）")
	}
}

// waitStopped reports whether running dropped to zero within budget.
func waitStopped(running func() int, budget time.Duration) bool {
	deadline := time.Now().Add(budget)
	for running() > 0 {
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(20 * time.Millisecond)
	}
	return true
}
