package main

// handoff: ims-mode switches a module between its own VoLTE and host IMS
// (host IMS, phase C). On a real EC20 the setting takes effect only after a
// reboot, and once off, 0 does not bring the module's own IMS back: only 1
// does. See docs/superpowers/plans/2026-12-21-host-ims-phase-c.md.

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/f0rmatting/haobot/internal/agent/modem"
	"github.com/f0rmatting/haobot/internal/agent/transport"
)

type modeOptions struct {
	Transport transport.Config
	Action    string        // show, host or module
	Settle    time.Duration // host: the module's own IMS off while registered this long
	Wait      time.Duration // after the reboot, for the module to come back and settle
}

// ims-mode timings; tests shorten them.
var (
	modePoll   = 5 * time.Second
	modeReopen = 2 * time.Second
	// modeDrop is how long a module that took AT+CFUN=1,1 with OK may go on
	// answering before it drops off USB.
	modeDrop = 30 * time.Second
)

func runIMSMode(args []string) error {
	fs := flag.NewFlagSet("ims-mode", flag.ExitOnError)
	conn := registerTransport(fs)
	settle := fs.Duration("settle", 45*time.Second, "host：模组自带 IMS 在网络注册着时连续这么久不就绪，才算切过去")
	wait := fs.Duration("wait", 180*time.Second, "重启后最多等模组回来并确认多久")
	fs.Usage = func() {
		fmt.Fprintln(fs.Output(), "用法：haobot-agent ims-mode [端口参数] show|host|module")
		fmt.Fprintln(fs.Output(), "  show：只读；host：切到主机通话（设 2，重启模组）；module：切回模组自带 VoLTE（设 1，重启模组）")
		fs.PrintDefaults()
	}
	fs.Parse(args)
	action := fs.Arg(0)
	if fs.NArg() != 1 || (action != "show" && action != "host" && action != "module") {
		fs.Usage()
		return errors.New("要写 show、host 或 module 之一")
	}
	cfg, err := conn.one()
	if err != nil {
		return err
	}
	// SIGHUP too: docker run passes it on when the ssh session drops.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer stop()
	return imsMode(ctx, modeOptions{Transport: cfg, Action: action, Settle: *settle, Wait: *wait}, os.Stdout)
}

// atConn is an open AT port.
type atConn struct {
	s *modem.Session
	m *modem.Modem
}

func openAT(cfg transport.Config) (*atConn, error) {
	port, err := transport.Open(cfg)
	if err != nil {
		return nil, err
	}
	s := modem.NewSession(port)
	return &atConn{s: s, m: modem.New(s)}, nil
}

func (c *atConn) close() {
	if c != nil {
		c.s.Close()
	}
}

// imsMode reports the module's VoLTE setting and, for host or module,
// switches it: sets it, reboots the module and waits until it has taken
// effect. Nothing is rebooted when the module is already where it should
// be.
func imsMode(ctx context.Context, o modeOptions, out io.Writer) error {
	say := func(format string, a ...any) {
		fmt.Fprintf(out, "%s %s\n", time.Now().Format("15:04:05"), fmt.Sprintf(format, a...))
	}
	c, err := openAT(o.Transport)
	if err != nil {
		return fmt.Errorf("AT 口打不开：%w", err)
	}
	defer func() { c.close() }()
	if lines, err := c.s.Command(ctx, "ATI", 5*time.Second); err == nil {
		say("模组：%s", strings.Join(lines, " / "))
	}
	mode, ready, err := c.m.IMSMode(ctx)
	if err != nil {
		return fmt.Errorf("读不到 VoLTE 设置：%w", err)
	}
	say("VoLTE 设置 %d，%s", mode, readyWord(ready))

	switch o.Action {
	case "show":
		reportContexts(ctx, c.m, say)
		say("运营商配置：%s", operatorFile(ctx, c.s))
		return nil
	case "host":
		if mode == modem.IMSOff && !ready {
			say("已经是主机方式，不重启")
			return nil
		}
		return switchIMS(ctx, &c, o, mode, modem.IMSOff, say)
	default: // module
		if mode != modem.IMSOff && ready {
			say("已经是模组方式，不重启")
			return nil
		}
		return switchIMS(ctx, &c, o, mode, modem.IMSOn, say)
	}
}

// switchIMS sets the module's VoLTE from one setting to another, reboots
// the module, opens it again and confirms the setting took effect. An
// interruption before the reboot puts the old setting back; after it, the
// new one takes effect anyway and is reported so.
func switchIMS(ctx context.Context, c **atConn, o modeOptions, from, to int, say func(string, ...any)) error {
	if from != to {
		err := (*c).m.SetIMSMode(ctx, to)
		if ctx.Err() != nil {
			return undoIMS(ctx, (*c).m, from, say)
		}
		if err != nil {
			return fmt.Errorf("设不了 VoLTE：%w", err)
		}
		say("VoLTE 设成 %d", to)
	}
	if ctx.Err() != nil {
		return undoIMS(ctx, (*c).m, from, say)
	}
	say("重启模组（真模组约 30 秒）")
	err := (*c).m.Reboot(ctx)
	if err != nil && ctx.Err() == nil {
		return rebootFailed(ctx, (*c).m, from, to, err, say)
	}
	afterReboot := func() error {
		if to == modem.IMSOff {
			say("模组已在重启，设置 2 会生效；要切回用 ims-mode module")
		} else {
			say("模组已在重启，设置 %d 会生效，模组自带的 VoLTE 会回来", to)
		}
		return errors.New("被打断，没等到确认")
	}
	if ctx.Err() != nil {
		return afterReboot()
	}
	// A real module answers OK and drops off USB a moment later: the port
	// opened next must be the rebooted module's, not the old one's.
	dropped := waitDrop(ctx, *c)
	(*c).close()
	*c = nil
	if ctx.Err() != nil {
		return afterReboot()
	}
	if !dropped {
		say("发了重启，模组 %s 内没掉线，可能没在重启；设置 %d 要重启后才生效，用 ims-mode show 查", modeDrop, to)
		return errors.New("模组没重启")
	}

	start := time.Now()
	deadline := start.Add(o.Wait)
	var since time.Time // when the module's own IMS was last seen off while registered
	last, back, stillReady := "模组还没回来", false, false
	var openErr error // why the port last failed to open
	pause := modeReopen
	for {
		select {
		case <-ctx.Done():
			return afterReboot()
		case <-time.After(pause):
		}
		if *c == nil {
			conn, err := openAT(o.Transport)
			openErr = err
			if err == nil {
				*c = conn
				if !back {
					back = true
					say("模组回来了（%.0f 秒）", time.Since(start).Seconds())
				}
			}
		}
		if *c != nil {
			m := (*c).m
			mode, ready, err := m.IMSMode(ctx)
			var st modem.Status
			serr := err
			if err == nil {
				st, serr = m.ReadStatus(ctx)
			}
			switch {
			case ctx.Err() != nil:
				return afterReboot()
			case err != nil:
				// The device may have dropped off again while it settles:
				// open it afresh.
				last, since = "VoLTE 设置读不到（"+err.Error()+"）", time.Time{}
				(*c).close()
				*c = nil
			case mode != to:
				say("设置读到 %d，不是 %d", mode, to)
				return fmt.Errorf("重启后 VoLTE 设置是 %d", mode)
			case to == modem.IMSOn && ready:
				say("模组自带 VoLTE 回来了（设置 1，就绪）")
				return nil
			default:
				registered := serr == nil && st.Registered
				stillReady = ready
				last = fmt.Sprintf("设置 %d，%s，%s", mode, readyWord(ready), registeredWord(serr, st))
				if to == modem.IMSOff && registered && !ready {
					if since.IsZero() {
						since = time.Now()
					}
					if time.Since(since) >= o.Settle {
						say("已切到主机方式（注册着、模组自带 IMS 连续 %.0f 秒不就绪）", o.Settle.Seconds())
						return nil
					}
				} else {
					since = time.Time{}
				}
			}
		}
		if time.Now().After(deadline) {
			switch {
			case !back:
				return fmt.Errorf("模组 %s 内没回来：%w", o.Wait, openErr)
			case to == modem.IMSOff && stillReady:
				say("设成 2 重启后模组自带 IMS 还就绪，没切过去（这时模组自带的 VoLTE 照常能用）")
				return errors.New("模组自带 IMS 还就绪")
			}
			say("%s 内没确认，最后读到：%s", o.Wait, last)
			return errors.New("没确认切换")
		}
		pause = modePoll
		if *c == nil {
			pause = modeReopen
		}
	}
}

// waitDrop waits until the module that took the reboot drops off: its
// session ends or it misses two answers in a row. It reports false when
// it still answers after modeDrop, or when ctx ends.
func waitDrop(ctx context.Context, c *atConn) bool {
	giveUp := time.After(modeDrop)
	missed := 0
	for {
		select {
		case <-c.s.Done():
			return true
		case <-ctx.Done():
			return false
		case <-giveUp:
			return false
		case <-time.After(modeReopen):
		}
		_, err := c.s.Command(ctx, "AT", time.Second)
		switch {
		case ctx.Err() != nil:
			return false
		case errors.Is(err, modem.ErrClosed):
			return true
		case err != nil:
			if missed++; missed >= 2 {
				return true
			}
		default:
			missed = 0
		}
	}
}

// rebootFailed reports a reboot the module did not take with OK. One it
// refused leaves the new setting not in effect, so the old one goes back;
// one that went unanswered may be under way after all.
func rebootFailed(ctx context.Context, m *modem.Modem, from, to int, err error, say func(string, ...any)) error {
	var refused *modem.CommandError
	if errors.As(err, &refused) {
		if from == to {
			say("模组拒绝重启（%v），什么都没改", err)
			return fmt.Errorf("模组拒绝重启：%w", err)
		}
		rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		uerr := m.SetIMSMode(rctx, from)
		cancel()
		if uerr == nil {
			say("模组拒绝重启（%v），VoLTE 设回 %d，没重启", err, from)
			return fmt.Errorf("模组拒绝重启：%w", err)
		}
		say("模组拒绝重启（%v），VoLTE 也设不回 %d：%v。请手动发 AT+QCFG=\"ims\",%d", err, from, uerr, from)
		return fmt.Errorf("模组拒绝重启：%w", err)
	}
	say("重启指令没得到确认（%v）；模组可能正在重启，设置 %d 会在重启后生效，稍后用 ims-mode show 查", err, to)
	return fmt.Errorf("重启指令没得到确认：%w", err)
}

// undoIMS puts the setting back after an interruption before the reboot,
// when the new one has not taken effect yet.
func undoIMS(ctx context.Context, m *modem.Modem, from int, say func(string, ...any)) error {
	rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if err := m.SetIMSMode(rctx, from); err != nil {
		say("被打断，VoLTE 设不回 %d：%v。请手动发 AT+QCFG=\"ims\",%d", from, err, from)
		return errors.Join(ctx.Err(), err)
	}
	say("被打断，VoLTE 设回 %d，没重启", from)
	return ctx.Err()
}

func registeredWord(err error, st modem.Status) string {
	switch {
	case err != nil:
		return "注册状态读不到"
	case st.SIM != modem.SIMReady:
		return "SIM 卡没就绪（" + st.SIM + "）"
	case st.Registered:
		return "已注册"
	}
	return "没注册"
}

// operatorFile names the selected and active operator configuration (MBN)
// from AT+QMBNCFG="list".
func operatorFile(ctx context.Context, s *modem.Session) string {
	lines, err := s.Command(ctx, `AT+QMBNCFG="list"`, 5*time.Second)
	if err != nil {
		return "读不到"
	}
	for _, line := range lines {
		value, ok := strings.CutPrefix(line, "+QMBNCFG:")
		if !ok {
			continue
		}
		parts := strings.Split(value, ",")
		if len(parts) < 5 {
			continue
		}
		selected, _ := strconv.Atoi(strings.TrimSpace(parts[2]))
		active, _ := strconv.Atoi(strings.TrimSpace(parts[3]))
		if selected == 1 && active == 1 {
			return strings.Trim(strings.TrimSpace(parts[4]), `"`)
		}
	}
	return "没有选中的"
}
