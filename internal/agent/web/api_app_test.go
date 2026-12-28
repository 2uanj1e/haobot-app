package web

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/f0rmatting/haobot/internal/agent/assistant"
	"github.com/f0rmatting/haobot/internal/agent/store"
)

func TestPairingCode(t *testing.T) {
	var p pairing
	now := time.Now()
	if p.use("", now) {
		t.Fatal("还没有配对码时，空码不该通过")
	}
	old, _, err := p.start(now)
	if err != nil {
		t.Fatal(err)
	}
	code, expires, err := p.start(now)
	if err != nil || !expires.Equal(now.Add(10*time.Minute)) {
		t.Fatal("配对码有效期应为 10 分钟", err)
	}
	if _, err := hex.DecodeString(code); err != nil || len(code) != 32 || p.use(old, now) {
		t.Fatal("新码应为 32 位十六进制，旧码应当作废")
	}
	if p.use(code, now.Add(pairingTTL+time.Second)) {
		t.Fatal("过期的码不该能用")
	}
	code, _, err = p.start(now)
	if err != nil || !p.use(code, now) || p.use(code, now) {
		t.Fatal("码应当正好能用一次", err)
	}

	code, _, err = p.start(now)
	if err != nil {
		t.Fatal(err)
	}
	results := make(chan bool)
	for range 8 {
		go func() { results <- p.use(code, now) }()
	}
	var claimed int
	for range 8 {
		if <-results {
			claimed++
		}
	}
	if claimed != 1 {
		t.Fatalf("并发兑换成功 %d 次", claimed)
	}
}

func startTestPairing(t *testing.T, e *testEnv) string {
	t.Helper()
	var result struct {
		Code      string
		ExpiresAt time.Time
	}
	before := time.Now()
	if status := e.call(t, "POST", "/api/app/pairing", nil, &result); status != 200 {
		t.Fatalf("create pairing: HTTP %d", status)
	}
	if len(result.Code) != 32 || result.ExpiresAt.Before(before.Add(10*time.Minute)) ||
		result.ExpiresAt.After(time.Now().Add(10*time.Minute)) {
		t.Fatal("invalid code length or expiry")
	}
	return result.Code
}

func claimTestPhone(t *testing.T, e *testEnv, code, name string) string {
	t.Helper()
	phone := *e
	phone.client = e.ts.Client() // The test server client has no browser cookie jar.
	var result struct{ Token string }
	status := phone.call(t, "POST", "/api/app/pair", map[string]string{"code": code, "name": name}, &result)
	if _, err := hex.DecodeString(result.Token); status != 200 || len(result.Token) != 64 || err != nil {
		t.Fatalf("pair: HTTP %d, token length %d", status, len(result.Token))
	}
	return result.Token
}

// appCall checks HTTP responses without reading an open-ended event stream.
func appCall(t *testing.T, client *http.Client, origin, route, authorization string) (int, string) {
	t.Helper()
	method, path, _ := strings.Cut(route, " ")
	var body io.Reader
	if method != "GET" {
		body = strings.NewReader("{}")
	}
	ctx := t.Context()
	if path == "/api/stream" {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, time.Second)
		defer cancel()
	}
	req, err := http.NewRequestWithContext(ctx, method, origin+path, body)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", authorization)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var result apiError
	if resp.StatusCode >= 400 {
		if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
			t.Fatalf("%s: HTTP %d, decode: %v", route, resp.StatusCode, err)
		}
	}
	if resp.StatusCode == http.StatusUnauthorized && result.Error == "这台手机已被移除，请重新扫码" && result.Code != "phone_removed" {
		t.Errorf("%s: missing phone_removed code", route)
	}
	return resp.StatusCode, result.Error
}

func TestPairWithoutLogin(t *testing.T) {
	e := newTestEnv(t)
	if status := e.call(t, "POST", "/api/app/pairing", nil, nil); status != 401 {
		t.Fatalf("anonymous create pairing: HTTP %d", status)
	}
	e.login(t)
	code := startTestPairing(t, e)
	phone := *e
	phone.client = e.ts.Client()
	for range 20 {
		if status := phone.call(t, "POST", "/api/app/pair", map[string]string{"code": "made-up"}, nil); status != 403 {
			t.Fatalf("invalid pairing code: HTTP %d", status)
		}
	}
	token := claimTestPhone(t, e, code, "  "+strings.Repeat("甲", 41)+"  ")
	if status := phone.call(t, "POST", "/api/app/pair", map[string]string{"code": code}, nil); status != 403 {
		t.Fatalf("replay: HTTP %d", status)
	}
	if _, err := e.store.AppDeviceByToken(t.Context(), token, time.Now()); !errors.Is(err, store.ErrNotFound) {
		t.Fatal("raw token matched a stored hash or lookup failed")
	}
	d, err := e.store.AppDeviceByToken(t.Context(), hashToken(token), time.Now())
	if err != nil || d.Name != strings.Repeat("甲", 40) {
		t.Fatal("hashed token or normalized phone name missing", err)
	}
}

func TestPhoneAccess(t *testing.T) {
	e := newTestEnv(t)
	e.login(t)
	auth := "Bearer " + claimTestPhone(t, e, startTestPairing(t, e), "")
	for _, path := range []string{"/api/status", "/api/calls/callbacks", "/api/settings/notify"} {
		if status, _ := appCall(t, e.ts.Client(), e.ts.URL, "GET "+path, auth); status != 200 {
			t.Errorf("GET %s: HTTP %d", path, status)
		}
	}
	for _, route := range []string{
		"POST /api/devices/0/console", "POST /api/devices/0/reboot", "POST /api/devices/0/radio",
		"POST /api/devices/0/sim/pin",
		"PUT /api/settings/password", "PUT /api/settings/assistant", "POST /api/app/pairing",
		"GET /api/app/devices", "DELETE /api/app/devices/1",
	} {
		status, msg := appCall(t, e.ts.Client(), e.ts.URL, route, auth)
		if status != 403 || msg != "手机 App 不能做这个操作" {
			t.Errorf("%s: HTTP %d or wrong error message", route, status)
		}
	}

	for _, tc := range []struct {
		header string
		status int
	}{
		{auth, 403}, {"Bearer ", 401}, {"bEaReR unknown", 401}, {"Basic credentials", 200},
	} {
		// A browser cookie is present even for the empty/unknown Bearer cases.
		status, msg := appCall(t, e.client, e.ts.URL, "GET /api/app/devices", tc.header)
		if status != tc.status || (status == 401 && msg != "这台手机已被移除，请重新扫码") {
			t.Errorf("mixed credentials: HTTP %d, want %d with matching message", status, tc.status)
		}
	}
	if status := e.call(t, "POST", "/api/app/unpair", nil, nil); status != 403 {
		t.Fatalf("browser unpair: HTTP %d", status)
	}
	if err := e.store.Close(); err != nil {
		t.Fatal(err)
	}
	if status, _ := appCall(t, e.ts.Client(), e.ts.URL, "GET /api/app/devices", auth); status != 500 {
		t.Fatalf("authentication storage failure: HTTP %d", status)
	}
}

// The phone's clock may be minutes off. It learns ours from every answer.
func TestPhoneLearnsGatewayTime(t *testing.T) {
	e := newTestEnv(t)
	e.login(t)
	auth := "Bearer " + claimTestPhone(t, e, startTestPairing(t, e), "")
	for path, status := range map[string]int{"/api/status": 200, "/api/stream": 200, "/api/app/devices": 403} {
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		req, err := http.NewRequestWithContext(ctx, "GET", e.ts.URL+path, nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", auth)
		before := time.Now().UnixMilli()
		resp, err := e.ts.Client().Do(req) // the stream answers before its first event
		if err != nil {
			t.Fatal(path, err)
		}
		at, err := strconv.ParseInt(resp.Header.Get("X-Gateway-Time"), 10, 64)
		if resp.StatusCode != status || err != nil || at < before || at > time.Now().UnixMilli() {
			t.Errorf("%s: HTTP %d, gateway time %d, %v", path, resp.StatusCode, at, err)
		}
		resp.Body.Close()
		cancel()
	}
}

func TestPhoneMMSAccess(t *testing.T) {
	s := retentionServer(t)
	ctx, now := t.Context(), time.Now()
	if _, err := s.Store.SaveSegment(ctx, store.Segment{
		PDUHash: "mms", PDU: "p", Sender: "10655", SentAt: now, ReceivedAt: now,
		Total: 1, Seq: 1, Body: "00", Binary: true, Port: 2948, DeviceID: "card",
	}); err != nil {
		t.Fatal(err)
	}
	created, err := s.Store.AssemblePending(ctx, now, time.Hour, func(m *store.Message) {
		m.Kind, m.Binary, m.MMSURL = store.KindMMS, false, "http://mmsc.example/1"
		m.MMSClass = "advertisement"
	})
	if err != nil || len(created) != 1 {
		t.Fatal(created, err)
	}
	id := created[0].ID
	h := s.Handler()
	request := func(method, path string) *httptest.ResponseRecorder {
		req := httptest.NewRequestWithContext(ctx, method, path, nil)
		req.Header.Set("Authorization", "Bearer test-phone")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}
	// The phone reaches the download handler. No modem is attached to this server.
	resp := request("POST", "/api/messages/"+itoa(id)+"/mms/download")
	var problem apiError
	if resp.Code != http.StatusServiceUnavailable || json.Unmarshal(resp.Body.Bytes(), &problem) != nil || problem.Error != "收到这条彩信的设备未连接，无法下载" {
		t.Fatalf("MMS download: HTTP %d, %s", resp.Code, resp.Body)
	}
	const png = "\x89PNG\r\n\x1a\n0000"
	if err := s.Store.SaveMMSContent(ctx, id, "", []store.MMSPart{
		{ContentType: "image/png", Data: []byte(png)},
		{ContentType: "text/plain; charset=utf-8", Text: "物流通知"},
	}); err != nil {
		t.Fatal(err)
	}
	var block struct{ Items []messageJSON }
	resp = request("GET", "/api/app/messages/0")
	if resp.Code != 200 || json.Unmarshal(resp.Body.Bytes(), &block) != nil || len(block.Items) != 1 || len(block.Items[0].MMSParts) != 2 {
		t.Fatalf("MMS block: HTTP %d, %s", resp.Code, resp.Body)
	}
	if m := block.Items[0]; m.MMSClass != "advertisement" || m.MMSParts[1].Text != "物流通知" {
		t.Fatalf("MMS metadata: %s", resp.Body)
	}
	resp = request("GET", block.Items[0].MMSParts[0].URL)
	if resp.Code != 200 || resp.Body.String() != png {
		t.Fatalf("MMS part: HTTP %d, %q", resp.Code, resp.Body)
	}
}

func TestPhoneRoutesExist(t *testing.T) {
	e := newTestEnv(t)
	e.login(t)
	auth := "Bearer " + claimTestPhone(t, e, startTestPairing(t, e), "路线")
	const unpair = "POST /api/app/unpair"
	// A typo can also resolve to another existing route, including a public one.
	want := []string{
		"POST /api/devices/{id}/call/dial-status",
		"POST /api/devices/{id}/call/dial",
		"POST /api/devices/{id}/call/redial",
		"POST /api/devices/{id}/call/queue",
		"POST /api/devices/{id}/call/queue/replay",
		"POST /api/devices/{id}/call/answer",
		"POST /api/devices/{id}/call/hold",
		"POST /api/devices/{id}/call/hangup",
		"POST /api/devices/{id}/call/dtmf",
		"POST /api/devices/{id}/call/assistant",
		"POST /api/devices/{id}/call/assistant/skip",
		"POST /api/devices/{id}/call/takeover",
		"POST /api/devices/{id}/call/decline",
		"GET /api/devices/{id}/call/audio",
		"GET /api/settings/recordings", "GET /api/settings/calls", "PUT /api/settings/calls",
		"PUT /api/call-rules/quiet-now",
		"GET /api/status", "GET /api/stream", "GET /api/events", unpair,
		"PUT /api/app/push", "GET /api/app/push",
		"PATCH /api/devices/{id}", "GET /api/devices/{id}/forwarding", "PUT /api/devices/{id}/forwarding",
		"GET /api/devices/{id}/assistant", "PUT /api/devices/{id}/assistant", "PATCH /api/settings/assistant",
		"PUT /api/devices/{id}/voice-line",
		"GET /api/app/messages", "GET /api/app/messages/{block}", "GET /api/app/calls", "GET /api/app/calls/{block}",
		"POST /api/conversations/read", "POST /api/conversations/delete",
		"POST /api/messages/send", "POST /api/messages/{id}/resend", "GET /api/messages/{id}/mms/{part}",
		"POST /api/messages/{id}/mms/download",
		"POST /api/calls/seen", "POST /api/calls/delete", "GET /api/calls/callbacks",
		"POST /api/calls/{id}/callback-done", "GET /api/calls/{id}/recording",
		"GET /api/settings/assistant", "GET /api/settings/notify", "PUT /api/settings/notify/rules",
		"PUT /api/settings/notify/bark", "POST /api/settings/notify/bark/test",
		"GET /api/contacts/{id}/avatar", "GET /api/yellowpages/logos/{file}", "GET /api/yellowpages/orgs/{id}/logo",
	}
	if len(appRoutes) != len(want) {
		t.Errorf("allowlist has %d routes, want %d", len(appRoutes), len(want))
	}
	for _, route := range want {
		if !appRoutes[route] {
			t.Errorf("missing allowlist entry %s", route)
		}
	}
	var routes []string
	for route := range appRoutes {
		if route != unpair {
			routes = append(routes, route)
		}
	}
	slices.Sort(routes)
	param := regexp.MustCompile(`\{[^}]+\}`)
	for _, route := range append(routes, unpair) {
		t.Run(route, func(t *testing.T) {
			status, msg := appCall(t, e.ts.Client(), e.ts.URL, param.ReplaceAllString(route, "0"), auth)
			if status == 403 || status == 401 || msg == "接口不存在" {
				t.Fatalf("route missing or inaccessible: HTTP %d", status)
			}
			if route == unpair && status != 200 {
				t.Fatalf("unpair: HTTP %d", status)
			}
		})
	}
}

func TestRemovedPhone(t *testing.T) {
	e := newTestEnv(t)
	e.login(t)
	code := startTestPairing(t, e)
	first := claimTestPhone(t, e, code, "   ")
	second := claimTestPhone(t, e, startTestPairing(t, e), "  乙  ")
	var list struct {
		Items []struct {
			ID         int64
			Name       string
			CreatedAt  time.Time
			LastSeenAt time.Time
		}
	}
	if status := e.call(t, "GET", "/api/app/devices", nil, &list); status != 200 || len(list.Items) != 2 {
		t.Fatalf("list: HTTP %d, %d phones", status, len(list.Items))
	}
	var id int64
	for _, d := range list.Items {
		if d.CreatedAt.IsZero() || d.LastSeenAt.Before(d.CreatedAt) {
			t.Fatal("missing phone timestamps")
		}
		if d.Name == "iPhone" {
			id = d.ID
		}
	}
	if id == 0 {
		t.Fatal("default phone name missing")
	}
	path := "/api/app/devices/" + itoa(id)
	if status := e.call(t, "DELETE", path, nil, nil); status != 200 {
		t.Fatalf("remove: HTTP %d", status)
	}
	assertRemoved := func(token string) {
		t.Helper()
		status, msg := appCall(t, e.ts.Client(), e.ts.URL, "GET /api/status", "Bearer "+token)
		if status != 401 || msg != "这台手机已被移除，请重新扫码" {
			t.Fatalf("removed phone: HTTP %d or wrong message", status)
		}
	}
	assertRemoved(first)
	var missing apiError
	if status := e.call(t, "DELETE", path, nil, &missing); status != 404 || missing.Error != "手机不存在" {
		t.Fatalf("remove missing phone: HTTP %d or wrong message", status)
	}
	if status, _ := appCall(t, e.ts.Client(), e.ts.URL, "POST /api/app/unpair", "Bearer "+second); status != 200 {
		t.Fatalf("self-unpair: HTTP %d", status)
	}
	assertRemoved(second)
	events, _, err := e.store.ListEvents(t.Context(), store.EventFilter{Query: "手机 App"}, 10, 0)
	if err != nil || len(events) != 4 {
		t.Fatalf("app audit events: %d, err=%v", len(events), err)
	}
	for i, want := range []string{"手机 App 已移除：乙", "手机 App 已移除：iPhone", "手机 App 已添加：乙", "手机 App 已添加：iPhone"} {
		if events[i].Text != want || events[i].Level != "info" {
			t.Fatalf("unexpected app event %d", i)
		}
	}
}

func TestPasswordChangeKeepsPhones(t *testing.T) {
	e := newTestEnv(t)
	e.login(t)
	token := claimTestPhone(t, e, startTestPairing(t, e), "甲")
	if status := e.call(t, "PUT", "/api/settings/password", map[string]string{"current": "correct-horse", "new": "new-password"}, nil); status != 200 {
		t.Fatalf("password change: HTTP %d", status)
	}
	if status, _ := appCall(t, e.ts.Client(), e.ts.URL, "GET /api/status", "Bearer "+token); status != 200 {
		t.Fatalf("phone after password change: HTTP %d", status)
	}
}

func TestCardAssistantAPI(t *testing.T) {
	e := newTestEnv(t)
	e.login(t)
	for _, id := range []string{"first", "second"} {
		if _, err := e.store.SeeDevice(t.Context(), store.Device{ID: id}, time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	call := func(method, id string, body any, want map[string]bool) {
		t.Helper()
		var raw json.RawMessage
		status := e.call(t, method, "/api/devices/"+id+"/assistant", body, &raw)
		var got map[string]bool
		if status != 200 || json.Unmarshal(raw, &got) != nil || !maps.Equal(got, want) {
			t.Fatalf("%s %s: HTTP %d, got %v, want %v", method, id, status, got, want)
		}
	}
	on, off := map[string]bool{"enabled": true}, map[string]bool{"enabled": false}
	call("GET", "first", nil, on)
	call("PUT", "first", off, map[string]bool{"ok": true})
	call("GET", "first", nil, off)
	call("GET", "second", nil, on)
	raw, err := e.store.Setting(t.Context(), "device.first.assistant")
	if err != nil || raw != "off" {
		t.Fatalf("stored card switch = %q, err=%v", raw, err)
	}
	call("PUT", "first", on, map[string]bool{"ok": true})
	call("GET", "first", nil, on)
	for _, method := range []string{"GET", "PUT"} {
		if status := e.call(t, method, "/api/devices/missing/assistant", nil, nil); status != 404 {
			t.Fatalf("%s unknown card: HTTP %d", method, status)
		}
	}
}

func TestPatchAssistant(t *testing.T) {
	e := newTestEnv(t)
	e.login(t)
	const path = "/api/settings/assistant"
	cfg := assistant.DefaultConfig()
	cfg.URL, cfg.Voice, cfg.Instructions = "wss://original.example.test", "original-voice", "请留言"
	var want assistantSettingsJSON
	testKey := "test-only-value"
	if status := e.call(t, "PUT", path, assistantRequest{Config: cfg, APIKey: &testKey}, &want); status != 200 {
		t.Fatalf("seed settings: HTTP %d", status)
	}
	key := func() string {
		t.Helper()
		raw, err := e.store.Setting(t.Context(), "assistant.api_key")
		if err != nil || raw == "" {
			t.Fatal("missing sealed test key", err)
		}
		return raw
	}
	sealed := key()
	check := func(method string, body any) {
		t.Helper()
		var got assistantSettingsJSON
		if status := e.call(t, method, path, body, &got); status != 200 || !reflect.DeepEqual(got, want) || key() != sealed {
			t.Fatalf("%s assistant: HTTP %d, settings or stored key differ", method, status)
		}
	}
	want.RingDelaySec = 20
	check("PATCH", map[string]int{"ringDelaySec": 20})
	check("GET", nil)
	var failure apiError
	if status := e.call(t, "PATCH", path, map[string]int{"ringDelaySec": 99}, &failure); status != 422 || failure.Error != "响铃等待时间需要在 0 到 60 秒之间" {
		t.Fatalf("invalid patch: HTTP %d, %q", status, failure.Error)
	}
	check("GET", nil)
	check("PATCH", map[string]string{"url": "wss://example.com", "model": "x", "voice": "y", "apiKey": "z"})
	check("GET", nil)
	want.Enabled = true
	check("PATCH", map[string]bool{"enabled": true})
	check("PATCH", map[string]bool{"enabled": true})
	events, total, err := e.store.ListEvents(t.Context(), store.EventFilter{Query: "AI 接听助手"}, 10, 0)
	if err != nil || total != 2 || len(events) != 2 || events[0].Level != "info" || events[0].Text != "AI 接听助手已开启（模型 "+want.Model+"）" {
		t.Fatalf("expected only the initial PUT and one change-of-state event, total=%d err=%v", total, err)
	}
	t.Run("concurrent fields", func(t *testing.T) {
		for field, value := range map[string]any{"ownerName": "小张", "ringDelaySec": 14} {
			t.Run(field, func(t *testing.T) {
				t.Parallel()
				if status := e.call(t, "PATCH", path, map[string]any{field: value}, nil); status != 200 {
					t.Errorf("patch %s: HTTP %d", field, status)
				}
			})
		}
	})
	want.RingDelaySec, want.OwnerName = 14, "小张"
	check("GET", nil)
}
