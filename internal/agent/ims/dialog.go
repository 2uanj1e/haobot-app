package ims

import (
	"errors"
	"strings"

	"github.com/emiago/sipgo/sip"

	"github.com/f0rmatting/haobot/internal/agent/sipnet"
)

// dialURI is the Request-URI for a number: tel:+… for international
// numbers, else tel:<number>;phone-context=<home domain> (TS 24.229
// 5.1.2A.1.5).
func dialURI(number, domain string) (sip.Uri, error) {
	n := strings.NewReplacer(" ", "", "-", "").Replace(number)
	digits := strings.TrimPrefix(n, "+")
	if digits == "" || strings.Trim(digits, "0123456789*#") != "" {
		return sip.Uri{}, errors.New("号码格式不对")
	}
	s := "tel:" + n
	if !strings.HasPrefix(n, "+") {
		s += ";phone-context=" + domain
	}
	var uri sip.Uri
	err := sip.ParseUri(s, &uri)
	return uri, err
}

// uriNumber is the number in a tel: or sip: URI, without parameters.
func uriNumber(u sip.Uri) string {
	if strings.EqualFold(u.Scheme, "tel") {
		n, _, _ := strings.Cut(u.Raw(), ";")
		return n
	}
	return u.User
}

// callerNumber is who is calling: the network's P-Asserted-Identity,
// preferring a tel: one, else From.
func callerNumber(req *sip.Request) string {
	var ids []sip.Uri
	for _, v := range sipnet.Values(req, "P-Asserted-Identity") {
		if na, err := sipnet.ParseNameAddr(v); err == nil {
			ids = append(ids, na.URI)
		}
	}
	for _, id := range ids {
		if strings.EqualFold(id.Scheme, "tel") {
			return uriNumber(id)
		}
	}
	if len(ids) > 0 {
		return uriNumber(ids[0])
	}
	if f := req.From(); f != nil {
		return uriNumber(f.Address)
	}
	return ""
}
