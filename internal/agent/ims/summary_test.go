package ims

import (
	"errors"
	"log/slog"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/emiago/sipgo/sip"
)

// traces collects a UA's Trace lines.
type traces struct {
	mu    sync.Mutex
	lines []string
}

func (tr *traces) add(line string) {
	tr.mu.Lock()
	tr.lines = append(tr.lines, line)
	tr.mu.Unlock()
}

func (tr *traces) all() []string {
	tr.mu.Lock()
	defer tr.mu.Unlock()
	return append([]string(nil), tr.lines...)
}

func (tr *traces) has(prefix string) bool {
	for _, l := range tr.all() {
		if strings.HasPrefix(l, prefix) || (prefix[0] != 0xe2 && strings.Contains(l, prefix)) {
			return true
		}
	}
	return false
}

const testPANI = "3GPP-E-UTRAN-FDD; utran-cell-id-3gpp=460000ABC00012F4"

func tracedSetup(t *testing.T, tr *traces) *env {
	return setup(t, options{config: func(c *Config) {
		c.Trace = tr.add
		c.AccessInfo = func() string { return testPANI }
	}})
}

var nonceParam = regexp.MustCompile(`nonce="([^"]+)"`)

func TestSummaryHasNoIdentity(t *testing.T) {
	var tr traces
	e := tracedSetup(t, &tr)
	waitFor(t, 3*time.Second, "registration", func() bool { return e.ua.State().Registered })
	waitFor(t, 3*time.Second, "the NOTIFY", func() bool { return tr.has("← NOTIFY") })
	for _, want := range []string{"→ REGISTER", "← 401", "hmac-", "← 200", "→ SUBSCRIBE", "Authorization 空", "Authorization 有应答", "nonce 有", "P-Associated-URI", "registration 2 条"} {
		if !tr.has(want) {
			t.Errorf("no %q in\n%s", want, strings.Join(tr.all(), "\n"))
		}
	}
	last := e.core.LastRegister(testNumber)
	if last == nil {
		t.Fatal("no REGISTER at the core")
	}
	m := nonceParam.FindStringSubmatch(last.GetHeader("Authorization").Value())
	if m == nil {
		t.Fatal("no nonce in the last REGISTER")
	}
	if got := last.GetHeader("P-Access-Network-Info"); got == nil || got.Value() != testPANI {
		t.Fatalf("P-Access-Network-Info %v", got)
	}
	secrets := []string{testIMSI, testIMEI, testNumber, "138000010", "fd8a:", "ABC00012F4", "00012F4", m[1]}
	for _, line := range tr.all() {
		for _, s := range secrets {
			if strings.Contains(line, s) {
				t.Errorf("trace shows %q: %s", s, line)
			}
		}
	}
}

func TestSummaryOfRejection(t *testing.T) {
	var tr traces
	e := tracedSetup(t, &tr)
	waitFor(t, 3*time.Second, "the subscription", e.subscribed) // or it is what gets the 403
	e.core.RejectRegister(403)
	e.core.Deregister(testNumber)
	waitFor(t, 3*time.Second, "the 403", func() bool { return tr.has("← 403") })
	if !tr.has("rejected for test") {
		t.Fatalf("no Warning in\n%s", strings.Join(tr.all(), "\n"))
	}
}

// A refusal says which other headers came with it and that it has a body,
// and shows neither.
func TestSummaryOfOtherHeaders(t *testing.T) {
	resp := sip.NewResponse(404, "Not Found")
	resp.AppendHeader(sip.NewHeader("Warning", `399 scscf.example "Server Internal Error"`))
	resp.AppendHeader(sip.NewHeader("P-Charging-Vector", "icid-value=460000000001001"))
	resp.AppendHeader(sip.NewHeader("Server", "secret/1"))
	resp.SetBody([]byte("tel:+8613800001001"))
	got := summarize(resp, mask)
	for _, want := range []string{"404 Not Found", `Warning 399 scscf.… "Server Internal Error"`, "另有头 P-Charging-Vector/Server", "正文 18 字节"} {
		if !strings.Contains(got, want) {
			t.Errorf("summary lacks %q: %s", want, got)
		}
	}
	for _, leak := range []string{"460000000001001", "secret", "13800001001"} {
		if strings.Contains(got, leak) {
			t.Errorf("summary shows %q: %s", leak, got)
		}
	}
}

// The words a network adds to a refusal can name a party or the city.
// Errors, which can quote the network, are cleaned like its messages.
func TestErrsMasked(t *testing.T) {
	var logs lockedBuffer
	log := slog.New(maskedErrs{slog.NewTextHandler(&logs, nil), mask})
	log.Warn("x", "err", errors.New("IMS 登记被拒：403 Forbidden 139 0000 0002"), "reason", "gw.city.example.com down", "method", "UPDATE")
	if got := logs.String(); !strings.Contains(got, `err="IMS 登记被拒：403 Forbidden …" reason="… down" method=UPDATE`) {
		t.Error(got)
	}
}

func TestFreeText(t *testing.T) {
	for text, want := range map[string]string{
		`399 pcscf01.city.example.com:5060 "caller 139 0000 0002 at x", 399 h "ok"`: `399 pcscf01.… "caller … at x", 399 h "ok"`,
		`399 2409-8000-12--1.ims.example "a"`:                                       `399 … "a"`,
		`SIP;cause=486;text="+86 139-0000-0002 busy"`:                               `SIP;cause=486;text="… busy"`,
		`Q.850;cause=16;text="Terminated"`:                                          `Q.850;cause=16;text="Terminated"`,
		`X.int;reasoncode=0x00000603;add-info=0605.0001.0001`:                       `X.int;reasoncode=0x00000603;add-info=0605.0001.0001`,
		`X.int;add-info=139.0000.0002;text="139 0000 0002"`:                         `X.int;add-info=…;text="…"`,
		`SIP;cause=503;text="No route to sbc01.city.example.com"`:                   `SIP;cause=503;text="No route to …"`,
		`399 city_sbc01.example.com "x"`:                                            `399 … "x"`,
		"Precondition Failure":                                                      "Precondition Failure",
	} {
		if got := freeText(text, mask); got != want {
			t.Errorf("%s\ngot  %s\nwant %s", text, got, want)
		}
	}
	res := sip.NewResponse(480, "No answer from 0531-8000000")
	res.AppendHeader(sip.NewHeader("Reason", `SIP;cause=480;text="139 0000 0002"`))
	if got := summarize(res, mask); got != `480 No answer from …；Reason SIP;cause=480;text="…"` {
		t.Error(got)
	}
	req := sip.NewRequest(sip.INVITE, sip.Uri{Scheme: "sip", Host: "h"})
	req.AppendHeader(sip.NewHeader("k", "100rel, precondition"))
	if got := summarize(req, mask); !strings.Contains(got, "Supported 100rel, precondition") || strings.Contains(got, "另有头") {
		t.Error(got)
	}
}

func TestSummaryMasks(t *testing.T) {
	req := sip.NewRequest(sip.REGISTER, sip.Uri{Scheme: "sip", Host: "ims.mnc000.mcc460.3gppnetwork.org"})
	req.AppendHeader(sip.NewHeader("Contact", `<sip:460000000001001@[fd8a:2::1]:5060>;expires=600000;+sip.instance="<urn:gsma:imei:86600000-000100-1>"`))
	req.AppendHeader(sip.NewHeader("Security-Client", `ipsec-3gpp;alg=hmac-sha-1-96;ealg=null;spi-c=12345678;spi-s=87654321;port-c=31000;port-s=31001`))
	req.AppendHeader(sip.NewHeader("Authorization", `Digest username="460000000001001@ims.mnc000.mcc460.3gppnetwork.org",realm="ims",nonce="AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA",uri="sip:ims",response="0123456789abcdef",algorithm=AKAv1-MD5,auts="QUJD"`))
	req.AppendHeader(sip.NewHeader("Warning", `399 10.1.2.3 "user tel:+8613800001001 at fd8a:1::1 via ::ffff:10.21.32.43"`))
	req.AppendHeader(sip.NewHeader("Warning", `399 h "no sip:+8613800001001@gd.ims.example.org;user=phone, nor bob@gd.ims.example.org"`))
	req.AppendHeader(sip.NewHeader("P-Access-Network-Info", testPANI))
	got := summarize(req, mask)
	for _, want := range []string{"REGISTER", "Contact expires 600000", "alg=hmac-sha-1-96 ealg=null", "Authorization 带 auts", "Warning 399 … \"user tel:… at … via …\"", "no sip:…@…;user=phone, nor bob@…"} {
		if !strings.Contains(got, want) {
			t.Errorf("summary lacks %q: %s", want, got)
		}
	}
	for _, leak := range []string{"460000000001001", "fd8a", "12345678", "31000", "AAAAAAAA", "0123456789abcdef", "13800001001", "10.1.2.3", ".21.32.43", "ABC00012F4", "imei", "gd.ims"} {
		if strings.Contains(got, leak) {
			t.Errorf("summary shows %q: %s", leak, got)
		}
	}
}
