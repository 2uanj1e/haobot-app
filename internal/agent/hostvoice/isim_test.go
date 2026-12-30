package hostvoice

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/damonto/wwan-go/qcom"

	"github.com/f0rmatting/haobot/internal/agent/ims"
	"github.com/f0rmatting/haobot/internal/agent/modem"
	"github.com/f0rmatting/haobot/internal/agent/qmi"
	"github.com/f0rmatting/haobot/internal/agent/qmi/qmitest"
)

func TestRegisterAs(t *testing.T) {
	id := modem.Identity{IMSI: "460000000001001", IMEI: "866000000001001"}
	good := qmi.ISIM{IMPI: "a@h.example", Domain: "h.example", IMPUs: []string{"sip:a@h.example"}}
	for name, c := range map[string]struct {
		isim     qmi.ISIM
		err      error
		fromISIM bool
		fails    bool
	}{
		"ISIM":        {isim: good, fromISIM: true},
		"none":        {err: qmi.ErrNoISIM},
		"blank":       {},
		"unreadable":  {err: errors.New("x"), fails: true},
		"no public":   {isim: qmi.ISIM{IMPI: "a@h.example", Domain: "h.example"}, fails: true},
		"no private":  {isim: qmi.ISIM{Domain: "h.example", IMPUs: good.IMPUs}, fails: true},
		"only domain": {isim: qmi.ISIM{Domain: "h.example"}, fails: true},
	} {
		as, err := RegisterAs(id, c.isim, c.err)
		if as.FromISIM() != c.fromISIM || (err != nil) != c.fails || as.IMSI != id.IMSI || as.IMEI != id.IMEI {
			t.Errorf("%s: %+v, %v", name, as, err)
		}
	}
}

func TestDescribeISIMQuotesNothing(t *testing.T) {
	id := modem.Identity{IMSI: "460000000001001", Number: "13800001001"}
	home := "ims.mnc000.mcc460.3gppnetwork.org"
	for _, c := range []struct {
		isim qmi.ISIM
		want []string
	}{
		{qmi.ISIM{IMPI: id.IMSI + "@" + home, Domain: home, IMPUs: []string{"sip:" + id.IMSI + "@" + home}},
			[]string{"私有身份：用户部分是 IMSI，域和 IMSI 推出的一样", "归属域：域和 IMSI 推出的一样", "公有身份：sip（ IMSI，域和 IMSI 推出的一样）"}},
		{qmi.ISIM{IMPI: "+8613800001001@gd.chinamobile.com", IMPUs: []string{"tel:+8613800001001", "sip:8613900002002;x=1@other.net", "sip:bob@h", "?"}},
			[]string{"用户部分是本机号码", "….chinamobile.com", "归属域：空", "tel（本机号码）", "sip（一串数字", "sip（别的写法", "看不懂的一条"}},
		{qmi.ISIM{IMPI: id.IMSI + "@" + home, Domain: "SIP:" + home, IMPUs: []string{"sip:+8613800001001@" + home + ":5060;user=phone"}},
			[]string{"归属域：域和 IMSI 推出的一样", "公有身份：sip（本机号码，域和 IMSI 推出的一样）"}},
		{qmi.ISIM{IMPI: id.IMSI, Domain: home + "."}, []string{"私有身份：用户部分是 IMSI，没有域", "归属域：域和 IMSI 推出的一样"}},
		{qmi.ISIM{Skipped: 2}, []string{"公有身份：另有 2 条读不懂，略过"}},
		{qmi.ISIM{}, []string{"私有身份：空", "归属域：空", "公有身份：空"}},
	} {
		got := strings.Join(DescribeISIM(id, c.isim), "\n")
		for _, w := range c.want {
			if !strings.Contains(got, w) {
				t.Errorf("lacks %q:\n%s", w, got)
			}
		}
		for _, secret := range []string{id.IMSI, id.Number, "13900002002", "gd.", "bob", "other"} {
			if strings.Contains(got, secret) {
				t.Errorf("quotes %q:\n%s", secret, got)
			}
		}
	}
}

// Many SIMs do not tell the module their number: then nothing was compared.
func TestDescribeISIMNumberUnknown(t *testing.T) {
	got := strings.Join(DescribeISIM(modem.Identity{IMSI: "460000000001001"}, qmi.ISIM{IMPUs: []string{"sip:+8613800001001@h"}}), "\n")
	if !strings.Contains(got, "模组没报本机号码，没法比") || strings.Contains(got, "也不是模组报的号码") {
		t.Fatal(got)
	}
}

func TestScrub(t *testing.T) {
	id := modem.Identity{IMSI: "460000000001001", Number: "13800001001"}
	as, err := ims.Identity{IMSI: id.IMSI, IMEI: "866000000001001"}.WithISIM(
		"private@bj.ims.example.org", "gd.ims.example.org", []string{"sip:public@sh.ims.example.org:5060"})
	if err != nil {
		t.Fatal(err)
	}
	got := Scrub("404 at scscf1.GD.ims.example.org for private@bj.ims.example.org, public@SH.ims.example.org, realm bj.ims.example.org, 13800001001", id, as)
	for _, secret := range []string{"GD.", "bj.", "SH.", "private", id.Number} {
		if strings.Contains(got, secret) {
			t.Errorf("shows %q: %s", secret, got)
		}
	}
	// Text already masked has no hosts, only the user parts alone.
	got = Scrub(ims.Redact("404 no such user private@bj.ims.example.org or sip:public@sh.ims.example.org:5060, IMPU Public"), id, as)
	if strings.Contains(strings.ToLower(got), "private") || strings.Contains(strings.ToLower(got), "public") || !strings.Contains(got, "404 no such user") {
		t.Errorf("shows a user part: %s", got)
	}
	// The domain the IMSI gives is public, and says which network answered.
	public := ims.Identity{IMSI: id.IMSI}.Domain()
	as, err = ims.Identity{IMSI: id.IMSI, IMEI: "866000000001001"}.WithISIM("a@"+public, public, []string{"sip:b@" + public})
	if err != nil {
		t.Fatal(err)
	}
	if got := Scrub("404 at scscf1."+public, id, as); !strings.Contains(got, public) {
		t.Errorf("hides the public domain: %s", got)
	}
}

// startLogged starts the line with its log in buf.
func (b *bench) startLogged(t *testing.T, buf *syncBuffer) *line {
	t.Helper()
	hv, err := Factory(slog.New(slog.NewTextHandler(buf, nil)), High)(ctxT(t), b.env)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { hv.Close(ctxT(t), nil) })
	return hv.(*line)
}

func TestLineRegistersWithISIM(t *testing.T) {
	b := newBench(t)
	isim := b.dev.TestISIM()
	b.dev.SetISIM(isim)
	b.toHost(t)
	var buf syncBuffer
	l := b.startLogged(t, &buf)
	waitFor(t, 5*time.Second, "the registration", func() bool { return l.State().Registered })
	if r := b.hub.Core().LastRegister(b.dev.Number()); r == nil || r.To().Address.String() != isim.IMPUs[0] {
		t.Fatalf("REGISTER %v", r)
	}
	log := buf.String()
	if !strings.Contains(log, "用 SIM 卡 ISIM 里的身份登记") {
		t.Fatalf("log:\n%s", log)
	}
	for _, secret := range []string{b.dev.IMSI(), b.dev.Number(), isim.IMPI, isim.IMPUs[0]} {
		if strings.Contains(log, secret) {
			t.Fatalf("log quotes %q", secret)
		}
	}
}

// quick makes the line's waits short.
func quick(t *testing.T) {
	savedBackoff, savedPause := backoff, isimPause
	backoff, isimPause = []time.Duration{50 * time.Millisecond}, 20*time.Millisecond
	t.Cleanup(func() { backoff, isimPause = savedBackoff, savedPause })
}

// The network refuses with Retry-After, then drops the connection: a new
// one must not register before that time, nor may a new line on this SIM.
func TestLineKeepsRetryAfterAcrossConnections(t *testing.T) {
	quick(t)
	b := newBench(t)
	b.toHost(t)
	factory := Factory(slog.New(slog.DiscardHandler), High)
	hv, err := factory(ctxT(t), b.env)
	if err != nil {
		t.Fatal(err)
	}
	b.hub.Core().RejectRegisterFor(404, 797*time.Second) // there is a core once a QMI port is open
	l := hv.(*line)
	waitFor(t, 5*time.Second, "the 404", func() bool { return strings.Contains(l.State().Error, "797 秒后再试") })
	n := len(b.hub.Core().Requests(b.dev.Number()))
	if !b.dev.DetachIMS() {
		t.Fatal("no ims connection to drop")
	}
	waitFor(t, 2*time.Second, "the drop", func() bool { return strings.Contains(l.State().Error, "断了") })
	time.Sleep(500 * time.Millisecond) // several backoffs
	if got := b.hub.Core().Requests(b.dev.Number()); len(got) != n {
		t.Fatalf("registered again: %q", got)
	}

	// The AT session restarts: same factory, new line.
	b.hub.Core().RejectRegister(0)
	hv.Close(ctxT(t), nil)
	if hv, err = factory(ctxT(t), b.env); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { hv.Close(ctxT(t), nil) })
	l = hv.(*line)
	waitFor(t, 5*time.Second, "the new line to wait", func() bool { return strings.Contains(l.State().Error, "网络要求过一阵再登记") })
	time.Sleep(300 * time.Millisecond)
	if got := b.hub.Core().Requests(b.dev.Number()); len(got) != n {
		t.Fatalf("the new line registered: %q", got)
	}
}

// An ISIM unreadable at first, and a network that refuses the IMSI's
// identities: the line must come back to the ISIM by itself.
func TestLineReadsISIMAgainAfterRefusal(t *testing.T) {
	quick(t)
	b := newBench(t)
	isim := b.dev.TestISIM()
	b.dev.SetISIM(isim)
	b.dev.FailISIM(qcom.QMIErrorAccessDenied)
	b.toHost(t)
	var buf syncBuffer
	l := b.startLogged(t, &buf)
	b.hub.Core().RejectRegisterFor(404, time.Second)
	waitFor(t, 5*time.Second, "the 404", func() bool { return strings.Contains(l.State().Error, "404") })
	b.dev.FailISIM(0)
	b.hub.Core().RejectRegister(0)
	waitFor(t, 5*time.Second, "the registration", func() bool { return l.State().Registered })
	if r := b.hub.Core().LastRegister(b.dev.Number()); r == nil || r.To().Address.String() != isim.IMPUs[0] {
		t.Fatalf("REGISTER %v", r)
	}
	if log := buf.String(); !strings.Contains(log, "ISIM 用不上") || !strings.Contains(log, "用 SIM 卡 ISIM 里的身份登记") {
		t.Fatalf("log:\n%s", log)
	}
}

// A busy P-CSCF says nothing about the guess: the session goes on, and its
// UA keeps to the Retry-After.
func TestLineKeepsSessionWhenBusy(t *testing.T) {
	quick(t)
	b := newBench(t)
	b.dev.SetISIM(b.dev.TestISIM())
	b.dev.FailISIM(qcom.QMIErrorAccessDenied)
	b.toHost(t)
	var buf syncBuffer
	l := b.startLogged(t, &buf)
	b.hub.Core().RejectRegisterFor(503, time.Hour)
	waitFor(t, 5*time.Second, "the 503", func() bool { return strings.Contains(l.State().Error, "503") })
	time.Sleep(500 * time.Millisecond)
	if log := buf.String(); strings.Contains(log, "主机通话线路停了") || strings.Count(log, "ISIM 用不上") != 1 {
		t.Fatalf("log:\n%s", log)
	}
	if got := b.hub.Core().Requests(b.dev.Number()); len(got) != 1 {
		t.Fatalf("requests %q", got)
	}
}

// A card still starting up refuses the first read.
func TestReadISIMTriesAgain(t *testing.T) {
	quick(t)
	isimPause = 200 * time.Millisecond
	want := qmi.ISIM{IMPI: "a@h.example", Domain: "h.example", IMPUs: []string{"sip:a@h.example"}}
	port := qmitest.NewPort(nil)
	defer port.Close()
	port.SetCard(qmitest.Card{ISIM: &want, Refuse: qcom.QMIErrorAccessDenied})
	time.AfterFunc(100*time.Millisecond, func() { port.SetCard(qmitest.Card{ISIM: &want}) })
	if id, err := ReadISIM(ctxT(t), port); err != nil || id.IMPI != want.IMPI {
		t.Fatalf("%+v, %v", id, err)
	}
	port.SetCard(qmitest.Card{})
	isimPause = 3 * time.Second
	start := time.Now()
	if _, err := ReadISIM(ctxT(t), port); !errors.Is(err, qmi.ErrNoISIM) || time.Since(start) > isimPause {
		t.Fatalf("no ISIM after %v: %v", time.Since(start), err)
	}
}

// keepingLink is a port whose module answers no Release Client ID.
type keepingLink struct{ *qmitest.Port }

func (l keepingLink) WriteControl(b []byte) error {
	if len(b) > 9 && b[4] == 0 && b[8] == 0x23 {
		return nil
	}
	return l.Port.WriteControl(b)
}

// Each further try would cost such a module another client id. It takes
// wwan-go's 5 s to give up on the release.
func TestReadISIMStopsWhenClientKept(t *testing.T) {
	quick(t)
	port := qmitest.NewPort(nil)
	defer port.Close()
	port.SetCard(qmitest.Card{ISIM: &qmi.ISIM{}, Refuse: qcom.QMIErrorAccessDenied})
	id, err := ReadISIM(context.Background(), keepingLink{port})
	if err == nil || id.Unreleased == nil || port.OpenClients() != 1 {
		t.Fatalf("%v, unreleased %v, %d clients", err, id.Unreleased, port.OpenClients())
	}

	// Nor does a line read it again and again, session after session.
	l := &line{link: keepingLink{port}, log: quiet, kept: maxKept - 1}
	for range 2 {
		as, guess := l.registerAs(context.Background(), modem.Identity{IMSI: "460000000001001"})
		if as.IMSI == "" || as.FromISIM() || guess || port.OpenClients() != 2 {
			t.Fatalf("%+v, guess %v, %d clients", as, guess, port.OpenClients())
		}
	}
}

// The network quotes an ISIM's identities in its reason: nothing the line
// logs, reports or notes may show them.
func TestLineHidesQuotedISIM(t *testing.T) {
	b := newBench(t)
	b.dev.SetISIM(qmi.ISIM{IMPI: "zhangsan198001@bj.ims.example.org", Domain: "bj.ims.example.org", IMPUs: []string{"sip:lisi.home@bj.ims.example.org"}})
	b.toHost(t)
	var buf syncBuffer
	l := b.startLogged(t, &buf)
	b.hub.Core().RejectSaying("no such user zhangsan198001 or lisi.home in bj.ims.example.org")
	b.hub.Core().RejectRegister(404)
	waitFor(t, 5*time.Second, "the 404", func() bool { return strings.Contains(l.State().Error, "404 no such user") })
	waitFor(t, time.Second, "the log", func() bool { return strings.Contains(buf.String(), "IMS 登记失败") })
	b.mu.Lock()
	notes := strings.Join(b.notes, "\n")
	b.mu.Unlock()
	for where, text := range map[string]string{"log": buf.String(), "state": l.State().Error, "notes": notes} {
		if strings.Contains(text, "zhangsan") || strings.Contains(text, "lisi") || strings.Contains(text, "bj.") {
			t.Errorf("%s shows them:\n%s", where, text)
		}
	}
}

// With an ISIM it cannot read the line still tries, with the IMSI's
// identities, and does not take them for the SIM's answer.
func TestLineISIMUnreadable(t *testing.T) {
	b := newBench(t)
	derived := ims.Identity{IMSI: b.dev.IMSI(), IMEI: b.dev.IMEI()}
	b.dev.SetISIM(qmi.ISIM{IMPI: derived.IMPI(), Domain: derived.Domain(), IMPUs: []string{derived.IMPU()}})
	b.dev.FailISIM(qcom.QMIErrorAccessDenied)
	b.toHost(t)
	var buf syncBuffer
	l := b.startLogged(t, &buf)
	waitFor(t, 5*time.Second, "the registration", func() bool { return l.State().Registered })
	if !strings.Contains(buf.String(), "ISIM 用不上") {
		t.Fatalf("log:\n%s", buf.String())
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.as.IMSI != "" {
		t.Fatal("the guess was kept")
	}
}
