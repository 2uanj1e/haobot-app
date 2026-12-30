package main

import (
	"bytes"
	"context"
	"errors"
	"net/netip"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/damonto/wwan-go/qcom"

	"github.com/f0rmatting/haobot/internal/agent/modem"
	"github.com/f0rmatting/haobot/internal/agent/qmi"
	"github.com/f0rmatting/haobot/internal/agent/simims"
	"github.com/f0rmatting/haobot/internal/agent/simmodem"
	"github.com/f0rmatting/haobot/internal/agent/transport"
)

var simProbe = transport.Config{Kind: transport.KindSim, Device: "sim0"}

// probeHub makes a fresh one-module hub the sim transport's default and
// shortens the probe's waits.
func probeHub(t *testing.T) (*simmodem.Hub, *simmodem.Device) {
	t.Helper()
	previous := simmodem.Default
	hub := simmodem.NewHub(1)
	simmodem.Default = hub
	stopLimit := probeStopLimit
	probeStopLimit = 2 * time.Second
	t.Cleanup(func() {
		hub.Close()
		simmodem.Default = previous
		probeStopLimit = stopLimit
	})
	return hub, hub.Device("sim0")
}

// probeOut collects the probe's output and says when a line appears.
type probeOut struct {
	mu   sync.Mutex
	buf  bytes.Buffer
	want string
	seen chan struct{}
}

func (w *probeOut) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.buf.Write(p)
	if w.want != "" && strings.Contains(w.buf.String(), w.want) {
		w.want = ""
		close(w.seen)
	}
	return len(p), nil
}

func (w *probeOut) String() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.buf.String()
}

func runProbe(t *testing.T, o probeOptions) (string, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	var out probeOut
	err := probe(ctx, o, &out)
	return out.String(), err
}

func mustSay(t *testing.T, out string, lines ...string) {
	t.Helper()
	for _, l := range lines {
		if !strings.Contains(out, l) {
			t.Fatalf("output lacks %q:\n%s", l, out)
		}
	}
}

func mustNotSay(t *testing.T, out string, lines ...string) {
	t.Helper()
	for _, l := range lines {
		if strings.Contains(out, l) {
			t.Fatalf("output has %q:\n%s", l, out)
		}
	}
}

// probeReleased checks that the probe gave both ports back.
func probeReleased(t *testing.T, hub *simmodem.Hub) {
	t.Helper()
	link, err := hub.OpenQMI("sim0")
	if err != nil {
		t.Fatalf("QMI port still held: %v", err)
	}
	link.Close()
	deadline := time.Now().Add(2 * time.Second)
	for hub.Device("sim0").ATOpen() {
		if time.Now().After(deadline) {
			t.Fatal("AT port still held")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestProbeCheck(t *testing.T) {
	hub, d := probeHub(t)
	out, err := runProbe(t, probeOptions{Transport: simProbe})
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	mustSay(t, out, "EC20CEFAGR08A03M4G", "QMI 有回应", "VoLTE 设置 0，模组自带 IMS 就绪",
		"cid 1（cmnet，P-CSCF 0 个）、cid 5（ims，P-CSCF 1 个）", "运营商配置：Volte_OpenMkt-Commercial-CMCC", "P-CSCF（AT）1 个")
	mustNotSay(t, out, "ims 连接已拉起", "已停")
	if d.IMSMode() != 0 {
		t.Fatalf("VoLTE setting %d", d.IMSMode())
	}
	probeReleased(t, hub)
}

// toHostAtOnce sets the module's VoLTE to 2 on a module that takes it at
// once, as ims-mode host leaves a real one.
func toHostAtOnce(t *testing.T, hub *simmodem.Hub) {
	t.Helper()
	port, err := hub.Open("sim0")
	if err != nil {
		t.Fatal(err)
	}
	s := modem.NewSession(port)
	defer s.Close()
	if err := modem.New(s).SetIMSMode(context.Background(), modem.IMSOff); err != nil {
		t.Fatal(err)
	}
}

func TestProbeConnect(t *testing.T) {
	hub, d := probeHub(t)
	toHostAtOnce(t, hub)
	out, err := runProbe(t, probeOptions{Transport: simProbe, Connect: true, DialPCSCF: true, Hold: 100 * time.Millisecond})
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	mustSay(t, out, "VoLTE 设置 2，模组自带 IMS 未就绪", "ims 连接已拉起：地址有，前缀 /64，网关有，MTU 1400",
		"P-CSCF：QMI 1 个，AT 1 个，一致", "TCP 握手到 P-CSCF 5060：通", "保持 100ms", "ims 连接已停")
	mustNotSay(t, out, d.IMSI(), d.IMEI(), d.Number(), "fd8a", "设回")
	if d.IMSMode() != modem.IMSOff || d.IMSProfile() != 0 {
		t.Fatalf("VoLTE setting %d", d.IMSMode())
	}
	probeReleased(t, hub)
}

func TestProbeConnectNeedsHostMode(t *testing.T) {
	hub, d := probeHub(t)
	d.SetIMSNeedsRestart(true)
	for _, o := range []probeOptions{{Connect: true}, {Connect: true, Register: true}} {
		o.Transport = simProbe
		out, err := runProbe(t, o)
		if err == nil {
			t.Fatalf("passed:\n%s", out)
		}
		mustSay(t, out, "先用 ims-mode host 切到主机方式（现在设置 0")
		mustNotSay(t, out, "ims 连接已拉起")
		probeReleased(t, hub)
	}
	// Set but not yet in effect: still the module's.
	toHostAtOnce(t, hub)
	out, err := runProbe(t, probeOptions{Transport: simProbe, Connect: true})
	if err == nil {
		t.Fatalf("passed:\n%s", out)
	}
	mustSay(t, out, "现在设置 2，模组自带 IMS 就绪")
	if d.IMSMode() != modem.IMSOff || d.Reboots() != 0 {
		t.Fatalf("setting %d, %d reboots", d.IMSMode(), d.Reboots())
	}
	probeReleased(t, hub)
}

func TestProbeConnectRefused(t *testing.T) {
	hub, d := probeHub(t)
	toHostAtOnce(t, hub)
	d.RefuseIMS(33)
	out, err := runProbe(t, probeOptions{Transport: simProbe, Connect: true, Hold: time.Second})
	if err == nil {
		t.Fatalf("refused connection passed:\n%s", out)
	}
	mustSay(t, out, "ims 连接拉不起来", "结束原因 33")
	probeReleased(t, hub)
}

func TestProbeStopsOnCancel(t *testing.T) {
	hub, _ := probeHub(t)
	toHostAtOnce(t, hub)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	out := &probeOut{want: "保持 1m0s", seen: make(chan struct{})}
	done := make(chan error, 1)
	go func() {
		done <- probe(ctx, probeOptions{Transport: simProbe, Connect: true, Register: true, PANI: true, RegisterLimit: 10 * time.Second, Hold: time.Minute}, out)
	}()
	select {
	case <-out.seen:
	case err := <-done:
		t.Fatalf("probe ended early: %v\n%s", err, out)
	case <-time.After(20 * time.Second):
		t.Fatalf("never held:\n%s", out)
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("probe = %v\n%s", err, out)
		}
	case <-time.After(20 * time.Second):
		t.Fatalf("probe did not stop:\n%s", out)
	}
	mustSay(t, out.String(), "被打断", "已注销", "ims 连接已停")
	if hub.Core().Registered(hub.Device("sim0").Number()) {
		t.Fatal("still registered at the core")
	}
	probeReleased(t, hub)
}

// A QMI port that cannot be opened stops the probe before it reads more.
func TestProbeQMIBusy(t *testing.T) {
	hub, _ := probeHub(t)
	held, err := hub.OpenQMI("sim0")
	if err != nil {
		t.Fatal(err)
	}
	out, err := runProbe(t, probeOptions{Transport: simProbe, Connect: true})
	held.Close()
	if err == nil || !strings.Contains(err.Error(), "QMI 口打不开") {
		t.Fatalf("probe = %v\n%s", err, out)
	}
	mustNotSay(t, out, "VoLTE")
}

// A connection that will not stop fails the probe.
func TestProbeStopFailureFails(t *testing.T) {
	hub, d := probeHub(t)
	toHostAtOnce(t, hub)
	d.HangIMSStop(true)
	probeStopLimit = 300 * time.Millisecond
	out, err := runProbe(t, probeOptions{Transport: simProbe, Connect: true, DialPCSCF: true})
	if err == nil || !strings.Contains(err.Error(), "没停干净") {
		t.Fatalf("probe = %v\n%s", err, out)
	}
	mustSay(t, out, "TCP 握手到 P-CSCF 5060：通", "停 ims 连接出错")
	probeReleased(t, hub)
}

func registerOptions() probeOptions {
	return probeOptions{Transport: simProbe, Connect: true, Register: true, PANI: true, RegisterLimit: 10 * time.Second, Hold: 100 * time.Millisecond}
}

func TestProbeRegister(t *testing.T) {
	hub, d := probeHub(t)
	toHostAtOnce(t, hub)
	out, err := runProbe(t, registerOptions())
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	mustSay(t, out, "接入网信息：带", "→ REGISTER", "← 401", "← 200", "登记：成功，有效期 600000 秒，公有身份 2 个",
		"保持 100ms", "主机网络丢掉的包：无", "已注销", "ims 连接已停")
	mustNotSay(t, out, d.IMSI(), d.IMEI(), d.Number(), "138000010", "fd8a", "001A0001A2B")
	if strings.Index(out, "已注销") > strings.Index(out, "ims 连接已停") {
		t.Fatalf("the connection stopped before the deregistration:\n%s", out)
	}
	if hub.Core().Registered(d.Number()) {
		t.Fatal("still registered at the core")
	}
	if r := hub.Core().LastRegister(d.Number()); r == nil || r.GetHeader("P-Access-Network-Info") == nil {
		t.Fatalf("REGISTER without P-Access-Network-Info: %v", r)
	}
	if d.IMSMode() != modem.IMSOff {
		t.Fatalf("VoLTE setting %d", d.IMSMode())
	}
	probeReleased(t, hub)
}

// coreOf is hub's core, which starts with the first QMI port.
func coreOf(t *testing.T, hub *simmodem.Hub) *simims.Core {
	t.Helper()
	if hub.Core() == nil {
		l, err := hub.OpenQMI("sim0")
		if err != nil {
			t.Fatal(err)
		}
		l.Close()
	}
	return hub.Core()
}

// The network quotes the ISIM's identities in its refusal.
func TestProbeHidesQuotedISIM(t *testing.T) {
	hub, d := probeHub(t)
	d.SetISIM(qmi.ISIM{IMPI: "zhangsan198001@bj.ims.example.org", Domain: "bj.ims.example.org", IMPUs: []string{"sip:lisi.home@bj.ims.example.org"}})
	toHostAtOnce(t, hub)
	core := coreOf(t, hub)
	core.RejectSaying("no such user zhangsan198001 or lisi.home in bj.ims.example.org")
	core.RejectRegister(404)
	out, err := runProbe(t, registerOptions())
	if err == nil {
		t.Fatalf("passed:\n%s", out)
	}
	mustSay(t, out, "登记用的身份：ISIM 里的", "← 404 no such user", "登记：没成功：")
	mustNotSay(t, out, "zhangsan", "lisi", "bj.")
}

// A SIM that cannot answer is found out before the network is asked.
func TestProbeSIMCannotAnswer(t *testing.T) {
	hub, d := probeHub(t)
	d.FailUSIM(0x6982)
	out, err := runProbe(t, probeOptions{Transport: simProbe})
	if err != nil {
		t.Fatalf("check: %v\n%s", err, out)
	}
	mustSay(t, out, "SIM 鉴权试算（假挑战）：不行：先回了 6985；SIM 鉴权失败（状态字 6982）")
	toHostAtOnce(t, hub)
	out, err = runProbe(t, registerOptions())
	if err == nil {
		t.Fatalf("passed:\n%s", out)
	}
	mustSay(t, out, "登记：不做：SIM 算不了鉴权")
	mustNotSay(t, out, "ims 连接已拉起", "REGISTER")
	if got := coreOf(t, hub).Requests(d.Number()); len(got) != 0 {
		t.Fatalf("the network got %q", got)
	}
	probeReleased(t, hub)
}

func TestProbeRegisterRejected(t *testing.T) {
	hub, d := probeHub(t)
	toHostAtOnce(t, hub)
	coreOf(t, hub).RejectRegister(403)
	out, err := runProbe(t, registerOptions())
	if err == nil {
		t.Fatalf("passed:\n%s", out)
	}
	mustSay(t, out, "→ REGISTER", "← 403", "rejected for test", "登记：没成功", "ims 连接已停")
	mustNotSay(t, out, "已注销", "保持", d.IMSI(), d.Number())
	if n := strings.Count(out, "→ REGISTER"); n != 1 {
		t.Fatalf("%d REGISTERs, want no retry:\n%s", n, out)
	}
	probeReleased(t, hub)
}

// A deregistration the network does not confirm fails the probe; the
// connection still stops.
func TestProbeDeregisterUnconfirmed(t *testing.T) {
	hub, _ := probeHub(t)
	toHostAtOnce(t, hub)
	o := registerOptions()
	o.Hold = 3 * time.Second
	out := &probeOut{want: "保持 3s", seen: make(chan struct{})}
	go func() {
		<-out.seen
		hub.Core().RejectRegister(403)
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	err := probe(ctx, o, out)
	if err == nil || !strings.Contains(err.Error(), "注销没确认") {
		t.Fatalf("probe = %v\n%s", err, out)
	}
	mustSay(t, out.String(), "登记：成功", "注销没得到确认", "ims 连接已停")
	mustNotSay(t, out.String(), "已注销")
	probeReleased(t, hub)
}

// Stopped while the network decides on the REGISTER: the probe takes back
// what the network may have accepted, and says so.
func TestProbeStoppedWhileRegistering(t *testing.T) {
	for name, limit := range map[string]time.Duration{"interrupted": 10 * time.Second, "out of time": 2 * time.Second} {
		t.Run(name, func(t *testing.T) {
			hub, d := probeHub(t)
			toHostAtOnce(t, hub)
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			// The 200 comes after the end of the probe's time, or of our patience.
			core, slowly := coreOf(t, hub), time.Second
			if name == "out of time" {
				slowly = 3 * time.Second
			}
			core.AnswerSlowly(slowly)
			out := new(probeOut)
			go func() {
				for !core.Registered(d.Number()) && ctx.Err() == nil {
					time.Sleep(5 * time.Millisecond)
				}
				if name == "interrupted" {
					cancel()
				}
			}()
			o := registerOptions()
			o.RegisterLimit = limit
			if err := probe(ctx, o, out); err == nil {
				t.Fatalf("passed:\n%s", out)
			}
			mustSay(t, out.String(), "登记请求已经发出，网络可能收下了：已注销", "ims 连接已停")
			mustNotSay(t, out.String(), "登记：成功", "保持", "→ SUBSCRIBE")
			if hub.Core().Registered(d.Number()) {
				t.Fatalf("still registered at the core:\n%s", out)
			}
			probeReleased(t, hub)
		})
	}
}

// The network ends the registration while the probe holds it: say so, stop,
// and register no second time.
func TestProbeRegistrationLost(t *testing.T) {
	hub, d := probeHub(t)
	toHostAtOnce(t, hub)
	o := registerOptions()
	o.Hold = 20 * time.Second
	out := new(probeOut)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	go func() {
		for s := ""; !strings.Contains(s, "保持 20s") || !strings.Contains(s, "← NOTIFY"); s = out.String() {
			if ctx.Err() != nil {
				return
			}
			time.Sleep(5 * time.Millisecond)
		}
		hub.Core().Deregister(d.Number())
	}()
	err := probe(ctx, o, out)
	if err == nil || !strings.Contains(err.Error(), "登记中途没了") {
		t.Fatalf("probe = %v\n%s", err, out)
	}
	mustSay(t, out.String(), "登记：成功", "保持期间登记没了：网络通知登记已注销", "ims 连接已停")
	mustNotSay(t, out.String(), "注销没得到确认", "\n已注销")
	if n := strings.Count(strings.Join(hub.Core().Requests(d.Number()), "\n"), "REGISTER plain"); n != 1 {
		t.Fatalf("%d registrations\n%s", n, out)
	}
	probeReleased(t, hub)
}

func TestProbeRegisterWithoutPANI(t *testing.T) {
	hub, d := probeHub(t)
	toHostAtOnce(t, hub)
	o := registerOptions()
	o.PANI = false
	out, err := runProbe(t, o)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	mustSay(t, out, "接入网信息：不带")
	r := hub.Core().LastRegister(d.Number())
	if r == nil || r.GetHeader("P-Access-Network-Info") != nil {
		t.Fatalf("REGISTER %v", r)
	}
}

// secretsOf is what no output may carry about the device's SIM.
func secretsOf(d *simmodem.Device) []string {
	isim := d.TestISIM()
	return []string{d.IMSI(), d.IMEI(), d.Number(), "138000010", isim.IMPI, isim.IMPUs[0], "gd.ims"}
}

func TestProbeReportsISIM(t *testing.T) {
	hub, d := probeHub(t)
	d.SetISIM(d.TestISIM())
	out, err := runProbe(t, probeOptions{Transport: simProbe})
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	mustSay(t, out, "ISIM：有", "私有身份：用户部分是本机号码，域和 IMSI 推出的不一样（….ims.mnc000.mcc460.3gppnetwork.org）",
		"归属域：域和 IMSI 推出的不一样", "公有身份：sip（本机号码，域和 IMSI 推出的不一样", "tel（本机号码）")
	mustNotSay(t, out, secretsOf(d)...)
	probeReleased(t, hub)
}

// An ISIM that cannot be registered with is found out by the check, before
// the module is switched for it.
func TestProbeReportsUnusableISIM(t *testing.T) {
	hub, d := probeHub(t)
	d.SetISIM(qmi.ISIM{IMPI: d.IMSI()})
	out, err := runProbe(t, probeOptions{Transport: simProbe})
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	mustSay(t, out, "私有身份：用户部分是 IMSI，没有域", "不能用来登记：ISIM 的私有身份格式不对")
	mustNotSay(t, out, secretsOf(d)...)
	probeReleased(t, hub)
}

func TestProbeWithoutISIM(t *testing.T) {
	hub, _ := probeHub(t)
	out, err := runProbe(t, probeOptions{Transport: simProbe})
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	mustSay(t, out, "ISIM：卡上没有", "SIM 鉴权试算（假挑战）：能用；先回了 6985，选中 USIM 以后正常")
	probeReleased(t, hub)
}

func TestProbeRegistersWithISIM(t *testing.T) {
	hub, d := probeHub(t)
	d.SetISIM(d.TestISIM())
	toHostAtOnce(t, hub)
	out, err := runProbe(t, registerOptions())
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	mustSay(t, out, "登记用的身份：ISIM 里的", "登记：成功", "已注销")
	mustNotSay(t, out, secretsOf(d)...)
	r := hub.Core().LastRegister(d.Number())
	if r == nil || r.To() == nil || r.To().Address.String() != d.TestISIM().IMPUs[0] || r.Recipient.Host != d.TestISIM().Domain {
		t.Fatalf("REGISTER %v", r)
	}
	probeReleased(t, hub)
}

// The IMSI's identities on a SIM whose network wants the ISIM's: the
// challenge goes well and the answer is 404. The probe does not retry.
func TestProbeRegisterIMSIIdentityRefused(t *testing.T) {
	hub, d := probeHub(t)
	d.SetISIM(d.TestISIM())
	toHostAtOnce(t, hub)
	o := registerOptions()
	o.Identity = "imsi"
	out, err := runProbe(t, o)
	if err == nil {
		t.Fatalf("passed:\n%s", out)
	}
	mustSay(t, out, "登记用的身份：IMSI 推出的", "← 401", "← 404 Not Found", "Retry-After 797", "登记：没成功", "ims 连接已停")
	mustNotSay(t, out, secretsOf(d)...)
	if n := strings.Count(out, "→ REGISTER"); n != 2 {
		t.Fatalf("%d REGISTERs:\n%s", n, out)
	}
	probeReleased(t, hub)
}

// An ISIM that is there but cannot be read stops the registration before
// the ims connection, unless the IMSI's identities are asked for.
func TestProbeISIMUnreadable(t *testing.T) {
	hub, d := probeHub(t)
	d.SetISIM(d.TestISIM())
	d.FailISIM(qcom.QMIErrorAccessDenied)
	toHostAtOnce(t, hub)
	out, err := runProbe(t, registerOptions())
	if err == nil {
		t.Fatalf("passed:\n%s", out)
	}
	mustSay(t, out, "ISIM：读不到", "登记：不做", "-identity imsi")
	mustNotSay(t, out, "ims 连接已拉起", "→ REGISTER")
	probeReleased(t, hub)
	o := registerOptions()
	o.Identity = "imsi"
	out, _ = runProbe(t, o)
	mustSay(t, out, "登记用的身份：IMSI 推出的", "→ REGISTER")
	probeReleased(t, hub)
}

func TestProbeISIMWantedButMissing(t *testing.T) {
	hub, _ := probeHub(t)
	toHostAtOnce(t, hub)
	o := registerOptions()
	o.Identity = "isim"
	out, err := runProbe(t, o)
	if err == nil {
		t.Fatalf("passed:\n%s", out)
	}
	mustSay(t, out, "登记：不做：卡上没有 ISIM 身份")
	mustNotSay(t, out, "→ REGISTER")
	probeReleased(t, hub)
}

func TestScrubAddrs(t *testing.T) {
	to, self := netip.MustParseAddr("fd8a:1::1"), netip.MustParseAddr("2409:8a00::5")
	msg := "连接 [fd8a:1::1]:5060：no route to fd8a:0001:0000:0000:0000:0000:0000:0001 from 2409:8a00::5"
	got := scrubAddrs(msg, to, self)
	if strings.Contains(got, "fd8a") || strings.Contains(got, "2409") || !strings.Contains(got, "no route") {
		t.Fatalf("scrubAddrs = %q", got)
	}
}
