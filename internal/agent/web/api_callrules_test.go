package web

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/f0rmatting/haobot/internal/agent/callrules"
	"github.com/f0rmatting/haobot/internal/agent/settings"
	"github.com/f0rmatting/haobot/internal/agent/store"
)

func newRulesServer(t *testing.T) *Server {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "rules.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	srv, err := New(Deps{Store: st, Settings: settings.New(st, nil)})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.AddAppDevice(t.Context(), "iPhone", hashToken("test-phone"), time.Now()); err != nil {
		t.Fatal(err)
	}
	return srv
}

func TestCallsAPIRules(t *testing.T) {
	handler := newRulesServer(t).Handler()
	request := func(method string, cfg *callrules.Config, status int, out any) {
		t.Helper()
		var b bytes.Buffer
		if cfg != nil {
			if err := json.NewEncoder(&b).Encode(cfg); err != nil {
				t.Fatal(err)
			}
		}
		req := httptest.NewRequestWithContext(t.Context(), method, "/api/settings/calls", &b)
		req.Header.Set("Authorization", "Bearer test-phone")
		req.Header.Set("Content-Type", "application/json")
		resp := httptest.NewRecorder()
		handler.ServeHTTP(resp, req)
		if resp.Code != status {
			t.Fatalf("%s: status %d, want %d", method, resp.Code, status)
		}
		if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
			t.Fatal(err)
		}
	}
	cfg := callrules.DefaultConfig()
	var got callrules.Config
	request("GET", nil, 200, &got)
	if !reflect.DeepEqual(got, cfg) {
		t.Fatalf("default: %+v", got)
	}
	cfg.Decline = "hangup"
	cfg.Rules = []callrules.Rule{{Number: "+86 138-0000-1001", Action: callrules.Assistant, Note: "  测试  "}}
	request("PUT", &cfg, 200, &got)
	cfg.Normalize()
	if !reflect.DeepEqual(got, cfg) {
		t.Fatalf("PUT: %+v", got)
	}
	check := func() {
		t.Helper()
		var saved callrules.Config
		request("GET", nil, 200, &saved)
		if !reflect.DeepEqual(saved, cfg) {
			t.Fatalf("GET: %+v", saved)
		}
	}
	check()
	invalid := cfg
	invalid.Quiet.To = "24:00"
	var problem apiError
	request("PUT", &invalid, 422, &problem)
	if problem.Error != "时间要写成 07:00 这样" {
		t.Fatalf("error: %q", problem.Error)
	}
	check()
}

func TestQuietNow(t *testing.T) {
	s := newRulesServer(t)
	var log bytes.Buffer
	s.Log = slog.New(slog.NewTextHandler(&log, nil))
	h := s.Handler()
	const (
		quiet = "/api/call-rules/quiet-now"
		calls = "/api/settings/calls"
		phone = "Bearer test-phone"
		focus = `{"on":true,"source":"focus","until":""}`
	)
	put := func(path, auth, body string, status int) callrules.Config {
		t.Helper()
		req := httptest.NewRequestWithContext(t.Context(), "PUT", path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", auth)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != status {
			t.Fatalf("%s: HTTP %d, want %d", path, w.Code, status)
		}
		var cfg callrules.Config
		if status == 200 {
			if err := json.Unmarshal(w.Body.Bytes(), &cfg); err != nil {
				t.Fatal(err)
			}
			saved, err := settings.New(s.Store, nil).Calls(t.Context())
			if err != nil || !reflect.DeepEqual(saved, cfg) {
				t.Fatalf("saved rules differ from PUT response: %v", err)
			}
		}
		return cfg
	}
	put(quiet, "", focus, 401)
	put(quiet, "Bearer revoked", focus, 401)
	// Ring-time status must use the persisted setting without a phone session.
	ringsSilently := func() bool {
		devices := []deviceJSON{{Calls: []callJSON{{Incoming: true, State: "incoming"}}}}
		s.callDecisions(httptest.NewRequestWithContext(t.Context(), "GET", "/api/status", nil), devices)
		return devices[0].Calls[0].Silent
	}
	before := time.Now()
	cfg := put(quiet, phone, focus, 200)
	until, err := time.Parse(time.RFC3339, cfg.Quiet.Until)
	if err != nil || until.Before(before.Add(16*time.Hour)) || until.After(time.Now().Add(16*time.Hour)) ||
		cfg.Quiet.Source != "focus" || cfg.Quiet.Override != "on" || !cfg.Decide("", before).Quiet || cfg.Decide("", until).Quiet {
		t.Fatalf("wrong safety deadline: %+v", cfg.Quiet)
	}
	if !ringsSilently() {
		t.Fatal("gateway status ignored the Focus override")
	}
	for _, body := range []string{
		`{"on":true}`, `{"source":"manual"}`, `{"source":"focus","on":null}`,
		`{"on":false,"source":"other"}`, `{"on":true,"source":"focus","until":"tomorrow"}`,
		`{"on":false,"source":"manual","until":"bad"}`,
	} {
		put(quiet, phone, body, 422)
	}
	put(quiet, phone, `{"on":"false","source":"manual"}`, 400)
	put(calls, phone, `{"quiet":{"from":"23:00","to":"07:00","override":"off"},"decline":"hangup"}`, 422)
	put(calls, phone, `{"quiet":{"from":"23:00","to":"07:00","override":"on","source":"other"},"decline":"hangup"}`, 422)
	// Existing clients omit the new fields. Saving a schedule must not cancel Focus.
	legacy := put(calls, phone, `{"rules":[{"number":"13800001001","action":"ring"}],"quiet":{"enabled":true,"from":"13:00","to":"15:00"},"decline":"hangup"}`, 200)
	if legacy.Quiet.Source != "focus" || legacy.Quiet.Until != cfg.Quiet.Until || legacy.Quiet.Override != "on" {
		t.Fatal("lost override during validation or legacy PUT")
	}
	off := put(quiet, phone, `{"on":false,"source":"focus"}`, 200)
	legacy.Quiet.Override, legacy.Quiet.Until, legacy.Quiet.Source = "", "", ""
	if !reflect.DeepEqual(legacy, off) {
		t.Fatal("Focus off should clear only the override")
	}
	manual := put(quiet, phone, `{"on":true,"source":"manual"}`, 200)
	if manual.Quiet.Source != "manual" || manual.Quiet.Until != "" || manual.Quiet.Override != "on" {
		t.Fatalf("manual: %+v", manual.Quiet)
	}
	explicit := put(quiet, phone, `{"on":true,"source":"focus","until":"2099-01-01T23:00:00+08:00"}`, 200)
	if explicit.Quiet.Until != "2099-01-01T23:00:00+08:00" {
		t.Fatal("explicit deadline lost")
	}
	full := put(calls, phone, `{"quiet":{"from":"23:00","to":"07:00","override":"on"},"decline":"assistant"}`, 200)
	if full.Quiet.Source != "manual" || full.Quiet.Until != "" {
		t.Fatalf("full settings PUT: %+v", full.Quiet)
	}
	cleared := put(calls, phone, `{"quiet":{"from":"23:00","to":"07:00","override":""},"decline":"assistant"}`, 200)
	if cleared.Quiet != callrules.DefaultConfig().Quiet || ringsSilently() {
		t.Fatalf("explicit reset: %+v", cleared.Quiet)
	}
	if log.Len() == 0 || strings.Contains(log.String(), "13800001001") {
		t.Fatal("expected quiet-mode logs without phone numbers")
	}
}
