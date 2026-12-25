package main

// handoff: ims-probe checks on a real module that the host can bring up
// the ims connection itself (host IMS, phase B) and register IMS over it
// (phase C). It prints no addresses or identities. See
// docs/superpowers/plans/2026-12-21-host-ims-phase-b.md and -phase-c.md.

import (
	"cmp"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net/netip"
	"os"
	"os/signal"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/f0rmatting/haobot/internal/agent/aka"
	"github.com/f0rmatting/haobot/internal/agent/hostvoice"
	"github.com/f0rmatting/haobot/internal/agent/ims"
	"github.com/f0rmatting/haobot/internal/agent/imsnet"
	"github.com/f0rmatting/haobot/internal/agent/modem"
	"github.com/f0rmatting/haobot/internal/agent/qmi"
	"github.com/f0rmatting/haobot/internal/agent/transport"
)

type probeOptions struct {
	Transport     transport.Config
	Connect       bool   // bring up ims; the module must already be in host mode
	DialPCSCF     bool   // one TCP handshake to the P-CSCF's port 5060
	Register      bool   // with Connect: register IMS on the real network, then deregister
	PANI          bool   // send P-Access-Network-Info with Register
	Identity      string // what Register registers as: "auto", "isim" or "imsi"
	RegisterLimit time.Duration
	Hold          time.Duration
}

// probeCID is the module's context id of the ims connection.
const probeCID = int(qmi.IMSProfile)

// Probe timings; tests shorten them.
var (
	probeStartLimit = 30 * time.Second
	// probeStopLimit covers wwan-go's own budgets for stopping the call
	// and releasing its client ids (5 s each): cut short, the module
	// keeps the ids until it restarts.
	probeStopLimit = 12 * time.Second
)

func runIMSProbe(args []string) error {
	fs := flag.NewFlagSet("ims-probe", flag.ExitOnError)
	conn := registerTransport(fs)
	step := fs.String("step", "check", "check：只读，再让 SIM 试算一个假挑战；connect：拉起 ims 连接；register：再在真网上登记一次 IMS，保持后注销。connect 和 register 要先用 ims-mode host 切到主机方式")
	dial := fs.Bool("tcp-pcscf", false, "connect 时向 P-CSCF 的 5060 端口做一次 TCP 握手（不发数据）")
	pani := fs.Bool("pani", true, "register 时带 P-Access-Network-Info（服务小区）")
	as := fs.String("identity", "auto", "register 用哪套身份：auto：卡上有 ISIM 就用 ISIM 里的，没有才用 IMSI 推的；isim：只用 ISIM 的；imsi：只用 IMSI 推的")
	limit := fs.Duration("register-limit", 60*time.Second, "register 时最多等登记成功多久")
	hold := fs.Duration("hold", 10*time.Second, "connect、register 时保持多久")
	fs.Parse(args)
	if *step != "check" && *step != "connect" && *step != "register" {
		return fmt.Errorf("-step 只能是 check、connect 或 register，不是 %q", *step)
	}
	if *as != "auto" && *as != "isim" && *as != "imsi" {
		return fmt.Errorf("-identity 只能是 auto、isim 或 imsi，不是 %q", *as)
	}
	cfg, err := conn.one()
	if err != nil {
		return err
	}
	// The SIP library logs whole messages, IMSI and numbers included.
	hostvoice.UseSIPLogger(slog.New(slog.NewTextHandler(os.Stderr, nil)))
	// SIGHUP too: docker run passes it on when the ssh session drops, and
	// unhandled it would end the probe without deregistering.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer stop()
	return probe(ctx, probeOptions{
		Transport: cfg, Connect: *step != "check", Register: *step == "register",
		DialPCSCF: *dial, PANI: *pani, Identity: *as, RegisterLimit: *limit, Hold: *hold,
	}, os.Stdout)
}

// probe opens the module's AT and QMI ports and reports the module's VoLTE
// setting and P-CSCF, what kind of identities the SIM's ISIM holds, and
// whether the SIM can answer an IMS-AKA challenge.
// With Connect it brings up ims, reports it, holds it for o.Hold and stops
// it; with Register it also registers IMS over it and deregisters. It never
// changes the module's VoLTE setting: connect and register need the module
// switched to host IMS first (ims-mode host), so the host never registers
// the number while the module has it.
func probe(ctx context.Context, o probeOptions, out io.Writer) (err error) {
	say := func(format string, a ...any) { fmt.Fprintf(out, format+"\n", a...) }
	port, err := transport.Open(o.Transport)
	if err != nil {
		return fmt.Errorf("AT 口打不开：%w", err)
	}
	session := modem.NewSession(port)
	defer session.Close()
	m := modem.New(session)

	lines, err := session.Command(ctx, "ATI", 5*time.Second)
	if err != nil {
		return fmt.Errorf("模组不回 ATI：%w", err)
	}
	say("模组：%s", strings.Join(lines, " / "))

	link, err := transport.OpenQMI(o.Transport, port)
	if err != nil {
		return fmt.Errorf("QMI 口打不开：%w", err)
	}
	var st *imsnet.Stack // set once the ims connection carries packets
	defer func() {
		link.Close() // before the AT port, which holds its USB device
		if st != nil {
			st.Close() // its reader returns now that the link is closed
		}
	}()
	pctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	err = qmi.Ping(pctx, link)
	cancel()
	if err != nil {
		return fmt.Errorf("QMI 口：%w", err)
	}
	say("QMI 有回应")

	mode, ready, err := m.IMSMode(ctx)
	if err != nil {
		return fmt.Errorf("读不到 VoLTE 设置：%w", err)
	}
	say("VoLTE 设置 %d，%s", mode, readyWord(ready))
	reportContexts(ctx, m, say)
	say("运营商配置：%s", operatorFile(ctx, session))
	if atPCSCF, err := m.PCSCF(ctx, probeCID); err != nil {
		say("P-CSCF（AT）读不到：%v", err)
	} else {
		say("P-CSCF（AT）%d 个", len(atPCSCF))
	}
	id, idErr := m.ReadIdentity(ctx)
	if idErr == nil && id.IMSI == "" {
		idErr = errors.New("模组没有报告 IMSI")
	}
	isim, isimErr := hostvoice.ReadISIM(ctx, link)
	reportISIM(id, idErr, isim, isimErr, say)
	if isim.Unreleased != nil {
		say("读完 ISIM，模组可能还占着一个 QMI 客户端号（%v），重启模组才会清掉", isim.Unreleased)
	}
	usimErr := reportUSIM(ctx, m, say)
	if !o.Connect {
		return nil
	}
	if mode != modem.IMSOff || ready {
		say("先用 ims-mode host 切到主机方式（现在设置 %d，%s），这次什么都没动", mode, readyWord(ready))
		return errors.New("模组不是主机方式")
	}

	var as ims.Identity
	if o.Register {
		if as, err = pickIdentity(o.Identity, id, idErr, isim, isimErr); err != nil {
			say("登记：不做：%v", err)
			return err
		}
		if usimErr != nil {
			say("登记：不做：SIM 算不了鉴权")
			return usimErr
		}
	}

	sctx, cancel := context.WithTimeout(ctx, probeStartLimit)
	ds, err := qmi.StartData(sctx, link, "ims", qmi.IMSProfile)
	cancel()
	if err != nil {
		say("ims 连接拉不起来：%v", err)
		return err
	}
	defer func() {
		stctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), probeStopLimit)
		defer cancel()
		if serr := ds.Stop(stctx); serr != nil {
			say("停 ims 连接出错：%v", serr)
			err = errors.Join(err, fmt.Errorf("ims 连接没停干净：%w", serr))
		} else {
			say("ims 连接已停")
		}
	}()
	say("ims 连接已拉起：地址%s，前缀 /%d，网关%s，MTU %d", have(ds.Addr.IsValid()), ds.Addr.Bits(), have(ds.Gateway.IsValid()), ds.MTU)

	atPCSCF, atErr := m.PCSCF(ctx, probeCID)
	atPCSCF = slices.DeleteFunc(atPCSCF, func(a netip.Addr) bool { return !a.Is6() || a.Is4In6() })
	say("P-CSCF：QMI %d 个，AT %d 个，%s", len(ds.PCSCF), len(atPCSCF), sameWord(ds.PCSCF, atPCSCF))
	if ds.PCSCFErr != nil {
		say("QMI 读 P-CSCF 出错：%v", ds.PCSCFErr)
	}
	if atErr != nil {
		say("AT 读 P-CSCF 出错：%v", atErr)
	}
	reportContexts(ctx, m, say)

	if o.DialPCSCF || o.Register {
		// Not the link itself: the stack would close it, and the
		// connection still has to be stopped over it.
		st, err = imsnet.New(packetsOnly{link}, imsnet.Config{Addr: ds.Addr.Addr(), MTU: ds.MTU})
		if err != nil {
			return fmt.Errorf("主机网络栈起不来：%w", err)
		}
	}
	if o.DialPCSCF {
		targets := append(slices.Clone(ds.PCSCF), atPCSCF...)
		if len(targets) == 0 {
			say("没有 IPv6 的 P-CSCF，不做 TCP 握手")
		} else {
			say("TCP 握手到 P-CSCF 5060：%s", handshake(ctx, st, targets[0], ds.Addr.Addr()))
		}
	}

	var down <-chan struct{} = ds.Down()
	var reg probeReg
	if o.Register {
		pcscf, perr := hostvoice.PickPCSCF(ds.PCSCF, func() ([]netip.Addr, error) { return atPCSCF, atErr })
		if perr != nil {
			say("登记：没有可用的 P-CSCF（%v）", perr)
			return perr
		}
		var rerr error
		reg, rerr = probeRegister(ctx, o, m, st, pcscf, id, as, say)
		// Before the connection stops (deferred earlier, so it runs later).
		defer func() { err = errors.Join(err, reg.stop()) }()
		if rerr != nil {
			return rerr
		}
	}

	if o.Hold > 0 {
		say("保持 %s", o.Hold)
		t := time.NewTimer(o.Hold)
		defer t.Stop()
		select {
		case <-t.C:
		case <-down:
			say("保持期间模组报 ims 连接断了")
			return errors.New("ims 连接中途断了")
		case <-reg.over: // never without a registration
			say("保持期间登记没了：%s", reg.why())
			return errors.New("登记中途没了")
		case <-ctx.Done():
			say("被打断，开始收尾")
			return ctx.Err()
		}
	}
	return nil
}

// usimAuth answers IMS-AKA challenges with the module's USIM.
type usimAuth struct{ m *modem.Modem }

func (a usimAuth) Authenticate(ctx context.Context, rand, autn [16]byte) (aka.Result, error) {
	return a.m.AuthenticateUSIM(ctx, rand, autn)
}

// probeReg is the probe's one registration.
type probeReg struct {
	over <-chan struct{} // closed when it failed or was lost
	why  func() string   // the reason, once over
	stop func() error    // ends it
}

// probeRegister registers IMS once over st and waits for the outcome, at
// most o.RegisterLimit; neither a failure nor a loss later on is tried
// again on the real network. The returned stop deregisters (the UA waits at
// most 6 s) and reports an unconfirmed deregistration as an error; it is
// valid even when registering failed.
func probeRegister(ctx context.Context, o probeOptions, m *modem.Modem, st *imsnet.Stack, pcscf []netip.Addr, id modem.Identity, as ims.Identity, say func(string, ...any)) (probeReg, error) {
	say("登记用的身份：%s", map[bool]string{true: "ISIM 里的", false: "IMSI 推出的"}[as.FromISIM()])
	pani := ""
	if o.PANI {
		if status, err := m.ReadStatus(ctx); err == nil {
			pani = hostvoice.AccessInfo(status.Cell)
		}
		say("接入网信息：%s", map[bool]string{true: "带（服务小区）", false: "读不到服务小区，不带"}[pani != ""])
	} else {
		say("接入网信息：不带")
	}

	ua, err := ims.New(ims.Config{
		Identity: as,
		Net:      st, PCSCF: pcscf, Auth: usimAuth{m},
		AccessInfo: func() string { return pani },
		Trace:      func(line string) { say("  %s", line) },
		Scrub:      func(s string) string { return hostvoice.Scrub(s, id, as) },
		Log:        slog.New(slog.NewTextHandler(io.Discard, nil)), // Run returns the error, scrubbed below
		Once:       true,
	})
	if err != nil {
		return probeReg{stop: func() error { return nil }}, err
	}
	// Only stop ends the UA: it says what became of the registration.
	uaCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	over := make(chan struct{})
	var runErr error // once over
	go func() {
		defer close(over)
		runErr = ua.Run(uaCtx)
	}()
	why := func() string { return ims.Redact(hostvoice.Scrub(fmt.Sprint(runErr), id, as)) }
	registered := false
	stop := func() error {
		cancel()
		<-over
		reportDrops(st, say)
		unheard := ""
		if !registered {
			unheard = "登记请求已经发出，网络可能收下了："
		}
		switch ua.Ending() {
		case ims.Deregistered:
			say("%s已注销", unheard)
		case ims.Unconfirmed:
			say("%s注销没得到确认（网络会在有效期到时清掉这次登记）", unheard)
			return errors.New("注销没确认")
		}
		return nil
	}

	reg := probeReg{over: over, why: why, stop: stop}

	limit := time.NewTimer(o.RegisterLimit)
	defer limit.Stop()
	for {
		select {
		case <-ua.Changes():
			if state := ua.State(); state.Registered {
				registered = true
				say("登记：成功，有效期 %d 秒，公有身份 %d 个", int(time.Until(state.Until).Round(time.Second).Seconds()), len(state.IMPUs))
				return reg, nil
			}
		case <-limit.C:
			say("登记：没成功：%s 内没有结果", o.RegisterLimit)
			return reg, errors.New("登记没成功")
		case <-over:
			say("登记：没成功：%s", why())
			return reg, errors.New("登记没成功")
		case <-ctx.Done():
			say("被打断，开始收尾")
			return reg, ctx.Err()
		}
	}
}

// reportDrops says which packets the host's network dropped, and why: a
// signaling message that never shows up may be among them.
func reportDrops(st *imsnet.Stack, say func(string, ...any)) {
	say("主机网络丢掉的包：%s", cmp.Or(imsnet.DropText(st.Drops()), "无"))
}

// reportISIM says whether the SIM has an ISIM and what kind of identities
// are in it, quoting none.
func reportISIM(id modem.Identity, idErr error, isim qmi.ISIM, isimErr error, say func(string, ...any)) {
	switch {
	case errors.Is(isimErr, qmi.ErrNoISIM):
		say("ISIM：卡上没有")
	case isimErr != nil:
		say("ISIM：读不到：%s", ims.Redact(isimErr.Error()))
	case idErr != nil:
		say("ISIM：有，但读不到 IMSI（%v），没法比对", idErr)
	default:
		say("ISIM：有")
		for _, line := range hostvoice.DescribeISIM(id, isim) {
			say("  %s", line)
		}
		if _, err := hostvoice.RegisterAs(id, isim, nil); err != nil {
			say("  不能用来登记：%s", ims.Redact(err.Error()))
		}
	}
}

// reportUSIM has the SIM answer a made-up challenge, so that a SIM that
// cannot answer is found out before the network sends a real one.
func reportUSIM(ctx context.Context, m *modem.Modem, say func(string, ...any)) error {
	first, err := m.TryUSIM(ctx)
	switch {
	case err != nil && first != 0:
		say("SIM 鉴权试算（假挑战）：不行：先回了 %04X；%v", first, err)
	case err != nil:
		say("SIM 鉴权试算（假挑战）：不行：%v", err)
	case first != 0:
		say("SIM 鉴权试算（假挑战）：能用；先回了 %04X，选中 USIM 以后正常", first)
	default:
		say("SIM 鉴权试算（假挑战）：能用")
	}
	return err
}

// pickIdentity is what to register as. By default an ISIM that is there
// but cannot be used stops the registration: the network would only refuse
// the wrong identity again.
func pickIdentity(want string, id modem.Identity, idErr error, isim qmi.ISIM, isimErr error) (ims.Identity, error) {
	if idErr != nil {
		return ims.Identity{}, fmt.Errorf("读不到 SIM 身份：%w", idErr)
	}
	if want == "imsi" {
		return ims.Identity{IMSI: id.IMSI, IMEI: id.IMEI}, nil
	}
	as, err := hostvoice.RegisterAs(id, isim, isimErr)
	switch {
	case err != nil:
		return as, fmt.Errorf("ISIM 用不上（%s）；要用 IMSI 推出的身份，加 -identity imsi", ims.Redact(err.Error()))
	case want == "isim" && !as.FromISIM():
		return as, errors.New("卡上没有 ISIM 身份")
	}
	return as, nil
}

// reportContexts lists the module's active connections by cid and APN.
func reportContexts(ctx context.Context, m *modem.Modem, say func(string, ...any)) {
	list, err := m.Contexts(ctx)
	if err != nil {
		say("连接列表读不到：%v", err)
		return
	}
	var parts []string
	for _, c := range list {
		parts = append(parts, fmt.Sprintf("cid %d（%s，P-CSCF %d 个）", c.CID, c.APN, c.PCSCF))
	}
	if len(parts) == 0 {
		parts = []string{"无"}
	}
	say("模组的连接：%s", strings.Join(parts, "、"))
}

// handshake opens and closes one TCP connection to the P-CSCF's SIP port.
// Its answer names neither end.
func handshake(ctx context.Context, st *imsnet.Stack, to, self netip.Addr) string {
	dctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	c, err := st.DialTCP(dctx, 0, netip.AddrPortFrom(to, 5060))
	if err != nil {
		return "不通（" + scrubAddrs(err.Error(), to, self) + "）"
	}
	c.Close()
	return "通"
}

// scrubAddrs takes the addresses out of msg.
func scrubAddrs(msg string, addrs ...netip.Addr) string {
	for _, a := range addrs {
		msg = strings.ReplaceAll(msg, a.String(), "…")
		msg = strings.ReplaceAll(msg, a.StringExpanded(), "…")
	}
	return msg
}

// packetsOnly hands the stack a link's packets without its Close.
type packetsOnly struct{ l qmi.Link }

func (p packetsOnly) ReadPacket(b []byte) (int, error) { return p.l.ReadPacket(b) }
func (p packetsOnly) WritePacket(b []byte) error       { return p.l.WritePacket(b) }

func readyWord(ready bool) string {
	if ready {
		return "模组自带 IMS 就绪"
	}
	return "模组自带 IMS 未就绪"
}

func have(ok bool) string {
	if ok {
		return "有"
	}
	return "无"
}

// sameWord compares two P-CSCF lists as sets.
func sameWord(a, b []netip.Addr) string {
	x, y := slices.Clone(a), slices.Clone(b)
	slices.SortFunc(x, netip.Addr.Compare)
	slices.SortFunc(y, netip.Addr.Compare)
	if slices.Equal(slices.Compact(x), slices.Compact(y)) {
		return "一致"
	}
	return "不一致"
}
