package ims

// Summaries of registration, SMS and call signalling for the log, so a 24-hour
// trial on a real network can be read without the SIP messages themselves,
// which carry the IMSI, numbers, addresses, the AKA nonce and what the short
// messages say.

import (
	"context"
	"encoding/xml"
	"log/slog"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/emiago/sipgo/sip"

	"github.com/f0rmatting/haobot/internal/agent/sipnet"
)

// summarize describes m in one line from a fixed list of headers: the
// method, or the status code and reason, then only what the list allows,
// its free text through clean. Everything else, From, To, Contact addresses, Call-ID, Via and
// P-Access-Network-Info among them, is left out. The caller adds the
// direction.
func summarize(m sip.Message, clean func(string) string) string {
	var parts []string
	add := func(s string) { parts = append(parts, s) }
	switch v := m.(type) {
	case *sip.Request:
		add(clean(string(v.Method)))
	case *sip.Response:
		add(strconv.Itoa(v.StatusCode) + " " + freeText(v.Reason, clean))
	default:
		return "?"
	}
	if e := sipnet.Value(m, "Expires"); e != "" {
		add("Expires " + digitsOr(e))
	}
	var contactExpires []string
	for _, c := range sipnet.Values(m, "Contact") {
		if na, err := sipnet.ParseNameAddr(c); err == nil {
			if e, ok := na.Param("expires"); ok {
				contactExpires = append(contactExpires, digitsOr(e))
			}
		}
	}
	if len(contactExpires) > 0 {
		add("Contact expires " + strings.Join(contactExpires, "/"))
	}
	for _, name := range []string{"Security-Client", "Security-Server", "Security-Verify"} {
		if groups := securityGroups(m, name, clean); groups != "" {
			add(name + " " + groups)
		}
	}
	if h := m.GetHeaders("WWW-Authenticate"); len(h) > 0 {
		add("WWW-Authenticate " + challengeSummary(h[0].Value(), clean))
	}
	if h := m.GetHeaders("Authorization"); len(h) > 0 {
		add("Authorization " + credentials(h[0].Value()))
	}
	for _, name := range []string{"P-Associated-URI", "Service-Route", "Path"} {
		if n := len(sipnet.Values(m, name)); n > 0 {
			add(name + " " + strconv.Itoa(n) + " 条")
		}
	}
	for _, name := range []string{"Require", "Supported", "Retry-After", "Event", "Subscription-State", "Warning", "Reason", "Content-Transfer-Encoding"} {
		var values []string
		headers := m.GetHeaders(name)
		if name == "Supported" {
			headers = append(headers, m.GetHeaders("k")...) // its short form
		}
		for _, h := range headers {
			values = append(values, strings.TrimSpace(h.Value()))
		}
		if len(values) > 0 {
			text := strings.Join(values, ", ")
			if name == "Warning" || name == "Reason" {
				text = freeText(text, clean)
			} else {
				text = clean(text)
			}
			add(name + " " + text)
		}
	}
	call := callSummary(m, clean)
	parts = append(parts, call...)
	if r, ok := m.(*sip.Response); ok && r.StatusCode >= 300 && r.StatusCode != 401 {
		if names := headerNames(r.Headers(), clean); names != "" {
			add("另有头 " + names)
		}
		if n := len(r.Body()); n > 0 && call == nil {
			add("正文 " + strconv.Itoa(n) + " 字节")
		}
	}
	if r, ok := m.(*sip.Request); ok && r.Method == sip.NOTIFY && len(r.Body()) > 0 {
		add(reginfoSummary(r.Body(), clean))
	}
	if r, ok := m.(*sip.Request); ok && r.Method == sip.MESSAGE {
		add("P-Asserted-Identity " + strconv.Itoa(len(sipnet.Values(r, "P-Asserted-Identity"))) + " 条")
		add("Content-Type " + clean(bodyType(r)))
		body := "正文 " + strconv.Itoa(len(r.Body())) + " 字节"
		if bodyType(r) == smsType {
			body += "，" + rpSummary(r.Body())
		}
		add(body)
	}
	return strings.Join(parts, "；")
}

// headerNames names the headers the summary does not show: in a refusal
// they may say why the network refused. Only names: their values may identify
// the subscriber.
func headerNames(headers []sip.Header, clean func(string) string) string {
	usual := []string{
		"via", "from", "to", "call-id", "cseq", "content-length", "contact", "expires",
		"require", "supported", "retry-after", "warning", "reason", "record-route", "route",
		"k", "session-expires", "x", "p-early-media", "content-type", "max-forwards",
	}
	var names []string
	for _, h := range headers {
		if n := h.Name(); !slices.Contains(usual, strings.ToLower(n)) && !slices.Contains(names, n) {
			names = append(names, n)
		}
	}
	return clean(strings.Join(names, "/"))
}

// securityGroups keeps alg, ealg and q of each mechanism in a Security-*
// header.
func securityGroups(m sip.Message, name string, clean func(string) string) string {
	var groups []string
	for _, item := range sipnet.Values(m, name) {
		_, params, _ := strings.Cut(item, ";")
		p := sipnet.HeaderParams(params)
		var kept []string
		for _, key := range []string{"alg", "ealg", "q"} {
			if v, ok := p.Get(key); ok {
				kept = append(kept, key+"="+clean(sipnet.Unquote(v)))
			}
		}
		groups = append(groups, strings.Join(kept, " "))
	}
	return strings.Join(groups, " | ")
}

// digestParam is one parameter of a Digest challenge or credentials.
var digestParam = regexp.MustCompile(`(?i)\b(algorithm|nonce|response|auts)\s*=\s*("[^"]*"|[^,\s]*)`)

func digestParams(v string) map[string]string {
	out := map[string]string{}
	for _, m := range digestParam.FindAllStringSubmatch(v, -1) {
		out[strings.ToLower(m[1])] = strings.Trim(m[2], `"`)
	}
	return out
}

// challengeSummary keeps the algorithm of a WWW-Authenticate and whether it
// carries a nonce.
func challengeSummary(v string, clean func(string) string) string {
	p := digestParams(v)
	out := "algorithm=" + clean(p["algorithm"])
	if p["nonce"] != "" {
		out += "，nonce 有"
	} else {
		out += "，nonce 无"
	}
	return out
}

// credentials says what kind of Authorization it is: the empty one of a
// first REGISTER, an answer to a challenge, or a resynchronisation.
func credentials(v string) string {
	p := digestParams(v)
	switch {
	case p["auts"] != "":
		return "带 auts"
	case p["response"] == "" || p["nonce"] == "":
		return "空"
	}
	return "有应答"
}

// reginfoSummary counts the registrations of a reg-event NOTIFY and lists
// the states in it.
func reginfoSummary(body []byte, clean func(string) string) string {
	var info reginfo
	if err := xml.Unmarshal(body, &info); err != nil {
		return "正文读不懂"
	}
	var states []string
	for _, r := range info.Registrations {
		states = append(states, clean(r.State))
		for _, c := range r.Contacts {
			states = append(states, clean(c.State))
		}
	}
	slices.Sort(states)
	states = slices.Compact(states)
	return "registration " + strconv.Itoa(len(info.Registrations)) + " 条，state " + strings.Join(states, "/")
}

var (
	maskURI    = regexp.MustCompile(`(?i)\b(sips?|tel):[^@;>,\s"]*`)
	maskHost   = regexp.MustCompile(`@[0-9A-Za-z.-]+`)
	maskIPv6   = regexp.MustCompile(`\[?[0-9A-Fa-f]{0,4}(:[0-9A-Fa-f]{0,4}){2,7}\]?`)
	maskIPv4   = regexp.MustCompile(`\b\d{1,3}(\.\d{1,3}){3}\b`)
	maskRuns   = regexp.MustCompile(`…{2,}`)
	maskDigits = regexp.MustCompile(`\d{6,}`)
)

// mask takes URIs' user parts, the host after an @ (an ISIM's home domain
// can name the province), IP addresses and runs of 6 or more digits out of
// free text. IPv4 goes first, so an IPv4-mapped IPv6 address goes
// whole.
func mask(s string) string {
	s = maskURI.ReplaceAllString(s, "$1:…")
	s = maskHost.ReplaceAllString(s, "@…")
	s = maskIPv4.ReplaceAllString(s, "…")
	s = maskIPv6.ReplaceAllString(s, "…")
	s = maskDigits.ReplaceAllString(s, "…")
	return maskRuns.ReplaceAllString(s, "…") // ::ffff:… is one address
}

var (
	warnAgent  = regexp.MustCompile(`\b\d{3} [0-9A-Za-z-]+\.[^\s"]+`)
	maskNames  = regexp.MustCompile(`\b[0-9A-Za-z_-]*[A-Za-z][0-9A-Za-z_-]*(?:\.[0-9A-Za-z_-]+){2,}`)
	maskSpaced = regexp.MustCompile(`\+?\d(?:[ .-]?\d){6,}|\+?\d+-…`)
	// causeCodes are what a Huawei core adds to a Reason of its own.
	causeCodes = regexp.MustCompile(`\breasoncode=0x[0-9A-Fa-f]{8}\b|\badd-info=[0-9A-Fa-f]{4}(?:\.[0-9A-Fa-f]{4}){2}\b`)
)

// freeText cleans the text a network adds to a refusal and then takes out
// what mask leaves: numbers written in groups, and host names, which can
// name the city; of the node in a Warning the first label stays. So do cause
// codes.
func freeText(s string, clean func(string) string) string {
	var out strings.Builder
	at := 0
	for _, code := range causeCodes.FindAllStringIndex(s, -1) {
		out.WriteString(maskGroups(clean(s[at:code[0]])))
		out.WriteString(s[code[0]:code[1]])
		at = code[1]
	}
	out.WriteString(maskGroups(clean(s[at:])))
	return out.String()
}

func maskGroups(s string) string {
	s = warnAgent.ReplaceAllStringFunc(s, func(m string) string {
		code, host, _ := strings.Cut(m, " ")
		host, _, _ = strings.Cut(host, ".")
		if host[0] <= '9' {
			host = "" // may be an address
		} else {
			host += "."
		}
		return code + " " + host + "…"
	})
	s = maskNames.ReplaceAllString(s, "…")
	return maskSpaced.ReplaceAllString(s, "…")
}

// Redact is what the summaries do to free text: URIs' user parts, hosts
// after an @, IP addresses and runs of 6 or more digits are masked.
func Redact(s string) string { return mask(s) }

// maskedErrs cleans the err and reason attributes of a UA's log records.
type maskedErrs struct {
	next  slog.Handler
	clean func(string) string
}

func (h maskedErrs) Enabled(ctx context.Context, l slog.Level) bool { return h.next.Enabled(ctx, l) }

func (h maskedErrs) Handle(ctx context.Context, r slog.Record) error {
	out := slog.NewRecord(r.Time, r.Level, r.Message, r.PC)
	r.Attrs(func(a slog.Attr) bool {
		out.AddAttrs(h.maskAttr(a))
		return true
	})
	return h.next.Handle(ctx, out)
}

func (h maskedErrs) WithAttrs(attrs []slog.Attr) slog.Handler {
	masked := make([]slog.Attr, len(attrs))
	for i, a := range attrs {
		masked[i] = h.maskAttr(a)
	}
	return maskedErrs{h.next.WithAttrs(masked), h.clean}
}

func (h maskedErrs) WithGroup(name string) slog.Handler {
	return maskedErrs{h.next.WithGroup(name), h.clean}
}

func (h maskedErrs) maskAttr(a slog.Attr) slog.Attr {
	if a.Key != "err" && a.Key != "error" && a.Key != "reason" {
		return a
	}
	return slog.String(a.Key, freeText(a.Value.String(), h.clean)) // may be the network's words
}

// digitsOr returns s when it is a plain number of at most 9 digits, else
// "?".
func digitsOr(s string) string {
	s = strings.TrimSpace(s)
	if s == "" || len(s) > 9 || strings.Trim(s, "0123456789") != "" {
		return "?"
	}
	return s
}
