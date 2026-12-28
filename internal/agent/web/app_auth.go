package web

import (
	"context"
	"crypto/subtle"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/f0rmatting/haobot/internal/agent/store"
)

const pairingTTL = 10 * time.Minute

type pairing struct {
	mu      sync.Mutex
	code    string
	expires time.Time
}

func (p *pairing) start(now time.Time) (code string, expires time.Time, err error) {
	token, err := newToken()
	if err != nil {
		return "", time.Time{}, err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.code, p.expires = token[:32], now.Add(pairingTTL)
	return p.code, p.expires, nil
}

func (p *pairing) use(code string, now time.Time) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.code == "" || !now.Before(p.expires) || subtle.ConstantTimeCompare([]byte(p.code), []byte(code)) != 1 {
		return false
	}
	p.code = ""
	return true
}

// A Bearer scheme always selects phone authentication, even when the credential is empty.
func bearerToken(r *http.Request) (string, bool) {
	for _, header := range r.Header.Values("Authorization") {
		header = strings.TrimSpace(header)
		scheme, token := header, ""
		if i := strings.IndexAny(header, " \t"); i >= 0 {
			scheme, token = header[:i], header[i+1:]
		}
		if strings.EqualFold(scheme, "Bearer") {
			return strings.TrimSpace(token), true
		}
	}
	return "", false
}

var appRoutes = map[string]bool{
	"POST /api/devices/{id}/call/dial-status":    true,
	"POST /api/devices/{id}/call/queue/replay":   true,
	"POST /api/devices/{id}/call/queue":          true,
	"POST /api/devices/{id}/call/redial":         true,
	"POST /api/devices/{id}/call/dial":           true,
	"POST /api/devices/{id}/call/answer":         true,
	"POST /api/devices/{id}/call/hold":           true,
	"POST /api/devices/{id}/call/hangup":         true,
	"POST /api/devices/{id}/call/dtmf":           true,
	"POST /api/devices/{id}/call/assistant":      true,
	"POST /api/devices/{id}/call/assistant/skip": true,
	"POST /api/devices/{id}/call/takeover":       true,
	"POST /api/devices/{id}/call/decline":        true,
	"GET /api/devices/{id}/call/audio":           true,
	"GET /api/settings/recordings":               true,
	"GET /api/settings/calls":                    true,
	"PUT /api/settings/calls":                    true,
	"PUT /api/call-rules/quiet-now":              true,

	"GET /api/status":                     true,
	"GET /api/stream":                     true,
	"GET /api/events":                     true,
	"POST /api/app/unpair":                true,
	"PUT /api/app/push":                   true,
	"GET /api/app/push":                   true,
	"PATCH /api/devices/{id}":             true,
	"GET /api/devices/{id}/forwarding":    true,
	"PUT /api/devices/{id}/forwarding":    true,
	"POST /api/conversations/read":        true,
	"POST /api/conversations/delete":      true,
	"POST /api/messages/send":             true,
	"POST /api/messages/{id}/resend":      true,
	"POST /api/calls/seen":                true,
	"POST /api/calls/delete":              true,
	"GET /api/calls/callbacks":            true,
	"POST /api/calls/{id}/callback-done":  true,
	"GET /api/calls/{id}/recording":       true,
	"GET /api/devices/{id}/assistant":     true,
	"PUT /api/devices/{id}/assistant":     true,
	"PUT /api/devices/{id}/voice-line":    true,
	"PATCH /api/settings/assistant":       true,
	"GET /api/app/messages":               true,
	"GET /api/app/messages/{block}":       true,
	"GET /api/app/calls":                  true,
	"GET /api/app/calls/{block}":          true,
	"GET /api/settings/assistant":         true,
	"GET /api/settings/notify":            true,
	"PUT /api/settings/notify/rules":      true,
	"PUT /api/settings/notify/bark":       true,
	"POST /api/settings/notify/bark/test": true,
	"GET /api/contacts/{id}/avatar":       true,
	"GET /api/yellowpages/logos/{file}":   true,
	"GET /api/yellowpages/orgs/{id}/logo": true,

	"GET /api/messages/{id}/mms/{part}":    true,
	"POST /api/messages/{id}/mms/download": true,
}

type phoneIDKey struct{}

func (s *Server) requirePhone(w http.ResponseWriter, r *http.Request, token string, next http.HandlerFunc) {
	// The app gives deadlines by this clock; the phone's own may be off.
	w.Header().Set("X-Gateway-Time", strconv.FormatInt(time.Now().UnixMilli(), 10))
	phone, err := s.Store.AppDeviceByToken(r.Context(), hashToken(token), time.Now())
	if errors.Is(err, store.ErrNotFound) {
		writeJSON(w, http.StatusUnauthorized, apiError{Error: "这台手机已被移除，请重新扫码", Code: "phone_removed"})
		return
	}
	if err != nil {
		s.serverError(w, err)
		return
	}
	if !appRoutes[r.Pattern] {
		writeError(w, http.StatusForbidden, "手机 App 不能做这个操作")
		return
	}
	next(w, r.WithContext(context.WithValue(r.Context(), phoneIDKey{}, phone.ID)))
}
