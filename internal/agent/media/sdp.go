package media

import (
	"cmp"
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"strconv"
	"strings"

	"github.com/pion/sdp/v3"
)

// ErrNoCommonCodec means the other side offers none of our codecs; the call is
// refused with 488.
var ErrNoCommonCodec = errors.New("对方的声音格式里没有 AMR-WB 或 AMR")

// SDP is the audio of a call's session description: where RTP goes, the
// payloads of our codecs in order of preference and the QoS preconditions of RFC
// 3312 when used.
type SDP struct {
	ID, Version  uint64 // o= session id and version
	Addr         netip.Addr
	Port         int
	Formats      []Format
	Precondition bool
	// a=curr:qos: how far each end's resources are reserved, as seen by the
	// sender: "none", "send", "recv" or "sendrecv".
	LocalQoS, RemoteQoS string
	// a=des:qos strengths: "mandatory" or "optional"; empty means
	// mandatory for the local end and optional for the remote one.
	LocalStrength, RemoteStrength string
	// Confirm is a=conf:qos remote sendrecv: the sender asks to be told once
	// the other end's resources are up.
	Confirm bool
	// Direction is "sendonly", "recvonly" or "inactive" as the sender sees
	// it, or empty for sendrecv.
	Direction string
	// RTCP is where the sender takes reports, if it says so, see RemoteRTCP;
	// NoRTCP that it wants none (b=RS:0 and b=RR:0, RFC 3556).
	RTCP   netip.AddrPort
	NoRTCP bool

	// lines are the media lines of a description we read, which its answer
	// matches one by one (RFC 3264 6); the audio above is number at.
	lines []mediaLine
	at    int
	// answer is one that leaves out what goes without saying.
	answer bool
	// rest are the AMR-WB and AMR payloads this session has had so far.
	rest []Format
}

// mediaLine is what refusing a media stream repeats of it.
type mediaLine struct {
	media           string
	protos, formats []string
}

// Lines is how many media streams the description has.
func (s *SDP) Lines() int { return max(1, len(s.lines)) }

// Ready reports whether the sender's own resources are up, or it does not
// ask for them to be before the other end rings.
func (s *SDP) Ready() bool {
	return !s.Precondition || s.LocalQoS == "sendrecv" || s.localStrength() != "mandatory"
}

// Offer is our offer: AMR-WB, AMR and a key event payload for each, with
// our own QoS already in place when precond, and with evs EVS before them, as a
// phone offers it (GSMA IR.92 2.4.3.3).
func Offer(addr netip.Addr, port int, precond, evs bool) *SDP {
	s := &SDP{
		ID: uint64(random32()), Version: 1, Addr: addr, Port: port,
		Formats: []Format{
			{Wideband: true, PT: 104, DTMFPT: 105},
			{Wideband: false, PT: 102, DTMFPT: 100},
		},
		Precondition: precond,
	}
	if evs {
		s.Formats = slices.Insert(s.Formats, 0, Format{Wideband: true, PT: 106, DTMFPT: 105, EVS: EVS{From: evsLeast, To: evsMost, Band: "swb"}})
	}
	if precond {
		s.LocalQoS, s.RemoteQoS = "sendrecv", "none"
	}
	return s
}

// answering is the direction that answers one offered (RFC 3264 6.1).
var answering = map[string]string{"sendonly": "recvonly", "recvonly": "sendonly", "inactive": "inactive"}

// Mute reports whether the sender of s takes no voice.
func (s *SDP) Mute() bool { return s.Direction == "sendonly" || s.Direction == "inactive" }

var strengthRank = map[string]int{"none": 0, "optional": 1, "mandatory": 2}

func stronger(a, b string) string {
	if strengthRank[a] > strengthRank[b] {
		return a
	}
	return b
}

// Answer picks EVS if that is what the offer has first of our codecs, else
// AMR-WB if offered, else AMR, with the offer's payload types, packing, modes
// and key event payload, and refuses any other stream. EVS further down is most
// likely the network's own addition for a phone without it: it would have to
// make it from the phone's AMR-WB, which is better taken as it is.
// The format returned is mute when the offer takes no sound from us.
// Our QoS is in place; when the other side's is not, the answer asks to be
// told once it is (TS 24.229 6.1.3), or it need not tell us.
func Answer(offer *SDP, addr netip.Addr, port int) (*SDP, Format, error) {
	var pick *Format
	for i := range offer.Formats {
		f := &offer.Formats[i]
		if f.EVS.Unmet {
			continue
		}
		if pick == nil || f.Wideband && !pick.Wideband && !f.EVS.on() {
			pick = f
		}
	}
	if pick == nil {
		return nil, Format{}, ErrNoCommonCodec
	}
	f := *pick
	if f.EVS.on() && f.EVS.To <= 13200 && f.ModeSet == "" {
		f.ModeSet = "0,1,2" // AMR-WB inside it is to need no more either (IR.92 2.4.3.3)
	}
	a := &SDP{ID: uint64(random32()), Version: 1, Addr: addr, Port: port, Formats: []Format{f}, Precondition: offer.Precondition, Direction: answering[offer.Direction], answer: true, lines: offer.lines, at: offer.at}
	if offer.Precondition {
		a.Confirm = !offer.Ready()
		a.LocalQoS, a.RemoteQoS = "sendrecv", offer.LocalQoS
		if a.RemoteQoS == "" {
			a.RemoteQoS = "none"
		}
		// The answer may raise the strengths of the offer, never lower them
		// (RFC 3312 5.1.1).
		a.LocalStrength = stronger("mandatory", offer.remoteStrength())
		a.RemoteStrength = stronger("optional", offer.localStrength())
	}
	a.remember(offer.Formats)
	f.Mute = offer.Mute()
	return a, f, nil
}

func (s *SDP) remember(formats []Format) {
	for _, f := range formats {
		if !f.EVS.on() && !slices.ContainsFunc(s.rest, func(r Format) bool { return r.Wideband == f.Wideband }) {
			s.rest = append(s.rest, f)
		}
	}
}

// Follow makes s the description that comes after ours in a session.
func (s *SDP) Follow(before *SDP) {
	s.ID, s.Version = before.ID, before.Version+1
	s.remember(before.Formats)
	s.remember(before.rest)
}

// Renew is our offer in the middle of a call: what we have, no longer on hold.
// If that is only EVS, AMR-WB and AMR go with it, as the call may be about to go
// on with someone who has no EVS. They keep the numbers they had in the session
// (RFC 3264 8.3.2), unless the far end has given those to something else.
func (s *SDP) Renew() *SDP {
	o := *s
	o.Direction, o.Precondition = "", false
	if len(s.Formats) == 1 && s.Formats[0].EVS.on() {
		o.Formats = slices.Clone(s.Formats)
		for _, wide := range []bool{true, false} {
			for _, f := range s.rest {
				if f.Wideband != wide || slices.ContainsFunc(o.Formats, func(g Format) bool { return f.PT == g.PT || f.PT == g.DTMFPT }) {
					continue
				}
				if slices.ContainsFunc(o.Formats, func(g Format) bool {
					return f.DTMFPT == g.PT || f.DTMFPT == g.DTMFPT && f.Wideband != g.Wideband
				}) {
					f.DTMFPT = 0
				}
				o.Formats = append(o.Formats, f)
			}
		}
	}
	o.Follow(s)
	return &o
}

// Hold is our offer to put a call on hold ("sendonly" or "inactive") or take
// it off hold ("" for sendrecv), keeping the same session ID with an
// incremented version (RFC 3264 8).
func (s *SDP) Hold(direction string) *SDP {
	o := *s
	o.Direction, o.Precondition, o.Confirm = direction, false, false
	o.Formats = slices.Clone(s.Formats)
	o.Follow(s)
	return &o
}

func (s *SDP) localStrength() string {
	if s.LocalStrength == "" {
		return "mandatory"
	}
	return s.LocalStrength
}

func (s *SDP) remoteStrength() string {
	if s.RemoteStrength == "" {
		return "optional"
	}
	return s.RemoteStrength
}

// RemoteRTP is where RTP to the other side goes.
func (s *SDP) RemoteRTP() netip.AddrPort { return netip.AddrPortFrom(s.Addr, uint16(s.Port)) }

// RemoteRTCP is where our reports about the call's voice go: the port after the
// one for RTP unless the SDP names another (RFC 3605). It is not valid when the
// other side wants none.
func (s *SDP) RemoteRTCP() netip.AddrPort {
	switch {
	case s.NoRTCP:
		return netip.AddrPort{}
	case s.RTCP.IsValid():
		return s.RTCP
	}
	return netip.AddrPortFrom(s.Addr, uint16(s.Port+1))
}

func dtmfRate(wideband bool) int {
	if wideband {
		return 16000
	}
	return 8000
}

// Bytes writes the description.
func (s *SDP) Bytes() []byte {
	addrType := "IP6"
	if s.Addr.Is4() {
		addrType = "IP4"
	}
	rate := 0
	for _, f := range s.Formats {
		most := 49 // AMR-WB 23.85
		if f.EVS.on() {
			most = 0
			for m := range evsIO + maxMode(true) + 1 { // the better of its own and AMR-WB inside it (TS 26.114 6.2.5.2)
				if f.allows(m) {
					most = max(most, f.rate(m, false))
				}
			}
		}
		rate = max(rate, most)
	}
	as := []sdp.Bandwidth{{Type: "AS", Bandwidth: uint64(rate)}}
	session, mono := as, "/1"
	if s.answer {
		session, mono = nil, "" // a 183 is best kept to one packet over UDP
	}
	m := &sdp.MediaDescription{
		MediaName: sdp.MediaName{Media: "audio", Port: sdp.RangedPort{Value: s.Port}, Protos: []string{"RTP", "AVP"}},
		Bandwidth: as,
	}
	attr := func(k, v string) { m.Attributes = append(m.Attributes, sdp.Attribute{Key: k, Value: v}) }
	for _, f := range s.Formats {
		pt := strconv.Itoa(int(f.PT))
		m.MediaName.Formats = append(m.MediaName.Formats, pt)
		fmtp := pt + " mode-change-capability=2;max-red=0"
		switch f.codec() {
		case inEVS:
			attr("rtpmap", pt+" EVS/16000"+mono)
			fmtp = pt + " " + f.EVS.fmtp() + ";max-red=0"
		case inWB:
			attr("rtpmap", pt+" AMR-WB/16000"+mono)
		default:
			attr("rtpmap", pt+" AMR/8000"+mono)
		}
		if f.OctetAligned {
			fmtp += ";octet-align=1"
		}
		if f.ModeSet != "" {
			fmtp += ";mode-set=" + f.ModeSet // as offered (RFC 4867 8.3.1)
		}
		attr("fmtp", fmtp)
	}
	seen := map[uint8]bool{}
	for _, f := range s.Formats {
		if f.DTMFPT == 0 || seen[f.DTMFPT] {
			continue
		}
		seen[f.DTMFPT] = true
		pt := strconv.Itoa(int(f.DTMFPT))
		m.MediaName.Formats = append(m.MediaName.Formats, pt)
		attr("rtpmap", pt+" telephone-event/"+strconv.Itoa(dtmfRate(f.Wideband)))
		attr("fmtp", pt+" 0-15")
	}
	attr("ptime", "20")
	attr("maxptime", "240")
	if s.Precondition {
		attr("curr", "qos local "+s.LocalQoS)
		attr("curr", "qos remote "+s.RemoteQoS)
		attr("des", "qos "+s.localStrength()+" local sendrecv")
		attr("des", "qos "+s.remoteStrength()+" remote sendrecv")
		if s.Confirm {
			attr("conf", "qos remote sendrecv")
		}
	}
	attr(cmp.Or(s.Direction, "sendrecv"), "")
	media := []*sdp.MediaDescription{m}
	if len(s.lines) > 1 {
		media = nil
		for i, l := range s.lines {
			if i == s.at {
				media = append(media, m)
				continue
			}
			media = append(media, &sdp.MediaDescription{MediaName: sdp.MediaName{Media: l.media, Protos: l.protos, Formats: l.formats}}) // port 0: refused
		}
	}
	d := sdp.SessionDescription{
		Origin: sdp.Origin{
			Username: "-", SessionID: s.ID, SessionVersion: s.Version,
			NetworkType: "IN", AddressType: addrType, UnicastAddress: s.Addr.String(),
		},
		SessionName:           "-",
		ConnectionInformation: &sdp.ConnectionInformation{NetworkType: "IN", AddressType: addrType, Address: &sdp.Address{Address: s.Addr.String()}},
		Bandwidth:             session,
		TimeDescriptions:      []sdp.TimeDescription{{}},
		MediaDescriptions:     media,
	}
	b, _ := d.Marshal()
	return b
}

// ParseSDP reads the first audio stream of a session description. Formats
// lists only its AMR-WB and AMR payloads, and with evs the EVS ones, so it may
// be empty.
func ParseSDP(b []byte, evs bool) (*SDP, error) {
	var d sdp.SessionDescription
	if err := d.Unmarshal(b); err != nil {
		return nil, fmt.Errorf("SDP 格式不对：%w", err)
	}
	var m *sdp.MediaDescription
	var lines []mediaLine
	at := 0
	for i, md := range d.MediaDescriptions {
		if m == nil && md.MediaName.Media == "audio" && md.MediaName.Port.Value != 0 {
			m, at = md, i
		}
		lines = append(lines, mediaLine{md.MediaName.Media, md.MediaName.Protos, md.MediaName.Formats})
	}
	if m == nil {
		return nil, errors.New("SDP 里没有声音")
	}
	conn := m.ConnectionInformation
	if conn == nil {
		conn = d.ConnectionInformation
	}
	if conn == nil || conn.Address == nil {
		return nil, errors.New("SDP 里没有地址")
	}
	addr, err := netip.ParseAddr(conn.Address.Address)
	if err != nil {
		return nil, errors.New("SDP 里的地址不是 IP") // may be a host name, which the log should not show
	}
	s := &SDP{ID: d.Origin.SessionID, Version: d.Origin.SessionVersion, Addr: addr, Port: m.MediaName.Port.Value, lines: lines, at: at}

	type rtpmap struct {
		name     string
		rate     int
		channels string
	}
	for _, a := range slices.Concat(d.Attributes, m.Attributes) { // the stream's own goes before the session's
		if _, ok := answering[a.Key]; ok {
			s.Direction = a.Key
		} else if a.Key == "sendrecv" {
			s.Direction = ""
		}
	}

	maps := map[uint8]rtpmap{}
	fmtps := map[uint8]string{}
	for _, a := range m.Attributes {
		pt, rest, _ := strings.Cut(a.Value, " ")
		n, err := strconv.ParseUint(pt, 10, 7)
		switch a.Key {
		case "rtpmap":
			if err != nil {
				continue
			}
			name, rate, _ := strings.Cut(rest, "/")
			rate, channels, _ := strings.Cut(rate, "/")
			r, _ := strconv.Atoi(rate)
			maps[uint8(n)] = rtpmap{strings.ToLower(name), r, channels}
		case "fmtp":
			if err == nil {
				fmtps[uint8(n)] = rest
			}
		case "curr", "des", "conf":
			s.qos(a.Key, a.Value)
		case "rtcp": // a port, and maybe "IN IP6" with an address
			f := strings.Fields(a.Value)
			if len(f) == 0 {
				continue
			}
			port, err := strconv.ParseUint(f[0], 10, 16)
			if err != nil || port == 0 {
				continue
			}
			at := addr
			if len(f) >= 4 {
				if at, err = netip.ParseAddr(f[3]); err != nil {
					continue
				}
			}
			s.RTCP = netip.AddrPortFrom(at, uint16(port))
		}
	}
	maxRate := 0
	reports := map[string]uint64{}
	for _, b := range slices.Concat(d.Bandwidth, m.Bandwidth) { // the stream's own goes before the session's
		if b.Type == "AS" && !b.Experimental && b.Bandwidth < 10000 {
			maxRate = int(b.Bandwidth)
		}
		if (b.Type == "RS" || b.Type == "RR") && !b.Experimental {
			reports[b.Type] = b.Bandwidth
		}
	}
	s.NoRTCP = len(reports) == 2 && reports["RS"] == 0 && reports["RR"] == 0
	events := map[int]uint8{}
	for _, f := range m.MediaName.Formats {
		n, err := strconv.ParseUint(f, 10, 7)
		if err != nil {
			continue
		}
		if r := maps[uint8(n)]; r.name == "telephone-event" {
			if _, ok := events[r.rate]; !ok {
				events[r.rate] = uint8(n)
			}
		}
	}
	for _, f := range m.MediaName.Formats {
		n, err := strconv.ParseUint(f, 10, 7)
		if err != nil {
			continue
		}
		pt := uint8(n)
		r := maps[pt]
		var wide bool
		switch {
		case r.name == "amr-wb" && r.rate == 16000:
			wide = true
		case r.name == "amr" && r.rate == 8000:
		case r.name == "evs" && r.rate == 16000 && evs:
			e, set := parseEVS(r.channels, fmtps[pt])
			s.Formats = append(s.Formats, Format{Wideband: true, PT: pt, EVS: e, DTMFPT: events[16000], ModeSet: set, MaxRate: maxRate})
			continue
		default:
			continue
		}
		f := Format{Wideband: wide, PT: pt, DTMFPT: events[dtmfRate(wide)], MaxRate: maxRate}
		for _, p := range strings.Split(fmtps[pt], ";") {
			switch k, v, _ := strings.Cut(strings.TrimSpace(p), "="); {
			case k == "octet-align" && v == "1":
				f.OctetAligned = true
			case k == "mode-set":
				f.ModeSet = strings.ReplaceAll(v, " ", "")
			}
		}
		s.Formats = append(s.Formats, f)
	}
	return s, nil
}

// qos takes in an a=curr, a=des or a=conf line of RFC 3312.
func (s *SDP) qos(key, value string) {
	f := strings.Fields(value)
	if len(f) < 3 || f[0] != "qos" {
		return
	}
	s.Precondition = true
	switch {
	case key == "conf":
		s.Confirm = s.Confirm || f[1] == "remote"
	case key == "curr" && f[1] == "local":
		s.LocalQoS = f[2]
	case key == "curr" && f[1] == "remote":
		s.RemoteQoS = f[2]
	case key == "des" && len(f) >= 4 && f[2] == "local":
		s.LocalStrength = f[1]
	case key == "des" && len(f) >= 4 && f[2] == "remote":
		s.RemoteStrength = f[1]
	}
}
