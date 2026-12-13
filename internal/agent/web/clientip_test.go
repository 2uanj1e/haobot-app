package web

import (
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/f0rmatting/haobot/internal/agent/store"
)

func TestClientIP(t *testing.T) {
	const proxies = "192.0.2.7, 10.0.0.0/24, 2001:db8:1::/64, 2001:db8:2::1"
	for _, tc := range []struct {
		name, trusted, remote, real string
		xff                         []string
		want                        string
	}{
		{"default", "", "192.0.2.7:80", "203.0.113.9", []string{"203.0.113.8"}, "192.0.2.7"},
		{"untrusted", proxies, "192.0.2.8:80", "203.0.113.9", []string{"203.0.113.8"}, "192.0.2.8"},
		{"real first", proxies, "192.0.2.7:80", " 203.0.113.9 ", []string{"203.0.113.8"}, "203.0.113.9"},
		{"real may be trusted", proxies, "10.0.0.3:80", "192.0.2.7", nil, "192.0.2.7"},
		{"multihop", proxies, "192.0.2.7:80", "", []string{"203.0.113.1, 203.0.113.8, 10.0.0.6"}, "203.0.113.8"},
		{"multiple lines", proxies, "192.0.2.7:80", "bad", []string{"203.0.113.1", "203.0.113.8, bad, 10.0.0.9"}, "203.0.113.8"},
		{"ipv6 subnet", proxies, "[2001:db8:1::a]:80", "", []string{"2001:0db8::a, 2001:db8:2::1"}, "2001:db8::a"},
		{"ipv6 host", proxies, "[2001:db8:2::1]:80", "2001:0db8::b", nil, "2001:db8::b"},
		{"mapped v4", proxies, "[::ffff:192.0.2.7]:80", "::ffff:203.0.113.8", nil, "203.0.113.8"},
		{"no headers", proxies, "192.0.2.7:80", "", nil, "192.0.2.7"},
		{"all trusted or invalid", proxies, "10.0.0.9:80", "203.0.113.8:80", []string{"192.0.2.7, unknown, , 10.0.0.1"}, "10.0.0.9"},
		{"bare peer", proxies, "192.0.2.7", "203.0.113.9", nil, "203.0.113.9"},
		{"invalid peer", proxies, "bad-address", "203.0.113.9", nil, "bad-address"},
		{"default preserves spelling", "", "[2001:0db8::1]:80", "", nil, "2001:0db8::1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			trusted, err := ParseTrustedProxies(tc.trusted)
			if err != nil {
				t.Fatal(err)
			}
			s := &Server{Deps: Deps{TrustedProxies: trusted}}
			r := httptest.NewRequest(http.MethodGet, "/", nil)
			r.RemoteAddr = tc.remote
			r.Header.Set("X-Real-IP", tc.real)
			for _, line := range tc.xff {
				r.Header.Add("X-Forwarded-For", line)
			}
			if got := s.clientIP(r); got != tc.want {
				t.Errorf("clientIP = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestInvalidTrustedProxies(t *testing.T) {
	for _, value := range []string{"192.0.2.7,example.org", "10.0.0.0/33", "192.0.2.7,", "192.0.2.7:80"} {
		if _, err := ParseTrustedProxies(value); err == nil {
			t.Errorf("accepted invalid -trusted-proxy %q", value)
		}
	}
}

func TestTrustedProxyLoginLockout(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "web.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	if err := SetPassword(t.Context(), st, "correct-horse"); err != nil {
		t.Fatal(err)
	}
	proxies, err := ParseTrustedProxies("192.0.2.7")
	if err != nil {
		t.Fatal(err)
	}
	s, err := New(Deps{TrustedProxies: proxies, Store: st, Log: slog.Default()})
	if err != nil {
		t.Fatal(err)
	}
	handler := s.Handler()
	login := func(client, body string, want int) {
		t.Helper()
		r := httptest.NewRequest(http.MethodPost, "/api/login", strings.NewReader(body))
		r.RemoteAddr = "192.0.2.7:12345"
		r.Header.Set("X-Real-IP", client)
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("login from %s returned %d, want %d", client, w.Code, want)
		}
	}
	for range maxLoginFailures {
		login("203.0.113.1", `{"password":"wrong"}`, http.StatusUnauthorized)
	}
	login("203.0.113.1", `{"password":"correct-horse"}`, http.StatusTooManyRequests)
	login("203.0.113.2", `{"password":"correct-horse"}`, http.StatusOK)
}
