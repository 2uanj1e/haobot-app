package media

import (
	"bytes"
	"errors"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/pion/rtp"

	"github.com/f0rmatting/haobot/internal/agent/pcm"
)

// The three ways EVS was offered to us on China Mobile's network, 2026-12-23.
const (
	evsNetworkSWB = "br=9.6-64;bw=swb;mode-change-capability=2;cmr=0;dtx=0;ch-aw-recv=-1;max-red=0"
	evsNetworkWB  = "br=5.9-64;bw=wb;mode-change-capability=2;cmr=0;dtx=0;ch-aw-recv=-1;max-red=0"
	evsPhone      = "br=9.6-24.4;bw=swb;max-red=0"
)

// evsOffer has EVS first or last, or nothing else.
func evsOffer(rtpmap, fmtp, others string) string {
	const wb, nb = "a=rtpmap:107 AMR-WB/16000/1\r\na=fmtp:107 mode-change-capability=2;max-red=0\r\n", "a=rtpmap:105 AMR/8000/1\r\n"
	pts := map[string]string{"first": "111 107 105 101 102", "last": "107 105 101 102 111", "after AMR": "105 111 101 102", "alone": "111 101 102"}[others]
	return "v=0\r\no=- 1 1 IN IP6 fd8a:1::1\r\ns=-\r\nc=IN IP6 fd8a:1::1\r\nt=0 0\r\nm=audio 4000 RTP/AVP " + pts + "\r\nb=AS:90\r\n" + wb + nb +
		"a=rtpmap:101 telephone-event/16000\r\na=rtpmap:102 telephone-event/8000\r\na=rtpmap:111 EVS/" + rtpmap + "\r\na=fmtp:111 " + fmtp + "\r\na=ptime:20\r\n"
}

func TestEVSAnswer(t *testing.T) {
	for _, c := range []struct {
		name, rtpmap, fmtp, others string
		evs                        bool
		want                       string // the answer's fmtp, or the codec when not EVS
		rate                       string // and b=AS
		start                      int
	}{
		{"phone", "16000/1", evsPhone, "first", true, "br=9.6-24.4;bw=swb;max-red=0", "50", 4},
		{"phone, switched off", "16000/1", evsPhone, "first", false, "AMR-WB", "49", 2},
		{"network", "16000/1", evsNetworkSWB, "last", true, "AMR-WB", "49", 2},
		{"network, narrowband phone", "16000/1", evsNetworkSWB, "after AMR", true, "AMR", "49", 7},
		{"network's parameters, first", "16000/1", evsNetworkSWB, "first", true, "br=9.6-24.4;bw=swb;cmr=0;dtx=0;ch-aw-recv=-1;max-red=0", "50", 4},
		{"wideband", "16000", evsNetworkWB, "first", true, "br=9.6-24.4;bw=wb;cmr=0;dtx=0;ch-aw-recv=-1;max-red=0", "50", 4},
		{"nothing else", "16000", evsPhone, "alone", true, "br=9.6-24.4;bw=swb;max-red=0", "50", 4},
		{"no parameters", "16000", "", "first", true, "br=9.6-24.4;bw=swb;max-red=0", "50", 4},
		{"all bands", "16000", "br=5.9-128; bw=nb-fb", "first", true, "br=9.6-24.4;bw=swb;max-red=0", "50", 4},
		{"one rate", "16000", "br=13.2;bw=swb", "first", true, "br=13.2;bw=swb;max-red=0;mode-set=0,1,2", "38", 4},
		{"low rates", "16000", "br=5.9-13.2;bw=nb-swb;mode-set=0,1,2", "first", true, "br=9.6-13.2;bw=swb;max-red=0;mode-set=0,1,2", "38", 4},
		{"high rates", "16000", "br=16.4-128;bw=swb;hf-only=1", "first", true, "br=16.4-24.4;bw=swb;hf-only=1;max-red=0", "50", 5},
		{"too low", "16000", "br=5.9-8;bw=wb", "first", true, "AMR-WB", "49", 2},
		{"too high", "16000", "br=32-128;bw=swb", "first", true, "AMR-WB", "49", 2},
		{"full band only", "16000", "br=16.4-128;bw=fb", "first", true, "AMR-WB", "49", 2},
		{"narrowband only", "16000", "br=9.6-13.2;bw=nb", "first", true, "AMR-WB", "49", 2},
		{"each way its own", "16000", "br-send=9.6-24.4;br-recv=13.2;bw=swb", "first", true, "AMR-WB", "49", 2},
		{"each way the same", "16000", evsPhone + ";br-send=9.6-24.4;br-recv=9.6-24.4;bw-recv=swb;ch-send=1;ch-recv=1", "first", true, "br=9.6-24.4;bw=swb;max-red=0", "50", 4},
		{"AMR-WB inside from the start", "16000", evsPhone + ";evs-mode-switch=1", "first", true, "br=9.6-24.4;bw=swb;evs-mode-switch=1;max-red=0", "50", evsIO + 2},
		{"some of AMR-WB inside from the start", "16000", "br=9.6-13.2;bw=swb;evs-mode-switch=1;mode-set=0,1", "first", true, "br=9.6-13.2;bw=swb;evs-mode-switch=1;max-red=0;mode-set=0,1", "38", evsIO + 1},
		{"no such start", "16000", evsPhone + ";evs-mode-switch=2", "first", true, "AMR-WB", "49", 2},
		{"AMR-WB inside needs more", "16000", "br=9.6-16.4;bw=swb", "first", true, "br=9.6-16.4;bw=swb;max-red=0", "49", 4},
		{"AMR-WB inside may need more", "16000", "br=9.6-13.2;bw=swb;mode-set=0,1,2,3,4,5,6,7,8", "first", true, "br=9.6-13.2;bw=swb;max-red=0;mode-set=0,1,2,3,4,5,6,7,8", "49", 4},
		{"not from the start", "16000", evsPhone + ";evs-mode-switch=0", "first", true, "br=9.6-24.4;bw=swb;evs-mode-switch=0;max-red=0", "50", 4},
		{"stereo", "16000/2", evsPhone, "first", true, "AMR-WB", "49", 2},
		{"not a rate", "16000", "br=NaN;bw=swb", "first", true, "AMR-WB", "49", 2},
		{"not a number", "16000", "br=9.6-24.4;bw=swb;cmr=0,x", "first", true, "AMR-WB", "49", 2},
	} {
		t.Run(c.name, func(t *testing.T) {
			offer, err := ParseSDP([]byte(evsOffer(c.rtpmap, c.fmtp, c.others)), c.evs)
			if err != nil {
				t.Fatal(err)
			}
			ans, f, err := Answer(offer, netip.MustParseAddr("fd8a:2::1"), 40004)
			if err != nil {
				t.Fatal(err)
			}
			want := []string{"b=AS:" + c.rate}
			if pt := map[string]string{"AMR-WB": "107", "AMR": "105"}[c.want]; pt != "" {
				want = append(want, "a=rtpmap:"+pt+" "+c.want+"/", "m=audio 40004 RTP/AVP "+pt+" ")
			} else {
				want = append(want, "a=rtpmap:111 EVS/16000\r\n", "a=fmtp:111 "+c.want+"\r\n", "m=audio 40004 RTP/AVP 111 101\r\n")
			}
			for _, w := range want {
				if !strings.Contains(string(ans.Bytes()), w) {
					t.Errorf("no %q in\n%s", w, ans.Bytes())
				}
			}
			if f.mode() != c.start {
				t.Errorf("starts in mode %d, want %d", f.mode(), c.start)
			}
			if want := strings.Contains(c.want, "bw=swb") && !strings.Contains(c.want, "evs-mode-switch=1"); f.SuperWideband() != want {
				t.Errorf("more than 8 kHz of sound: %v, want %v", f.SuperWideband(), want)
			}
			// What we answer has to be good for the other side too.
			back, err := ParseSDP(ans.Bytes(), true)
			if err != nil || len(back.Formats) != 1 || back.Formats[0].EVS != f.EVS || back.Formats[0].ModeSet != f.ModeSet {
				t.Errorf("read back %+v, want %+v, %v", back.Formats, f, err)
			}
		})
	}
}

// In an answer to our offer EVS is all there is: whatever its parameters, the
// call must have sound.
func TestEVSAnsweredOddly(t *testing.T) {
	for fmtp, want := range map[string]struct {
		start, top int
		unmet      bool
	}{
		"br=9.6-24.4;bw=swb;br-recv=9.6-24.4":                    {4, 6, false},
		"br=13.2;bw=swb;br-send=13.2":                            {4, 4, false},
		"br-send=9.6-24.4;br-recv=9.6;bw=swb":                    {3, 3, true},
		"br=9.6-24.4;bw=swb;ch-recv=1":                           {4, 6, false},
		"br=9.6-24.4;bw=swb;ch-recv=2":                           {4, 6, true},
		"br=9.6-24.4;bw=fb":                                      {4, 6, true},
		"br=5.9-8;bw=nb":                                         {4, 6, true},
		"br=;bw=;dtx;cmr":                                        {4, 6, true},
		"br=9.6-24.4;bw=swb;evs-mode-switch=1":                   {evsIO + 2, evsIO + 8, false},
		"br=9.6-24.4;bw=swb;evs-mode-switch=1;mode-set=0,1,2":    {evsIO + 2, evsIO + 2, false},
		"br=9.6-24.4;bw=swb;evs-mode-switch=1;mode-set=4,8":      {evsIO + 4, evsIO + 8, false},
		"br=9.6-24.4;bw=swb;evs-mode-switch=1;mode-set=nonsense": {evsIO + 2, evsIO + 2, false},
	} {
		s, err := ParseSDP([]byte(evsOffer("16000", fmtp, "alone")), true)
		if err != nil || len(s.Formats) != 1 {
			t.Fatalf("%s: %+v, %v", fmtp, s, err)
		}
		f := s.Formats[0]
		top := f.mode()
		for m := top + 1; m <= f.top(); m++ {
			if f.allows(m) {
				top = m
			}
		}
		if f.mode() != want.start || top != want.top || f.EVS.Unmet != want.unmet {
			t.Errorf("%s: from mode %#x to %#x, unmet %v; want %+v", fmtp, f.mode(), top, f.EVS.Unmet, want)
		}
		if _, _, err := Answer(s, netip.MustParseAddr("fd8a:2::1"), 40004); (err != nil) != want.unmet {
			t.Errorf("%s: offered alone: %v", fmtp, err)
		}
	}
}

// When a call that has EVS gets asked for an offer, that has our other codecs
// too, by the numbers they had in the call; with AMR-WB it is as ever.
func TestEVSRenew(t *testing.T) {
	addr := netip.MustParseAddr("fd8a:2::1")
	answer := func(others string, evs bool) *SDP {
		offer, err := ParseSDP([]byte(evsOffer("16000", evsPhone, others)), evs)
		if err != nil {
			t.Fatal(err)
		}
		a, _, err := Answer(offer, addr, 40004)
		if err != nil {
			t.Fatal(err)
		}
		return a
	}
	later := func(a, before *SDP) *SDP { a.Follow(before); return a }
	renumbered := func(before *SDP, formats ...Format) *SDP {
		a, _, err := Answer(&SDP{Formats: formats}, addr, 40004)
		if err != nil {
			t.Fatal(err)
		}
		return later(a, before)
	}
	evs := func(pt, keys uint8) Format { return Format{Wideband: true, PT: pt, DTMFPT: keys, EVS: evsFormat.EVS} }
	for _, c := range []struct {
		name string
		s    *SDP
		want []string
	}{
		{"after their offer", answer("first", true), []string{"RTP/AVP 111 107 105 101 102\r\n", "a=rtpmap:107 AMR-WB/16000\r\n", "a=rtpmap:105 AMR/8000\r\n", "b=AS:50"}},
		{"after an update with only EVS", later(answer("alone", true), answer("first", true)), []string{"RTP/AVP 111 107 105 101 102\r\n"}},
		{"after an update of our offer", later(answer("alone", true), Offer(addr, 40004, true, true)), []string{"RTP/AVP 111 104 102 101 105 100\r\n"}},
		{"EVS is all there ever was", answer("alone", true), []string{"RTP/AVP 111 101\r\n"}},
		// The far end may not give a number another meaning, but if it does, ours has one.
		{"AMR's number now for keys", renumbered(answer("first", true), evs(106, 105), Format{Wideband: true, PT: 104, DTMFPT: 105}), []string{"RTP/AVP 106 104 105\r\n"}},
		{"AMR-WB's number now for EVS", renumbered(answer("first", true), evs(107, 101)), []string{"RTP/AVP 107 105 101 102\r\n"}},
		{"our AMR's number now for keys", renumbered(Offer(addr, 40004, true, true), evs(111, 102)), []string{"RTP/AVP 111 104 102 105\r\n"}},
		{"AMR's keys now for EVS", renumbered(answer("first", true), evs(102, 101)), []string{"RTP/AVP 102 107 105 101\r\n"}},
		{"AMR-WB", answer("last", true), []string{"RTP/AVP 107 101\r\n"}},
		{"switched off", answer("first", false), []string{"RTP/AVP 107 101\r\n"}},
		{"our whole offer", Offer(addr, 40004, true, true), []string{"RTP/AVP 106 104 102 105 100\r\n"}},
	} {
		c.s.Direction = "recvonly"
		o := c.s.Renew()
		if text := string(o.Bytes()); o.Version != c.s.Version+1 || o.ID != c.s.ID || !strings.Contains(text, "a=sendrecv\r\n") || strings.Contains(text, "qos") {
			t.Errorf("%s: version %d after %d\n%s", c.name, o.Version, c.s.Version, text)
		} else {
			for _, w := range c.want {
				if !strings.Contains(text, w) {
					t.Errorf("%s: no %q in\n%s", c.name, w, text)
				}
			}
		}
		if again := o.Renew(); !slices.Equal(again.Formats, o.Formats) {
			t.Errorf("%s: a second time %+v", c.name, again.Formats)
		}
	}
}

// A frame above the rates agreed on is dropped before it can get to the
// decoder, alone or among others. The one here made it overrun its stack when
// AMR-WB's first description of silence came next.
func TestEVSDropsHighRates(t *testing.T) {
	for toc := byte(0); toc < evsSID; toc++ {
		p := append(evsFrame(toc), 0)
		for _, p := range [][]byte{evsFrame(toc)[1:], p, slices.Concat([]byte{evsSID | 0x40}, []byte{toc}, evsFrame(evsSID)[1:], evsFrame(toc)[1:], []byte{0})} {
			if toc == 0 {
				p[0] &= 0x7F
			}
			_, frames, err := evsFormat.unpack(p)
			if toc > evsTop && err == nil {
				t.Errorf("type %d: takes %x", toc, frames)
			} else if toc <= evsTop && err != nil {
				t.Errorf("type %d, %d bytes: %v", toc, len(p), err)
			}
		}
	}
}

func TestEVSOffer(t *testing.T) {
	text := string(Offer(netip.MustParseAddr("fd8a:2::1"), 40000, true, true).Bytes())
	for _, l := range []string{"m=audio 40000 RTP/AVP 106 104 102 105 100", "b=AS:50", "a=rtpmap:106 EVS/16000/1", "a=fmtp:106 br=9.6-24.4;bw=swb;max-red=0"} {
		if !strings.Contains(text, l+"\r\n") {
			t.Errorf("no %q in\n%s", l, text)
		}
	}
	if s, err := ParseSDP([]byte(text), false); err != nil || len(s.Formats) != 2 || s.Formats[0].PT != 104 {
		t.Errorf("without EVS read as %+v, %v", s, err)
	}
}

// evsFrame is a frame with speech bits that tell places apart.
func evsFrame(toc byte) []byte {
	bits := evsFrameBits(toc)
	f := make([]byte, 1+(bits+7)/8)
	f[0] = toc
	for i := range f[1:] {
		f[1+i] = byte(i*37 + 11)
	}
	if n := bits % 8; n != 0 {
		f[len(f)-1] &= 0xFF << (8 - n)
	}
	return f
}

// Every speech frame comes back from its payload, whichever way it went.
func TestEVSPayload(t *testing.T) {
	var tocs []byte
	for ft := byte(1); ft < evsSID; ft++ {
		tocs = append(tocs, ft)
	}
	for m := range byte(9) {
		tocs = append(tocs, evsIO|evsGood|m)
	}
	// A.2.1 and A.2.2 with table A.1, in bytes: Compact; with a request;
	// hf-only without one.
	compact := []int{18, 20, 24, 33, 41, 61, 80, 120, 160, 240, 320, 17, 23, 32, 36, 40, 46, 50, 58, 60}
	asking := []int{21, 22, 26, 35, 43, 63, 82, 122, 162, 242, 322, 19, 25, 34, 38, 42, 48, 52, 62, 62}
	headers := []int{19, 21, 25, 34, 42, 62, 81, 121, 161, 241, 321, 19, 25, 34, 38, 42, 48, 52, 60, 62}
	for i, toc := range tocs {
		frame := evsFrame(toc)
		for _, c := range []struct {
			e    EVS
			size int
		}{{EVS{To: 1}, compact[i]}, {EVS{To: 1, Requests: true}, asking[i]}, {EVS{To: 1, HeaderFull: true}, headers[i]}} {
			p := c.e.pack(frame)
			if len(p) != c.size {
				t.Errorf("type %#x, %+v: %d bytes, want %d", toc, c.e, len(p), c.size)
			}
			cmr, frames, err := unpackEVS(p, c.e.HeaderFull)
			if err != nil || cmr != -1 || len(frames) != 1 || !bytes.Equal(frames[0], frame) {
				t.Errorf("type %#x, %+v: read back %x, request %d, %v; want %x", toc, c.e, frames, cmr, err, frame)
			}
		}
	}
}

func TestEVSUnpack(t *testing.T) {
	speech := evsFrame(4)
	sid := evsFrame(evsSID)
	sidIO := evsFrame(evsIO | evsGood | ftSIDWB)
	low := evsFrame(0)
	low[1] &= 0x7F
	join := func(b ...[]byte) []byte { return slices.Concat(b...) }
	for _, c := range []struct {
		name   string
		p      []byte
		hf     bool
		cmr    int
		frames [][]byte // nil when it is no payload
	}{
		{"silence", sid[1:], false, -1, [][]byte{sid}},
		{"2.8 kbit/s", low[1:], false, -1, [][]byte{low}},
		{"silence of AMR-WB, as long as 2.8 kbit/s", join([]byte{0x92}, sidIO), false, evsIO + 2, [][]byte{sidIO}},
		{"asks for 13.2", join([]byte{0xB4}, speech), false, 4, [][]byte{speech}},
		{"asks for 9.6 in wideband", join([]byte{0xA3}, speech), false, 3 | evsPlain, [][]byte{speech}},
		{"asks for copies", join([]byte{0xE1}, speech), false, 4, [][]byte{speech}},
		{"asks for what there is not", join([]byte{0xBC}, speech), false, -1, [][]byte{speech}},
		{"asks for no mode of AMR-WB", join([]byte{0x99}, speech), false, -1, [][]byte{speech}},
		{"reserved request", join([]byte{0xF4}, speech), false, -1, [][]byte{speech}},
		{"two frames, and a zero to be no Compact length", join([]byte{0x44, evsSID}, speech[1:], sid[1:], []byte{0}), false, -1, [][]byte{speech, sid}},
		{"lost and nothing", []byte{0x4E, 0x0F}, false, -1, [][]byte{{14}, {15}}},
		{"nothing of AMR-WB", []byte{0xFF, 0x3F}, false, -1, [][]byte{{0x3F}}},
		{"headers only: a Compact length is no sign", join([]byte{evsSID}, sid[1:]), true, -1, [][]byte{sid}},
		{"empty", nil, false, 0, nil},
		{"only a request", []byte{0xFF}, false, 0, nil},
		{"no such type", []byte{0x0D, 1, 2}, false, 0, nil},
		{"no such type of AMR-WB", []byte{0xFF, 0x3A, 1, 2}, false, 0, nil},
		{"cut off", join([]byte{4}, speech[1:21]), false, 0, nil},
		{"a second request", join([]byte{0xFF, 0xFF}, speech, []byte{0}), false, 0, nil},
		{"more announced than there is", []byte{0x4F}, false, 0, nil},
		{"endless", bytes.Repeat([]byte{0x4F}, 200), false, 0, nil},
	} {
		cmr, frames, err := unpackEVS(c.p, c.hf)
		if c.frames == nil {
			if err == nil {
				t.Errorf("%s: read as %x", c.name, frames)
			}
			continue
		}
		if err != nil || cmr != c.cmr || !slices.EqualFunc(frames, c.frames, bytes.Equal) {
			t.Errorf("%s: request %d, %x, %v; want %d, %x", c.name, cmr, frames, err, c.cmr, c.frames)
		}
	}
	// A Compact payload of AMR-WB carries its request in three bits.
	for bits, want := range evsAsksIO {
		p := EVS{To: 1}.pack(evsFrame(evsIO | evsGood | 2))
		p[0] = p[0]&0x1F | byte(bits)<<5
		if want >= 0 {
			want += evsIO
		}
		if cmr, _, err := unpackEVS(p, false); err != nil || cmr != want {
			t.Errorf("bits %03b ask for mode %d, want %d, %v", bits, cmr, want, err)
		}
	}
}

// Whatever the network sends, reading it does no harm.
func FuzzUnpackEVS(f *testing.F) {
	f.Add([]byte{0xFF, 4, 1, 2}, false)
	f.Add(evsFrame(6)[1:], false)
	f.Fuzz(func(t *testing.T, p []byte, hf bool) {
		cmr, frames, err := unpackEVS(p, hf)
		if err != nil {
			return
		}
		if cmr < -1 || cmr >= evsSID && cmr < evsIO || cmr > evsIO+8 || len(frames) == 0 {
			t.Fatalf("request %d, %d frames", cmr, len(frames))
		}
		for _, frame := range frames {
			if bits := evsFrameBits(frame[0]); bits < 0 || len(frame) != 1+(bits+7)/8 {
				t.Fatalf("frame %x", frame)
			}
		}
	})
}

// fakeEVS makes frames of the right size, and silence.
type fakeEVS struct {
	mu   sync.Mutex
	mode int
	band int
}

func (f *fakeEVS) Encode([]int16) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.mode >= evsIO {
		return evsFrame(byte(f.mode | evsGood)), nil
	}
	return evsFrame(byte(f.mode)), nil
}
func (f *fakeEVS) Decode([]byte) ([]int16, error) { return make([]int16, Samples(true)), nil }
func (f *fakeEVS) SetMode(m int)                  { f.mu.Lock(); f.mode = m; f.mu.Unlock() }
func (f *fakeEVS) Band() int                      { f.mu.Lock(); defer f.mu.Unlock(); return f.band }
func (f *fakeEVS) Rate() int                      { return Rate }
func (f *fakeEVS) Close()                         {}

var evsFormat = Format{Wideband: true, PT: 106, DTMFPT: 105, EVS: EVS{From: evsLeast, To: evsMost, Band: "swb"}}

func fakeEVSCodec(t *testing.T) *fakeEVS {
	codec, real := &fakeEVS{}, NewEVS
	NewEVS = func(mode, _ int) (Codec, error) { codec.SetMode(mode); return codec, nil }
	t.Cleanup(func() { NewEVS = real })
	return codec
}

// The encoder starts at 13.2 kbit/s and goes up to 24.4, within the rates and
// the bandwidth agreed on and as the far end asks. A request without a mode
// takes nothing back, and one for AMR-WB is followed.
func TestStreamClimbsEVS(t *testing.T) {
	const io = evsIO
	for _, c := range []struct {
		name  string
		f     func(*Format)
		cmrs  map[int]int // before the nth block of 30 frames
		modes []int       // of each block
	}{
		{"free", nil, nil, []int{4, 5, 6, 6}},
		{"one rate", func(f *Format) { f.EVS.From, f.EVS.To = 13200, 13200 }, nil, []int{4, 4}},
		{"low rates", func(f *Format) { f.EVS.To = 9600 }, nil, []int{3, 3}},
		{"high rates", func(f *Format) { f.EVS.From = 16400 }, nil, []int{5, 6, 6}},
		{"bandwidth of 13.2", func(f *Format) { f.MaxRate = 30 }, nil, []int{4, 4}}, // the test runs over IPv4
		{"bandwidth of 24.4", func(f *Format) { f.MaxRate = 42 }, nil, []int{4, 5, 6}},
		{"asked for less, then nothing", nil, map[int]int{2: 3, 3: -1}, []int{4, 5, 3, 3, 3}},
		{"asked for more", nil, map[int]int{1: 6}, []int{4, 6, 6}},
		{"asked for too much", nil, map[int]int{1: 8}, []int{4, 5, 6}},
		{"asked for AMR-WB and back", nil, map[int]int{1: io + 4, 4: 6}, []int{4, io + 4, io + 4, io + 4, 6}},
		{"asked for AMR-WB not allowed", func(f *Format) { f.ModeSet = "0,1,2" }, map[int]int{1: io + 4, 2: io + 2}, []int{4, 5, io + 2, io + 2}},
	} {
		t.Run(c.name, func(t *testing.T) {
			fakeEVSCodec(t)
			conn, _ := udp(t)
			peer, peerAddr := udp(t)
			defer peer.Close()
			f := evsFormat
			if c.f != nil {
				c.f(&f)
			}
			s, err := NewStream(conn, peerAddr, f, Rate)
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			var want [codecs][12]int
			for i, m := range c.modes {
				if cmr, ok := c.cmrs[i]; ok {
					s.mu.Lock()
					s.asked(cmr)
					s.mu.Unlock()
				}
				for range climb {
					if _, err := s.Write(make([]byte, FrameBytes)); err != nil {
						t.Fatal(err)
					}
				}
				if m >= io {
					want[inIO][m-io] += climb
				} else {
					want[inEVS][m] += climb
				}
				if got := s.Counts().Said; got != want {
					t.Fatalf("after block %d sent %v by mode, want %v", i, got, want)
				}
			}
		})
	}
}

// A call goes from AMR-WB to EVS and back when an update says so, on one
// clock; what comes in is read as what was agreed on.
func TestStreamChangesToEVS(t *testing.T) {
	fakeEVSCodec(t)
	newCodec = func(wb bool, mode int) (Codec, error) { return &fakeCodec{wb: wb, mode: mode}, nil }
	defer func() { newCodec = NewAMR }()
	conn, _ := udp(t)
	peer, peerAddr := udp(t)
	defer peer.Close()
	s, err := NewStream(conn, peerAddr, wbFormat, Rate)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	buf := make([]byte, 2048)
	var last uint32
	seq := uint16(100)
	for i, f := range []Format{wbFormat, evsFormat, wbFormat} {
		if err := s.SetRemote(peerAddr, f); err != nil {
			t.Fatal(err)
		}
		s.Write(make([]byte, FrameBytes))
		n, _, err := peer.ReadFrom(buf)
		var pkt rtp.Packet
		if err := errors.Join(err, pkt.Unmarshal(buf[:n])); err != nil {
			t.Fatal(err)
		}
		if pkt.PayloadType != f.PT || i > 0 && pkt.Timestamp-last != 320 {
			t.Fatalf("change %d: sent type %d, %d ticks later", i, pkt.PayloadType, pkt.Timestamp-last)
		}
		last = pkt.Timestamp
		if _, frames, err := f.unpack(pkt.Payload); err != nil || len(frames) != 1 {
			t.Fatalf("change %d: sent %x, %v", i, pkt.Payload, err)
		}
		pkt.SequenceNumber = seq
		seq++
		b, _ := pkt.Marshal()
		s.mu.Lock()
		s.take(b, peer.LocalAddr())
		s.mu.Unlock()
	}
	c := s.Counts()
	if c.Voice != 3 || c.Heard[inWB][2] != 2 || c.Heard[inEVS][4] != 1 || c.Unusable+c.OtherType != 0 {
		t.Fatalf("%v", c)
	}
}

// The far end's band is kept to: the one agreed on, and the one it asks for.
func TestStreamKeepsToTheBand(t *testing.T) {
	codec := fakeEVSCodec(t)
	mode := func() int { codec.mu.Lock(); defer codec.mu.Unlock(); return codec.mode }
	conn, _ := udp(t)
	peer, peerAddr := udp(t)
	defer peer.Close()
	plain := evsFormat
	plain.EVS.Band = "wb"
	s, err := NewStream(conn, peerAddr, plain, pcm.Full)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	want := func(what string, m int) {
		t.Helper()
		if got := mode(); got != m {
			t.Fatalf("%s: mode %#x, want %#x", what, got, m)
		}
	}
	want("agreed on WB", 4|evsPlain)
	if err := s.SetRemote(peerAddr, evsFormat); err != nil {
		t.Fatal(err)
	}
	want("agreed on SWB", 4)
	ask := func(b byte) { s.mu.Lock(); s.asked(evsAsks(b)); s.mu.Unlock() }
	ask(0xA4)
	want("asked for WB 13.2", 4|evsPlain)
	ask(0xA5)
	want("asked for WB 16.4", 5|evsPlain)
	ask(0xFF)
	want("asked for nothing", 5|evsPlain)
	ask(0x92)
	want("asked for AMR-WB 12.65", evsIO+2)
	ask(0xB6)
	want("asked for SWB 24.4", 6)
	ask(0xC6)
	want("asked for FB 24.4", 6)
	ask(0xAB)
	want("asked for WB 128, which is not agreed on", 6)
	plain.EVS.Band = "swb"
	if err := s.SetRemote(peerAddr, plain); err != nil {
		t.Fatal(err)
	}
	want("after a refresh", 6)
}

// A call says what its voice comes in: the codec of the moment, and with EVS
// the best band heard since it began.
func TestStreamSound(t *testing.T) {
	codec := fakeEVSCodec(t)
	newCodec = func(wb bool, mode int) (Codec, error) { return &fakeCodec{wb: wb, mode: mode}, nil }
	defer func() { newCodec = NewAMR }()
	conn, _ := udp(t)
	peer, peerAddr := udp(t)
	defer peer.Close()
	s, err := NewStream(conn, peerAddr, nbFormat, pcm.Full)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	hears := func(band int) {
		codec.mu.Lock()
		codec.band = band
		codec.mu.Unlock()
		s.mu.Lock()
		s.pending = [][]byte{evsFrame(4)}
		s.mu.Unlock()
		s.next()
	}
	for i, c := range []struct {
		do    func()
		codec string
		rate  int
	}{
		{func() {}, "AMR", 8000},
		{func() { s.SetRemote(peerAddr, wbFormat) }, "AMR-WB", 16000},
		{func() { s.SetRemote(peerAddr, evsFormat) }, "EVS", 0},
		{func() { hears(1) }, "EVS", 16000},
		{func() { hears(2) }, "EVS", 32000},
		{func() { hears(0) }, "EVS", 32000},
		{func() { hears(3) }, "EVS", 48000},
		{func() { s.SetRemote(peerAddr, wbFormat) }, "AMR-WB", 16000},
		{func() { s.SetRemote(peerAddr, evsFormat) }, "EVS", 0},
		// The band it begins with may be the encoder's guess.
		{func() { hears(2) }, "EVS", 32000},
		{func() { hears(2) }, "EVS", 32000},
		{func() { hears(1) }, "EVS", 16000},
		{func() { hears(0) }, "EVS", 16000},
		{func() { hears(2) }, "EVS", 32000},
		{func() { hears(1) }, "EVS", 32000},
		// The answer.
		{s.ResetSound, "EVS", 0},
		// After 10 s it is none.
		{func() {
			for range 501 {
				hears(2)
			}
		}, "EVS", 32000},
		{func() { hears(1) }, "EVS", 32000},
	} {
		c.do()
		if codec, rate := s.Sound(); codec != c.codec || rate != c.rate {
			t.Fatalf("step %d: %s at %d, want %s at %d", i, codec, rate, c.codec, c.rate)
		}
	}
}

// A line of 16 kHz gives no more than that, whatever comes.
func TestStreamSoundOfAPlainLine(t *testing.T) {
	s := &Stream{rate: Rate, format: evsFormat}
	s.hears(2)
	if codec, rate := s.Sound(); codec != "EVS" || rate != 16000 {
		t.Fatalf("%s at %d", codec, rate)
	}
}

// The count at the end of a call tells the codecs apart and names the band.
func TestCountsNameEVS(t *testing.T) {
	var c Counts
	c.Heard[inEVS][6], c.Said[inIO][2], c.Bands[2], c.Bands[1] = 5, 3, 4, 1
	for _, want := range []string{"收到的码率 EVS 24.4×5", "发出的码率 EVS 里的 AMR-WB 12.65×3", "收到的频带 WB×1、SWB×4"} {
		if !strings.Contains(c.String(), want) {
			t.Errorf("no %q in %q", want, c)
		}
	}
}

func TestEVSReady(t *testing.T) {
	if _, err := EVSReady(Rate); err != nil && !errors.Is(err, ErrNoEVS) {
		t.Fatal(err)
	}
	fakeEVSCodec(t) // decodes to silence
	if _, err := EVSReady(Rate); err == nil {
		t.Fatal("takes a codec that does not work")
	}
}
