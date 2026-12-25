package ims

import (
	"bytes"
	"io"
	"mime"
	"mime/multipart"
	"strings"

	"github.com/emiago/sipgo/sip"

	"github.com/f0rmatting/haobot/internal/agent/sipnet"
)

const maxMIMEPartBytes = 1 << 20

func contentTypeHeader(m sip.Message) string {
	if ct := sipnet.Value(m, "Content-Type"); ct != "" {
		return ct
	}
	return sipnet.Value(m, "c")
}

func parseMediaTypeAndBoundary(ct string) (mediaType, boundary string) {
	mt, params, err := mime.ParseMediaType(ct)
	if err == nil {
		return strings.ToLower(mt), params["boundary"]
	}
	// Fallback for carrier IMS unquoted boundaries containing RFC 2045 tspecials
	// such as '=', '/', or ':'.
	parts := strings.Split(ct, ";")
	mediaType = strings.ToLower(strings.TrimSpace(parts[0]))
	for _, seg := range parts[1:] {
		k, v, ok := strings.Cut(seg, "=")
		if !ok || !strings.EqualFold(strings.TrimSpace(k), "boundary") {
			continue
		}
		v = strings.TrimSpace(v)
		if len(v) >= 2 && v[0] == '"' && v[len(v)-1] == '"' {
			v = v[1 : len(v)-1]
		}
		boundary = v
		break
	}
	return mediaType, boundary
}

// sdpBody returns the application/sdp payload inside m, extracting it from a
// multipart/* body (e.g. 3GPP TS 24.615 Call Waiting multipart/mixed containing
// application/sdp and application/vnd.3gpp.cw+xml). When Content-Type is empty,
// the raw body is returned so synthetic messages without Content-Type keep working.
func sdpBody(m sip.Message) []byte {
	body := m.Body()
	if len(body) == 0 {
		return nil
	}
	ct := contentTypeHeader(m)
	if ct == "" {
		return body
	}
	return extractSDP(ct, body, 0)
}

func extractSDP(ct string, body []byte, depth int) []byte {
	if depth > 3 || len(body) == 0 {
		return nil
	}
	mt, boundary := parseMediaTypeAndBoundary(ct)
	if mt == "application/sdp" {
		return body
	}
	if !strings.HasPrefix(mt, "multipart/") || boundary == "" {
		return nil
	}
	mr := multipart.NewReader(bytes.NewReader(body), boundary)
	for {
		part, err := mr.NextPart()
		if err != nil {
			return nil
		}
		pb, readErr := io.ReadAll(io.LimitReader(part, maxMIMEPartBytes))
		partCT := part.Header.Get("Content-Type")
		part.Close()
		if readErr != nil {
			continue
		}
		if sdp := extractSDP(partCT, pb, depth+1); len(sdp) > 0 {
			return sdp
		}
	}
}

// multipartParts lists the lowercase MIME types of top-level parts when m carries
// a multipart/* Content-Type.
func multipartParts(m sip.Message) []string {
	body := m.Body()
	if len(body) == 0 {
		return nil
	}
	mt, boundary := parseMediaTypeAndBoundary(contentTypeHeader(m))
	if !strings.HasPrefix(mt, "multipart/") || boundary == "" {
		return nil
	}
	var types []string
	mr := multipart.NewReader(bytes.NewReader(body), boundary)
	for {
		part, err := mr.NextPart()
		if err != nil {
			break
		}
		pct := part.Header.Get("Content-Type")
		pmt, _ := parseMediaTypeAndBoundary(pct)
		part.Close()
		if pmt != "" {
			types = append(types, pmt)
		} else {
			types = append(types, "?")
		}
	}
	return types
}
