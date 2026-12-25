package ims

import (
	"errors"
	"net/netip"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/emiago/sipgo/sip"

	"github.com/f0rmatting/haobot/internal/agent/aka"
	"github.com/f0rmatting/haobot/internal/agent/imsnet"
	"github.com/f0rmatting/haobot/internal/agent/sipnet"
)

// mechanism is one ipsec-3gpp entry of a Security-Client, -Server or
// -Verify header (RFC 3329, TS 33.203 7.2).
type mechanism struct {
	raw          string
	q            float64
	alg, ealg    string
	spiC, spiS   uint32
	portC, portS uint16
}

// offerAlgs is what the UE offers, best first.
var offerAlgs = [][2]string{
	{"hmac-sha-1-96", "null"},
	{"hmac-sha-1-96", "aes-cbc"},
	{"hmac-md5-96", "null"},
	{"hmac-md5-96", "aes-cbc"},
}

// clientOffer is the Security-Client value.
func clientOffer(spiC, spiS uint32, uc, us uint16) string {
	parts := make([]string, len(offerAlgs))
	for i, a := range offerAlgs {
		parts[i] = "ipsec-3gpp;alg=" + a[0] + ";ealg=" + a[1] +
			";spi-c=" + strconv.FormatUint(uint64(spiC), 10) + ";spi-s=" + strconv.FormatUint(uint64(spiS), 10) +
			";port-c=" + strconv.Itoa(int(uc)) + ";port-s=" + strconv.Itoa(int(us))
	}
	return strings.Join(parts, ", ")
}

// parseMechanisms reads the ipsec-3gpp entries of header values; other
// mechanisms and incomplete entries are skipped.
func parseMechanisms(values []string) []mechanism {
	var out []mechanism
	for _, v := range values {
		for _, entry := range sipnet.SplitList(v) {
			name, rest, _ := strings.Cut(entry, ";")
			if !strings.EqualFold(strings.TrimSpace(name), "ipsec-3gpp") {
				continue
			}
			p := sipnet.HeaderParams(rest)
			m := mechanism{raw: strings.TrimSpace(entry), q: 0.001}
			if q, ok := p.Get("q"); ok {
				if f, err := strconv.ParseFloat(q, 64); err == nil {
					m.q = f
				}
			}
			m.alg, _ = p.Get("alg")
			m.ealg, _ = p.Get("ealg")
			num := func(key string, bits int) (uint64, bool) {
				s, _ := p.Get(key)
				return sipnet.Uint(s, bits)
			}
			c, ok1 := num("spi-c", 32)
			s, ok2 := num("spi-s", 32)
			pc, ok3 := num("port-c", 16)
			ps, ok4 := num("port-s", 16)
			if !ok1 || !ok2 || !ok3 || !ok4 || m.alg == "" {
				continue
			}
			m.spiC, m.spiS, m.portC, m.portS = uint32(c), uint32(s), uint16(pc), uint16(ps)
			out = append(out, m)
		}
	}
	return out
}

// choose picks the server's preferred mechanism among those we support.
func choose(server []mechanism) (mechanism, imsnet.AuthAlg, imsnet.EncAlg, error) {
	sort.SliceStable(server, func(i, j int) bool { return server[i].q > server[j].q })
	for _, m := range server {
		if a, e, err := imsnet.ParseAlgs(m.alg, m.ealg); err == nil {
			return m, a, e, nil
		}
	}
	return mechanism{}, 0, 0, errors.New("网络给的 IPsec 算法都不支持")
}

// offer is what one Security-Client proposes: our SPIs and protected
// ports. Each offer has its own SPIs and client port; the server port stays
// the same as long as we are registered, and so does the P-CSCF's, whose
// client port changes too (TS 33.203 7.4).
type offer struct {
	spiC, spiS uint32
	uc, us     uint16
}

func (o offer) header() string { return clientOffer(o.spiC, o.spiS, o.uc, o.us) }

// secSet is the four SAs of one authentication.
type secSet struct {
	offer            // ours
	server mechanism // the P-CSCF's
	verify []string  // Security-Verify values: the Security-Server we got
	pcscf  netip.Addr
	keys   [][2]uint32 // SPI, inbound(1)/outbound(0)

	auth   challenge   // the one they came from, answered again by refreshes
	worked bool        // a REGISTER over them was accepted
	drop   *time.Timer // once others took their place: when they go
	moved  bool        // the P-CSCF uses the others: drop is no more than pendingFor off
}

// saGrace is how much longer than the registration its SAs last (TS 24.229
// 5.1.1.4.2, 5.1.1.5.1).
var saGrace = 30 * time.Second

// pendingFor is how long superseded SAs stay for the transactions still
// under way over them once the P-CSCF has gone over to the new ones: proxies
// give up an INVITE that rings longer than some 3 minutes (Timer C, RFC 3261
// 16.6).
var pendingFor = 4 * time.Minute

// ports is where requests over these SAs leave from: the protected
// client port, naming the protected server port in Via.
func (s *secSet) ports() sipnet.Ports { return sipnet.Ports{UDP: s.uc, TCP: s.uc, Via: s.us} }

// answers sends our answers to UDP requests that came to port-us where TS
// 33.203 7.1 wants them: from port-uc to port-ps. Only a request that asks
// with rport, or names another port in its Via, gets its answer from port-us;
// sipgo's own 200 to a CANCEL goes there whatever the Via says.
func (s *secSet) answers() sipnet.Detour {
	uc, ps := s.uc, netip.AddrPortFrom(s.pcscf, s.server.portS)
	return func(b []byte, to netip.AddrPort) (uint16, netip.AddrPort) {
		if to.Addr() != ps.Addr() {
			return 0, to
		}
		if m, err := sip.ParseMessage(b); err == nil && m.Via() != nil {
			via := m.Via()
			_, rport := via.Params.Get("rport")
			if rport || via.Port != 0 && via.Port != sipPort && via.Port != int(ps.Port()) {
				return 0, to
			}
		}
		return uc, ps
	}
}

// install adds the SAs of TS 33.203 7.1: we send from uc to ps with the
// P-CSCF's spi-s and from us to pc with its spi-c; we receive from ps on
// our spi-c and from pc on our spi-s.
func (s *secSet) install(db *imsnet.SADB, local netip.Addr, res aka.Result, a imsnet.AuthAlg, e imsnet.EncAlg) error {
	authKey, encKey := imsnet.ESPKeys(res.CK, res.IK, a, e)
	ap := netip.AddrPortFrom
	sas := []imsnet.SA{
		{SPI: s.server.spiS, Local: ap(local, s.uc), Remote: ap(s.pcscf, s.server.portS)},
		{SPI: s.spiC, Inbound: true, Local: ap(local, s.uc), Remote: ap(s.pcscf, s.server.portS)},
		{SPI: s.server.spiC, Local: ap(local, s.us), Remote: ap(s.pcscf, s.server.portC)},
		{SPI: s.spiS, Inbound: true, Local: ap(local, s.us), Remote: ap(s.pcscf, s.server.portC)},
	}
	for _, sa := range sas {
		sa.Auth, sa.Enc, sa.AuthKey, sa.EncKey = a, e, authKey, encKey
		if err := db.Add(sa); err != nil {
			s.remove(db)
			return err
		}
		in := uint32(0)
		if sa.Inbound {
			in = 1
		}
		s.keys = append(s.keys, [2]uint32{sa.SPI, in})
	}
	return nil
}

func (s *secSet) remove(db *imsnet.SADB) {
	for _, k := range s.keys {
		db.Remove(k[0], k[1] == 1)
	}
	s.keys = nil
}
