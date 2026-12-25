package hostvoice

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/f0rmatting/haobot/internal/agent/ims"
	"github.com/f0rmatting/haobot/internal/agent/modem"
	"github.com/f0rmatting/haobot/internal/agent/qmi"
)

// isimLimit bounds reading the ISIM: a dozen short exchanges with the card.
const isimLimit = 15 * time.Second

// isimPause is the wait between tries at an ISIM that cannot be read.
var isimPause = time.Second

// maxKept is how many client ids a line lets the module keep for reading
// the ISIM: they come back only when the module restarts, and a session
// that cannot get one has no data connection.
const maxKept = 3

// ReadISIM reads the SIM's ISIM over the module's QMI port, in three tries
// and for isimLimit at most: a card still busy starting up may refuse the
// first. A try that may have left a client id with the module is the last:
// it has few to give. Call it while no data connection runs on the port.
func ReadISIM(ctx context.Context, link qmi.Link) (qmi.ISIM, error) {
	ctx, cancel := context.WithTimeout(ctx, isimLimit)
	defer cancel()
	for try := 1; ; try++ {
		id, err := qmi.ReadISIM(ctx, link)
		if err == nil || errors.Is(err, qmi.ErrNoISIM) || id.Unreleased != nil || try == 3 {
			return id, err
		}
		select {
		case <-ctx.Done():
			return id, err
		case <-time.After(isimPause):
		}
	}
}

// RegisterAs picks the identities to register with: the ISIM's when the SIM
// has one (TS 24.229 5.1.1.1A), else the ones derived from the IMSI. isim
// and isimErr are what ReadISIM returned. With an ISIM that could not be
// read, or that lacks an identity, it returns the derived ones and an error
// saying so.
func RegisterAs(id modem.Identity, isim qmi.ISIM, isimErr error) (ims.Identity, error) {
	derived := ims.Identity{IMSI: id.IMSI, IMEI: id.IMEI}
	switch {
	case errors.Is(isimErr, qmi.ErrNoISIM):
		return derived, nil
	case isimErr != nil:
		return derived, isimErr
	case isim.IMPI == "" && isim.Domain == "" && len(isim.IMPUs) == 0:
		return derived, nil // an ISIM nobody filled in
	}
	return derived.WithISIM(isim.IMPI, isim.Domain, isim.IMPUs)
}

// DescribeISIM says what the ISIM holds without quoting it, a line per
// file: whose each user part is, and how each domain compares with the one
// the IMSI gives.
func DescribeISIM(id modem.Identity, isim qmi.ISIM) []string {
	home := ims.Identity{IMSI: id.IMSI, IMEI: id.IMEI}.Domain()
	domain := func(d string) string {
		switch d = ims.HostName(d); {
		case d == "":
			return "没有域"
		case strings.EqualFold(d, home):
			return "域和 IMSI 推出的一样"
		}
		return "域和 IMSI 推出的不一样（" + domainShape(d) + "）"
	}
	impi, realm, _ := strings.Cut(isim.IMPI, "@")
	out := make([]string, 0, 3)
	if isim.IMPI == "" {
		out = append(out, "私有身份：空")
	} else {
		out = append(out, "私有身份：用户部分是"+whose(impi, id)+"，"+domain(realm))
	}
	if isim.Domain == "" {
		out = append(out, "归属域：空")
	} else {
		out = append(out, "归属域："+domain(isim.Domain))
	}
	var list []string
	for _, p := range isim.IMPUs {
		scheme, rest, ok := strings.Cut(p, ":")
		scheme = strings.ToLower(scheme)
		if !ok || (scheme != "sip" && scheme != "tel" && scheme != "sips") {
			list = append(list, "看不懂的一条")
			continue
		}
		user, host, hasHost := strings.Cut(rest, "@")
		one := scheme + "（" + whose(user, id)
		if hasHost {
			one += "，" + domain(host)
		}
		list = append(list, one+"）")
	}
	if isim.Skipped > 0 {
		list = append(list, fmt.Sprintf("另有 %d 条读不懂，略过", isim.Skipped))
	}
	if len(list) == 0 {
		return append(out, "公有身份：空")
	}
	return append(out, "公有身份："+strings.Join(list, "、"))
}

// whose names what a user part is, without quoting it.
func whose(user string, id modem.Identity) string {
	user, _, _ = strings.Cut(user, ";")
	bare := func(s string) string { return strings.TrimPrefix(strings.TrimPrefix(s, "+"), "86") }
	switch {
	case user == "":
		return "空的"
	case user == id.IMSI:
		return " IMSI"
	case id.Number != "" && bare(user) == bare(id.Number):
		return "本机号码"
	case digits(strings.TrimPrefix(user, "+"), 1, 32) && id.Number == "":
		return "一串数字（不是 IMSI；模组没报本机号码，没法比）"
	case digits(strings.TrimPrefix(user, "+"), 1, 32):
		return "一串数字（不是 IMSI，也不是模组报的号码）"
	}
	return "别的写法"
}

// domainShape keeps the public parts of an operator's domain and masks the
// other labels, such as a province.
func domainShape(d string) string {
	labels := strings.Split(strings.ToLower(d), ".")
	for i, l := range labels {
		code := len(l) == 6 && (l[:3] == "mnc" || l[:3] == "mcc") && digits(l[3:], 3, 3)
		switch l {
		case "ims", "3gppnetwork", "org", "com", "cn", "net", "chinamobile", "chinaunicom", "chinatelecom":
			continue
		}
		if !code {
			labels[i] = "…"
		}
	}
	return strings.Join(labels, ".")
}

// Scrub takes the SIM's identities out of text shown to people or logged:
// the ISIM's, whole and their user parts alone, with the home domain when it
// is not the public one the IMSI gives, and the module's. Addresses are the
// caller's to mask.
func Scrub(s string, id modem.Identity, as ims.Identity) string {
	words := []string{as.Private, as.Public, id.IMSI, id.IMEI, id.ICCID, id.Number}
	if as.FromISIM() {
		private, realm, _ := strings.Cut(as.Private, "@")
		public, host, _ := strings.Cut(as.Public, "@")
		if _, rest, ok := strings.Cut(public, ":"); ok {
			public = rest
		}
		public, _, _ = strings.Cut(public, ";")
		for _, user := range []string{private, public} {
			if len(user) >= 4 { // a shorter one is no name, and part of many words
				words = append(words, user)
			}
		}
		derived := ims.Identity{IMSI: id.IMSI}.Domain()
		for _, d := range []string{as.Home, realm, ims.HostName(host)} {
			if !strings.EqualFold(d, derived) {
				words = append(words, d)
			}
		}
	}
	for _, w := range words {
		if w != "" {
			s = regexp.MustCompile("(?i)"+regexp.QuoteMeta(w)).ReplaceAllString(s, "…")
		}
	}
	return s
}

// registerAs is the identity this line registers with. What the SIM said
// is kept. With an ISIM that could not be read it is a guess, the IMSI's
// identities, and the ISIM is tried again at the next session, unless that
// has cost the module maxKept client ids.
func (l *line) registerAs(ctx context.Context, id modem.Identity) (as ims.Identity, guess bool) {
	l.mu.Lock()
	as = l.as
	l.mu.Unlock()
	if as.IMSI != "" {
		return as, false
	}
	if l.kept >= maxKept {
		return ims.Identity{IMSI: id.IMSI, IMEI: id.IMEI}, false
	}
	isim, err := ReadISIM(ctx, l.link)
	as, aerr := RegisterAs(id, isim, err)
	guess = err != nil && !errors.Is(err, qmi.ErrNoISIM)
	if !guess {
		l.mu.Lock()
		l.as = as
		l.mu.Unlock()
	}
	if isim.Unreleased != nil {
		l.kept++
		l.log.Warn("读完 ISIM，模组可能还占着一个 QMI 客户端号，重启模组才会清掉", "err", isim.Unreleased)
		if guess && l.kept >= maxKept {
			guess = false // no use in ending the session to read it again
			l.log.Warn("读 ISIM 已经可能占住几个 QMI 客户端号，模组重启以前不再读", "个数", l.kept)
		}
	}
	switch {
	case aerr != nil:
		l.log.Warn("SIM 卡的 ISIM 用不上，用 IMSI 推出的身份登记", "err", ims.Redact(aerr.Error()))
	case as.FromISIM():
		l.log.Info("用 SIM 卡 ISIM 里的身份登记")
	default:
		l.log.Info("SIM 卡没有 ISIM 身份，用 IMSI 推出的登记")
	}
	return as, guess
}
