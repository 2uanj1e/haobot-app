// Package ims is a VoLTE client: it registers with the operator's IMS over
// the module's ims data connection, protected by IPsec (TS 33.203), and
// makes and takes calls (TS 24.229) and SMS (TS 24.341).
package ims

import (
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/emiago/sipgo/sip"
)

// Identity is what the SIM and module say about the subscriber.
type Identity struct {
	IMSI, IMEI string
	MNCLen     int // digits of MNC in the IMSI; 0 means 2

	// From the SIM's ISIM, all three set by WithISIM; empty, they are
	// derived from the IMSI, as for a SIM with only a USIM (TS 23.003 13).
	Private, Public, Home string
}

// WithISIM returns id registering with the ISIM's identities, which a UE
// must use when the SIM has one (TS 24.229 5.1.1.1A): the private identity,
// the home domain, and the first sip: public identity. A blank domain is
// taken from the private identity. Errors say what is missing or wrong
// without quoting it.
func (id Identity) WithISIM(impi, domain string, impus []string) (Identity, error) {
	user, realm, ok := strings.Cut(impi, "@")
	switch {
	case impi == "":
		return id, errors.New("ISIM 没有私有身份")
	case !ok || !identityText(user) || !hostName(realm):
		return id, errors.New("ISIM 的私有身份格式不对")
	}
	if domain = HostName(domain); domain == "" {
		domain = realm
	}
	if !hostName(domain) {
		return id, errors.New("ISIM 的归属域格式不对")
	}
	for _, p := range impus {
		if len(p) < 4 || !strings.EqualFold(p[:4], "sip:") {
			continue
		}
		var uri sip.Uri
		if !identityText(p) || sip.ParseUri(p, &uri) != nil || uri.User == "" || !hostName(uri.Host) {
			return id, errors.New("ISIM 的公有身份格式不对")
		}
		id.Private, id.Home, id.Public = impi, domain, p
		return id, nil
	}
	return id, errors.New("ISIM 没有 sip: 公有身份")
}

// HostName is the host in a SIP URI's part after the @, or in a domain
// written as a URI as in some ISIMs: without scheme, port, parameters and
// the root's dot.
func HostName(s string) string {
	for _, scheme := range []string{"sip:", "sips:"} {
		if len(s) >= len(scheme) && strings.EqualFold(s[:len(scheme)], scheme) {
			s = s[len(scheme):]
			break
		}
	}
	if i := strings.IndexAny(s, ":;?"); i >= 0 {
		s = s[:i]
	}
	return strings.TrimSuffix(s, ".")
}

// FromISIM reports whether the identities are the ISIM's.
func (id Identity) FromISIM() bool { return id.Private != "" }

// identityText reports whether s can stand in a SIP header as it is: ASCII
// with no space, quote, comma or bracket.
func identityText(s string) bool {
	for _, c := range []byte(s) {
		if c <= ' ' || c > '~' || strings.IndexByte("\"\\,<>", c) >= 0 {
			return false
		}
	}
	return s != ""
}

func hostName(s string) bool {
	for _, c := range []byte(s) {
		if !(c == '.' || c == '-' || '0' <= c && c <= '9' || 'a' <= c|0x20 && c|0x20 <= 'z') {
			return false
		}
	}
	return s != "" && s[0] != '.'
}

func digits(s string) bool {
	for _, c := range s {
		if c < '0' || c > '9' {
			return false
		}
	}
	return s != ""
}

func (id Identity) check() error {
	if !digits(id.IMSI) || len(id.IMSI) < 6 || len(id.IMSI) > 15 {
		return errors.New("IMSI 格式不对")
	}
	if !digits(id.IMEI) || len(id.IMEI) < 14 {
		return errors.New("IMEI 格式不对")
	}
	if id.MNCLen != 0 && id.MNCLen != 2 && id.MNCLen != 3 {
		return errors.New("MNC 只能是 2 位或 3 位")
	}
	return nil
}

func (id Identity) mncLen() int {
	if id.MNCLen == 3 {
		return 3
	}
	return 2
}

// Domain is the home network domain: the ISIM's, or derived from the IMSI
// (TS 23.003 13.2).
func (id Identity) Domain() string {
	if id.Home != "" {
		return id.Home
	}
	if len(id.IMSI) < 3+id.mncLen() {
		return ""
	}
	mcc, _ := strconv.Atoi(id.IMSI[:3])
	mnc, _ := strconv.Atoi(id.IMSI[3 : 3+id.mncLen()])
	return fmt.Sprintf("ims.mnc%03d.mcc%03d.3gppnetwork.org", mnc, mcc)
}

// IMPI is the private user identity: the ISIM's, or derived from the IMSI.
func (id Identity) IMPI() string {
	if id.Private != "" {
		return id.Private
	}
	return id.IMSI + "@" + id.Domain()
}

// IMPU is the public user identity to register: the ISIM's, or the
// temporary one derived from the IMSI.
func (id Identity) IMPU() string {
	if id.Public != "" {
		return id.Public
	}
	return "sip:" + id.IMSI + "@" + id.Domain()
}

// Instance is the device's sip.instance URN (TS 23.003 13.8).
func (id Identity) Instance() string {
	if len(id.IMEI) < 14 {
		return ""
	}
	return "urn:gsma:imei:" + id.IMEI[:8] + "-" + id.IMEI[8:14] + "-0"
}
