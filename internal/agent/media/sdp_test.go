package media

import (
	"errors"
	"net/netip"
	"slices"
	"strings"
	"testing"
)

const offerText = `v=0
o=- ID VER IN IP6 fd8a:2::1
s=-
c=IN IP6 fd8a:2::1
b=AS:49
t=0 0
m=audio 40000 RTP/AVP 104 102 105 100
b=AS:49
a=rtpmap:104 AMR-WB/16000/1
a=fmtp:104 mode-change-capability=2;max-red=0
a=rtpmap:102 AMR/8000/1
a=fmtp:102 mode-change-capability=2;max-red=0
a=rtpmap:105 telephone-event/16000
a=fmtp:105 0-15
a=rtpmap:100 telephone-event/8000
a=fmtp:100 0-15
a=ptime:20
a=maxptime:240
a=curr:qos local sendrecv
a=curr:qos remote none
a=des:qos mandatory local sendrecv
a=des:qos optional remote sendrecv
a=sendrecv
`

func lines(s string) []string {
	return strings.Split(strings.TrimRight(strings.ReplaceAll(s, "\r\n", "\n"), "\n"), "\n")
}

func TestOfferText(t *testing.T) {
	addr := netip.MustParseAddr("fd8a:2::1")
	for _, precond := range []bool{true, false} {
		got := lines(string(Offer(addr, 40000, precond, false).Bytes()))
		var want []string
		for _, l := range lines(offerText) {
			if !precond && (strings.HasPrefix(l, "a=curr:") || strings.HasPrefix(l, "a=des:")) {
				continue
			}
			want = append(want, l)
		}
		if len(got) != len(want) {
			t.Fatalf("precond %v: %d lines, want %d:\n%s", precond, len(got), len(want), strings.Join(got, "\n"))
		}
		for i := range want {
			if i == 1 {
				if !strings.HasPrefix(got[i], "o=- ") || !strings.HasSuffix(got[i], " IN IP6 fd8a:2::1") {
					t.Fatalf("line %d: %q", i, got[i])
				}
				continue
			}
			if got[i] != want[i] {
				t.Fatalf("precond %v line %d: %q, want %q", precond, i, got[i], want[i])
			}
		}
	}
}

func TestParseOwnOffer(t *testing.T) {
	o := Offer(netip.MustParseAddr("fd8a:2::1"), 40002, true, false)
	p, err := ParseSDP(o.Bytes(), false)
	if err != nil {
		t.Fatal(err)
	}
	if p.Addr != o.Addr || p.Port != 40002 || p.ID != o.ID || p.Version != 1 {
		t.Fatalf("%+v", p)
	}
	for i := range o.Formats {
		o.Formats[i].MaxRate = 49 // b=AS
	}
	if !slices.Equal(p.Formats, o.Formats) {
		t.Fatalf("formats %+v", p.Formats)
	}
	if !p.Precondition || p.LocalQoS != "sendrecv" || p.RemoteQoS != "none" || p.LocalStrength != "mandatory" || p.RemoteStrength != "optional" {
		t.Fatalf("qos %+v", p)
	}
}

const networkOffer = "v=0\r\no=- 1 1 IN IP6 fd8a:1::1\r\ns=-\r\nc=IN IP6 fd8a:1::1\r\nt=0 0\r\n" +
	"m=audio 50000 RTP/AVP 97 98 101 0\r\n" +
	"a=rtpmap:97 AMR/8000/1\r\na=fmtp:97 mode-set=7\r\n" +
	"a=rtpmap:98 AMR-WB/16000/1\r\na=fmtp:98 octet-align=1;mode-change-capability=2\r\n" +
	"a=rtpmap:101 telephone-event/16000\r\na=rtpmap:0 PCMU/8000\r\n" +
	"a=curr:qos local none\r\na=curr:qos remote none\r\na=des:qos mandatory local sendrecv\r\na=des:qos mandatory remote sendrecv\r\n"

// An answer goes in a 183, where every byte counts.
func TestAnswerText(t *testing.T) {
	offer := Offer(netip.MustParseAddr("fd8a:2::2"), 50000, true, false)
	a, _, err := Answer(offer, netip.MustParseAddr("fd8a:2::1"), 40000)
	if err != nil {
		t.Fatal(err)
	}
	got := lines(string(a.Bytes()))
	want := lines(`v=0
o=
s=-
c=IN IP6 fd8a:2::1
t=0 0
m=audio 40000 RTP/AVP 104 105
b=AS:49
a=rtpmap:104 AMR-WB/16000
a=fmtp:104 mode-change-capability=2;max-red=0
a=rtpmap:105 telephone-event/16000
a=fmtp:105 0-15
a=ptime:20
a=maxptime:240
a=curr:qos local sendrecv
a=curr:qos remote sendrecv
a=des:qos mandatory local sendrecv
a=des:qos mandatory remote sendrecv
a=sendrecv
`)
	want[1] = got[1] // o=
	if !slices.Equal(got, want) {
		t.Fatalf("%s", strings.Join(got, "\n"))
	}
	p, err := ParseSDP(a.Bytes(), false)
	if err != nil || len(p.Formats) != 1 || !p.Formats[0].Wideband || p.Formats[0].PT != 104 || p.Formats[0].DTMFPT != 105 {
		t.Fatalf("read back %+v, %v", p, err)
	}
}

// The bandwidth of the stream goes before that of the session.
func TestParseBandwidth(t *testing.T) {
	const session, media = "v=0\r\no=- 1 1 IN IP6 ::1\r\ns=-\r\nc=IN IP6 ::1\r\n", "m=audio 4000 RTP/AVP 97\r\n"
	const rest = "a=rtpmap:97 AMR-WB/16000\r\n"
	for text, want := range map[string]int{
		session + "t=0 0\r\n" + media + rest:                                          0,
		session + "b=AS:41\r\nt=0 0\r\n" + media + rest:                               41,
		session + "t=0 0\r\n" + media + "b=AS:49\r\nb=RS:612\r\nb=RR:1837\r\n" + rest: 49,
		session + "b=AS:90\r\nt=0 0\r\n" + media + "b=AS:38\r\n" + rest:               38,
	} {
		p, err := ParseSDP([]byte(text), false)
		if err != nil {
			t.Fatal(err)
		}
		if got := p.Formats[0].MaxRate; got != want {
			t.Errorf("%d kbit/s, want %d, of %q", got, want, text)
		}
	}
}

func TestAnswerPicks(t *testing.T) {
	offer, err := ParseSDP([]byte(networkOffer), false)
	if err != nil {
		t.Fatal(err)
	}
	ans, f, err := Answer(offer, netip.MustParseAddr("fd8a:2::1"), 40004)
	if err != nil {
		t.Fatal(err)
	}
	if want := (Format{Wideband: true, PT: 98, OctetAligned: true, DTMFPT: 101}); f != want {
		t.Fatalf("picked %+v", f)
	}
	text := string(ans.Bytes())
	for _, l := range []string{
		"m=audio 40004 RTP/AVP 98 101", "a=fmtp:98 mode-change-capability=2;max-red=0;octet-align=1",
		"a=rtpmap:101 telephone-event/16000", "a=curr:qos local sendrecv", "a=curr:qos remote none",
		"a=des:qos mandatory local sendrecv", "a=des:qos mandatory remote sendrecv",
	} {
		if !strings.Contains(text, l+"\r\n") {
			t.Fatalf("answer lacks %q:\n%s", l, text)
		}
	}

	nb, err := ParseSDP([]byte(strings.Replace(networkOffer, "98 101 0", "101 0", 1)), false)
	if err != nil {
		t.Fatal(err)
	}
	if _, f, err := Answer(nb, netip.MustParseAddr("fd8a:2::1"), 40004); err != nil || f.Wideband || f.PT != 97 || f.DTMFPT != 0 {
		t.Fatalf("AMR only: %+v %v", f, err)
	}

	pcmu, err := ParseSDP([]byte("v=0\r\no=- 1 1 IN IP4 10.0.0.1\r\ns=-\r\nc=IN IP4 10.0.0.1\r\nt=0 0\r\nm=audio 4000 RTP/AVP 0\r\na=rtpmap:0 PCMU/8000\r\n"), false)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := Answer(pcmu, netip.MustParseAddr("fd8a:2::1"), 40004); !errors.Is(err, ErrNoCommonCodec) {
		t.Fatalf("PCMU only: %v", err)
	}
}

func TestParseRejects(t *testing.T) {
	for _, s := range []string{"", "garbage", "v=0\r\no=- 1 1 IN IP6 ::1\r\ns=-\r\nt=0 0\r\nm=video 4000 RTP/AVP 96\r\n"} {
		if _, err := ParseSDP([]byte(s), false); err == nil {
			t.Fatalf("%q parsed", s)
		}
	}
}

// The answer asks to be told when the caller's resources are up only while
// they are not and preconditions are in use (RFC 3312 6, TS 24.229 6.1.3).
func TestAnswerAsksForConfirmation(t *testing.T) {
	const conf = "a=conf:qos remote sendrecv\r\n"
	for _, c := range []struct {
		from, to    string // changed in the offer
		ready, asks bool
	}{
		{"", "", false, true},
		{"curr:qos local none", "curr:qos local send", false, true},
		{"curr:qos local none", "curr:qos local sendrecv", true, false},
		{"des:qos mandatory local", "des:qos optional local", true, false},
	} {
		offer, err := ParseSDP([]byte(strings.Replace(networkOffer, c.from, c.to, 1)), false)
		if err != nil {
			t.Fatal(err)
		}
		if offer.Ready() != c.ready || offer.Confirm {
			t.Errorf("%q: ready %v, confirm %v", c.to, offer.Ready(), offer.Confirm)
		}
		ans, _, err := Answer(offer, netip.MustParseAddr("fd8a:2::1"), 40004)
		if err != nil {
			t.Fatal(err)
		}
		if got := strings.Contains(string(ans.Bytes()), conf); got != c.asks {
			t.Errorf("%q: asks %v:\n%s", c.to, got, ans.Bytes())
		}
		back, err := ParseSDP(ans.Bytes(), false)
		if err != nil || back.Confirm != c.asks || !back.Ready() {
			t.Errorf("%q: read back %+v, %v", c.to, back, err)
		}
	}
	offer, _ := ParseSDP([]byte(networkOffer), false)
	offer.Precondition = false // the INVITE has no tag for them
	ans, _, _ := Answer(offer, netip.MustParseAddr("fd8a:2::1"), 40004)
	if text := string(ans.Bytes()); !offer.Ready() || strings.Contains(text, "qos") {
		t.Errorf("without preconditions:\n%s", text)
	}
}

// Every stream of the offer gets its line in the answer, in order: the audio
// we take, the others refused (RFC 3264 6).
func TestAnswerRefusesOtherStreams(t *testing.T) {
	video := "m=video 50002 RTP/AVPF 113 114\r\na=rtpmap:113 H264/90000\r\n"
	text := strings.Replace(networkOffer, "m=audio", video+"m=audio", 1) + "m=message 9 TCP/MSRP *\r\nm=audio 50004 RTP/AVP 98\r\n"
	offer, err := ParseSDP([]byte(text), false)
	if err != nil {
		t.Fatal(err)
	}
	ans, f, err := Answer(offer, netip.MustParseAddr("fd8a:2::1"), 40004)
	if err != nil || f.PT != 98 || offer.Port != 50000 {
		t.Fatalf("%+v %+v %v", offer, f, err)
	}
	var got []string
	for _, l := range lines(string(ans.Bytes())) {
		if strings.HasPrefix(l, "m=") {
			got = append(got, l)
		}
	}
	want := []string{"m=video 0 RTP/AVPF 113 114", "m=audio 40004 RTP/AVP 98 101", "m=message 0 TCP/MSRP *", "m=audio 0 RTP/AVP 98"}
	if !slices.Equal(got, want) || ans.Lines() != 4 {
		t.Errorf("answered %q", got)
	}
	if back, err := ParseSDP(ans.Bytes(), false); err != nil || back.Port != 40004 || back.Lines() != 4 {
		t.Errorf("read back %+v, %v", back, err)
	}
}

func TestAnswerDirection(t *testing.T) {
	text := string(Offer(netip.MustParseAddr("fd8a:1::1"), 50000, false, false).Bytes())
	for _, c := range []struct {
		session, stream, answer string
		mute                    bool
	}{
		{"", "sendrecv", "sendrecv", false},
		{"", "sendonly", "recvonly", true},
		{"", "recvonly", "sendonly", false},
		{"", "inactive", "inactive", true},
		{"inactive", "", "inactive", true},
		{"inactive", "sendrecv", "sendrecv", false},
		{"", "", "sendrecv", false},
	} {
		offered := strings.Replace(text, "a=sendrecv\r\n", "", 1)
		if c.stream != "" {
			offered += "a=" + c.stream + "\r\n"
		}
		if c.session != "" {
			offered = strings.Replace(offered, "m=audio", "a="+c.session+"\r\nm=audio", 1)
		}
		offer, err := ParseSDP([]byte(offered), false)
		if err != nil {
			t.Fatal(err)
		}
		ans, f, err := Answer(offer, netip.MustParseAddr("fd8a:2::1"), 40004)
		if err != nil {
			t.Fatal(err)
		}
		got := lines(string(ans.Bytes()))
		if last := got[len(got)-1]; last != "a="+c.answer || f.Mute != c.mute || ans.Formats[0].Mute {
			t.Errorf("offered %q %q: %s, mute %v", c.session, c.stream, last, f.Mute)
		}
	}
}

func TestModeSet(t *testing.T) {
	for _, c := range []struct {
		wide bool
		fmtp string
		set  string
		mode int
	}{
		{true, "octet-align=1", "", 2},
		{true, "mode-set=0,1,2;max-red=0", "0,1,2", 2},
		{true, "mode-set=0, 1", "0,1", 1},
		{true, "mode-set=8", "8", 8},
		{true, "mode-set=odd", "odd", 2},
		{false, "mode-set=0,2,4,7", "0,2,4,7", 7},
		{false, "mode-set=0,2,5", "0,2,5", 5},
	} {
		name, pt := "AMR/8000", "97"
		if c.wide {
			name = "AMR-WB/16000"
		}
		offer, err := ParseSDP([]byte("v=0\r\no=- 1 1 IN IP6 ::1\r\ns=-\r\nc=IN IP6 ::1\r\nt=0 0\r\nm=audio 4000 RTP/AVP 97\r\na=rtpmap:"+pt+" "+name+"\r\na=fmtp:97 "+c.fmtp+"\r\n"), false)
		if err != nil {
			t.Fatal(err)
		}
		ans, f, err := Answer(offer, netip.MustParseAddr("fd8a:2::1"), 40004)
		if err != nil || f.ModeSet != c.set || f.mode() != c.mode {
			t.Errorf("%q: %+v, mode %d, %v", c.fmtp, f, f.mode(), err)
		}
		if got := strings.Contains(string(ans.Bytes()), ";mode-set="+c.set+"\r\n"); got != (c.set != "") {
			t.Errorf("%q answered\n%s", c.fmtp, ans.Bytes())
		}
	}
}
