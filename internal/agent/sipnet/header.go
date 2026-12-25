package sipnet

import (
	"net/netip"
	"strconv"
	"strings"

	"github.com/emiago/sipgo/sip"
)

// SplitList splits a header value at the commas that separate its items,
// skipping commas inside quotes or angle brackets.
func SplitList(s string) []string {
	var out []string
	quoted, angle, start := false, 0, 0
	for i := 0; i < len(s); i++ {
		switch c := s[i]; {
		case quoted && c == '\\':
			i++
		case c == '"':
			quoted = !quoted
		case quoted:
		case c == '<':
			angle++
		case c == '>' && angle > 0:
			angle--
		case c == ',' && angle == 0:
			if item := strings.TrimSpace(s[start:i]); item != "" {
				out = append(out, item)
			}
			start = i + 1
		}
	}
	if item := strings.TrimSpace(s[start:]); item != "" {
		out = append(out, item)
	}
	return out
}

// Values returns every item of the named header in m: each header line's
// value, with comma-separated lists split. Not for headers whose values
// hold commas of their own, such as WWW-Authenticate.
func Values(m sip.Message, name string) []string {
	var out []string
	for _, h := range m.GetHeaders(name) {
		out = append(out, SplitList(h.Value())...)
	}
	return out
}

// Value returns the named header's first value, or "".
func Value(m sip.Message, name string) string {
	if hs := m.GetHeaders(name); len(hs) > 0 {
		return strings.TrimSpace(hs[0].Value())
	}
	return ""
}

// NameAddr is a name-addr or addr-spec with its header parameters, as in
// Contact, P-Associated-URI or Service-Route.
type NameAddr struct {
	URI    sip.Uri
	Params sip.HeaderParams
}

// ParseNameAddr parses one item of such a header.
func ParseNameAddr(s string) (NameAddr, error) {
	na := NameAddr{Params: sip.NewParams()}
	_, err := sip.ParseAddressValue(strings.TrimSpace(s), &na.URI, &na.Params)
	return na, err
}

// Param returns a header parameter without surrounding quotes. Names are
// compared without case, and spaces around them do not count.
func (na NameAddr) Param(key string) (string, bool) {
	for _, kv := range na.Params {
		if strings.EqualFold(strings.TrimSpace(kv.K), key) {
			return Unquote(kv.V), true
		}
	}
	return "", false
}

// Unquote removes the double quotes around a quoted string.
func Unquote(s string) string {
	s = strings.TrimSpace(s)
	if len(s) >= 2 && s[0] == '"' && s[len(s)-1] == '"' {
		return strings.ReplaceAll(s[1:len(s)-1], `\"`, `"`)
	}
	return s
}

// HeaderParams parses ";"-separated parameters, as in a Security-Client
// entry after its mechanism name.
func HeaderParams(s string) sip.HeaderParams {
	p := sip.NewParams()
	sip.UnmarshalHeaderParams(strings.TrimSpace(s), ';', 0, &p)
	return p
}

// URIAddrPort is the address and port of a SIP URI whose host is an IP
// address; port 5060 when the URI has none.
func URIAddrPort(u sip.Uri) (netip.AddrPort, bool) {
	a, err := netip.ParseAddr(strings.Trim(u.Host, "[]"))
	if err != nil {
		return netip.AddrPort{}, false
	}
	port := u.Port
	if port == 0 {
		port = 5060
	}
	return netip.AddrPortFrom(a, uint16(port)), true
}

// HostPort writes an address and port for a SIP URI.
func HostPort(a netip.Addr, port uint16) string {
	return netip.AddrPortFrom(a, port).String()
}

// Source is where a received message came from.
func Source(m sip.Message) (netip.AddrPort, bool) {
	ap, err := netip.ParseAddrPort(m.Source())
	return ap, err == nil
}

// LocalPort is the port a server transaction's request arrived on, or 0.
func LocalPort(tx sip.ServerTransaction) uint16 {
	c, ok := tx.(interface{ Connection() sip.Connection })
	if !ok || c.Connection() == nil {
		return 0
	}
	addr := c.Connection().LocalAddr()
	if addr == nil {
		return 0
	}
	ap, err := netip.ParseAddrPort(addr.String())
	if err != nil {
		return 0
	}
	return ap.Port()
}

// Uint parses a decimal header value, or reports false.
func Uint(s string, bits int) (uint64, bool) {
	n, err := strconv.ParseUint(strings.TrimSpace(s), 10, bits)
	return n, err == nil
}
