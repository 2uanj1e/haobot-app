package modem

import (
	"bufio"
	"bytes"
	"context"
	"encoding/hex"
	"fmt"
	"io"
	"net/netip"
	"strings"
	"testing"

	"github.com/f0rmatting/haobot/internal/agent/aka"
)

// dotted prints an address the way EC20 does in AT+CGCONTRDP.
func dotted(a string) string {
	b := netip.MustParseAddr(a).As16()
	parts := make([]string, 16)
	for i, x := range b {
		parts[i] = fmt.Sprint(x)
	}
	return strings.Join(parts, ".")
}

func TestPCSCFDottedIPv6(t *testing.T) {
	line := fmt.Sprintf("+CGCONTRDP: 5,6,ims,%s, %s, %s, %s,%s,%s",
		dotted("2001:db8::5"), dotted("2001:db8::1"), dotted("2001:db8::53"), dotted("2001:db8::54"),
		dotted("2001:db8::a"), dotted("2001:db8::b"))
	m := scriptedModem(t, func(cmd string, r *bufio.Reader, w io.Writer) {
		if cmd == "AT+CGCONTRDP=5" {
			io.WriteString(w, "\r\n"+line+"\r\n\r\nOK\r\n")
			return
		}
		io.WriteString(w, "\r\nOK\r\n")
	})
	got, err := m.PCSCF(context.Background(), 5)
	if err != nil {
		t.Fatal(err)
	}
	want := []netip.Addr{netip.MustParseAddr("2001:db8::a"), netip.MustParseAddr("2001:db8::b")}
	if len(got) != 2 || got[0] != want[0] || got[1] != want[1] {
		t.Fatalf("PCSCF = %v", got)
	}
}

func TestPCSCFIPv4AndMissing(t *testing.T) {
	got, err := parsePCSCF([]string{`+CGCONTRDP: 1,5,"ims",10.0.0.2.255.255.255.0,10.0.0.1,8.8.8.8,,192.0.2.9,`})
	if err != nil || len(got) != 1 || got[0] != netip.MustParseAddr("192.0.2.9") {
		t.Fatalf("IPv4 = %v, %v", got, err)
	}
	_, err = parsePCSCF([]string{"+CGCONTRDP: 5,6,ims,1.2.3.4"})
	if err == nil || !strings.Contains(err.Error(), "P-CSCF") {
		t.Fatalf("missing: err = %v", err)
	}
}

func TestAuthenticateUSIMGetResponse(t *testing.T) {
	res, ck, ik := bytes.Repeat([]byte{1}, 8), bytes.Repeat([]byte{2}, 16), bytes.Repeat([]byte{3}, 16)
	body := append([]byte{0xDB, 8}, res...)
	body = append(append(body, 16), ck...)
	body = append(append(body, 16), ik...)
	reply := strings.ToUpper(hex.EncodeToString(body)) + "9000"
	var sent []string
	m := scriptedModem(t, func(cmd string, r *bufio.Reader, w io.Writer) {
		sent = append(sent, cmd)
		switch {
		case strings.HasPrefix(cmd, `AT+CSIM=80,"0088`):
			io.WriteString(w, "\r\n+CSIM: 4,\"6129\"\r\n\r\nOK\r\n")
		case cmd == `AT+CSIM=10,"00C0000029"`:
			fmt.Fprintf(w, "\r\n+CSIM: %d,\"%s\"\r\n\r\nOK\r\n", len(reply), reply)
		default:
			io.WriteString(w, "\r\nERROR\r\n")
		}
	})
	got, err := m.AuthenticateUSIM(context.Background(), [16]byte{}, [16]byte{})
	if err != nil {
		t.Fatalf("err = %v (sent %q)", err, sent)
	}
	if !bytes.Equal(got.RES, res) || !bytes.Equal(got.CK, ck) || !bytes.Equal(got.IK, ik) {
		t.Fatalf("result = %+v", got)
	}
}

// cardScript is a module whose card answers the AUTHENTICATEs and the
// SELECTs with these status words in turn, the last one for good. sent
// lists what came: A or S.
func cardScript(t *testing.T, sent *string, auth, sel []string) *Modem {
	next := func(list *[]string) string {
		v := (*list)[0]
		if len(*list) > 1 {
			*list = (*list)[1:]
		}
		return v
	}
	return scriptedModem(t, func(cmd string, r *bufio.Reader, w io.Writer) {
		reply := ""
		switch {
		case strings.HasPrefix(cmd, `AT+CSIM=80,"0088008122`):
			*sent += "A"
			reply = next(&auth)
		case cmd == `AT+CSIM=14,"00A4000C027FFF"`:
			*sent += "S"
			if reply = next(&sel); reply == "" {
				io.WriteString(w, "\r\n+CME ERROR: 3\r\n")
				return
			}
		default:
			io.WriteString(w, "\r\nERROR\r\n")
			return
		}
		fmt.Fprintf(w, "\r\n+CSIM: %d,\"%s\"\r\n\r\nOK\r\n", len(reply), reply)
	})
}

// A card on which something else is selected refuses the challenge unseen:
// the USIM is selected and the challenge sent again.
func TestAuthenticateSelectsUSIM(t *testing.T) {
	good := "DB04" + strings.Repeat("01", 4) + "10" + strings.Repeat("02", 16) + "10" + strings.Repeat("03", 16)
	for name, c := range map[string]struct {
		auth, sel []string
		sent      string
		first     uint16
		err       string // part of the error, or ""
	}{
		"selected":        {[]string{good + "9000"}, nil, "A", 0, ""},
		"toolkit waiting": {[]string{good + "9110"}, nil, "A", 0, ""},
		"elsewhere":       {[]string{"6985", good + "9000"}, []string{"9000"}, "ASA", 0x6985, ""},
		"other words":     {[]string{"6D00", "6A86", good + "9000"}, []string{"9110", "9000"}, "ASASA", 0x6D00, ""},
		"moved for good":  {[]string{"6985"}, []string{"9000"}, "ASASA", 0x6985, "状态字 6985"},
		"no USIM":         {[]string{"6985"}, []string{"6A82"}, "AS", 0x6985, "选不中 USIM（状态字 6A82）"},
		"SELECT refused":  {[]string{"6985"}, []string{""}, "AS", 0x6985, "状态字 6985），选 USIM 时出错：模组不接受 SIM 卡指令"},
		"wrong MAC":       {[]string{"9862"}, nil, "A", 0, aka.ErrMACFailure.Error()},
		"card trouble":    {[]string{"6F00"}, nil, "A", 0, "状态字 6F00"},
	} {
		t.Run(name, func(t *testing.T) {
			var sent string
			m := cardScript(t, &sent, c.auth, c.sel)
			res, first, err := m.authenticate(context.Background(), [16]byte{1}, [16]byte{2})
			if sent != c.sent || first != c.first {
				t.Errorf("sent %s, first %04X; want %s, %04X", sent, first, c.sent, c.first)
			}
			if c.err == "" && (err != nil || len(res.RES) != 4) || c.err != "" && (err == nil || !strings.Contains(err.Error(), c.err)) {
				t.Errorf("result %d bytes, err %v, want %q", len(res.RES), err, c.err)
			}
		})
	}
}

func TestTryUSIM(t *testing.T) {
	var sent string
	if first, err := cardScript(t, &sent, []string{"6985", "9862"}, []string{"9000"}).TryUSIM(context.Background()); err != nil || first != 0x6985 {
		t.Errorf("a USIM that works: %04X, %v", first, err)
	}
	if _, err := cardScript(t, &sent, []string{"6982"}, []string{"9000"}).TryUSIM(context.Background()); err == nil || !strings.Contains(err.Error(), "6982") {
		t.Errorf("a locked one: %v", err)
	}
	if _, err := cardScript(t, &sent, []string{"DC0E" + strings.Repeat("00", 14) + "9000"}, nil).TryUSIM(context.Background()); err == nil {
		t.Error("a made-up challenge was accepted")
	}
}

func TestIMSModeParse(t *testing.T) {
	m := scriptedModem(t, func(cmd string, r *bufio.Reader, w io.Writer) {
		io.WriteString(w, "\r\n+QCFG: \"ims\",0,1\r\n\r\nOK\r\n")
	})
	mode, ready, err := m.IMSMode(context.Background())
	if err != nil || mode != IMSByMBN || !ready {
		t.Fatalf("IMSMode = %d, %v, %v", mode, ready, err)
	}
}

func TestContexts(t *testing.T) {
	m := scriptedModem(t, func(cmd string, r *bufio.Reader, w io.Writer) {
		io.WriteString(w, "\r\n+CGCONTRDP: 1,5,\"cmnet\",10.0.0.2.255.255.255.0,10.0.0.1,8.8.8.8,,,\r\n"+
			"+CGCONTRDP: 5,6,\"ims\","+dotted("fd8a:2::1")+", , , ,"+dotted("fd8a:1::1")+","+dotted("fd8a:1::2")+"\r\n"+
			"+CGCONTRDP: \r\n\r\nOK\r\n")
	})
	got, err := m.Contexts(context.Background())
	want := []PDNContext{{CID: 1, APN: "cmnet"}, {CID: 5, APN: "ims", PCSCF: 2}}
	if err != nil || fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("Contexts = %+v, %v", got, err)
	}
}

func TestSMSCentre(t *testing.T) {
	for reply, want := range map[string]string{
		"+CSCA: \"+8613800000000\",145\r\n\r\nOK": "+8613800000000",
		"+CSCA: \"\",129\r\n\r\nOK":               "",
		"+CMS ERROR: 500":                         "error",
		"OK":                                      "error",
	} {
		m := scriptedModem(t, func(cmd string, r *bufio.Reader, w io.Writer) { io.WriteString(w, "\r\n"+reply+"\r\n") })
		got, err := m.SMSCentre(context.Background())
		if err != nil {
			got = "error"
		}
		if got != want {
			t.Errorf("%q: %q, %v, want %q", reply, got, err, want)
		}
	}
}
