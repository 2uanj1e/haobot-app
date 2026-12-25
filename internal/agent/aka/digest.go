package aka

import (
	"crypto/md5"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"strings"
)

// ParseNonce splits an AKAv1-MD5 nonce: base64 of RAND || AUTN || optional
// server data.
func ParseNonce(nonce string) (rand, autn [16]byte, err error) {
	b, err := base64.StdEncoding.DecodeString(strings.TrimSpace(nonce))
	if err != nil {
		b, err = base64.RawStdEncoding.DecodeString(strings.TrimRight(strings.TrimSpace(nonce), "="))
	}
	if err != nil {
		return rand, autn, errors.New("鉴权随机数不是 base64")
	}
	if len(b) < 32 {
		return rand, autn, errors.New("鉴权随机数太短")
	}
	copy(rand[:], b[:16])
	copy(autn[:], b[16:32])
	return rand, autn, nil
}

// DigestInput is everything one HTTP digest response is computed from. For
// AKAv1-MD5 the password is RES (RFC 3310), or empty when sending AUTS.
type DigestInput struct {
	Username, Realm, Nonce, URI, Method string
	Qop, NC, CNonce                     string
	Password                            []byte
}

// DigestResponse computes the RFC 2617 MD5 response. Without qop the nc and
// cnonce fields are not used.
func DigestResponse(in DigestInput) string {
	sum := func(parts ...[]byte) string {
		h := md5.New()
		for i, p := range parts {
			if i > 0 {
				h.Write([]byte(":"))
			}
			h.Write(p)
		}
		return hex.EncodeToString(h.Sum(nil))
	}
	ha1 := sum([]byte(in.Username), []byte(in.Realm), in.Password)
	ha2 := sum([]byte(in.Method), []byte(in.URI))
	if in.Qop == "" {
		return sum([]byte(ha1), []byte(in.Nonce), []byte(ha2))
	}
	return sum([]byte(ha1), []byte(in.Nonce), []byte(in.NC), []byte(in.CNonce), []byte(in.Qop), []byte(ha2))
}
