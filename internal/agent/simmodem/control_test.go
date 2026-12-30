package simmodem_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/f0rmatting/haobot/internal/agent/modem"
	"github.com/f0rmatting/haobot/internal/agent/simmodem"
)

func controlRequest(t *testing.T, handler http.Handler, method, path, body string, status int) []byte {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Host = "127.0.0.1:9082"
	if body != "" {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded") // curl -d
	}
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, req)
	if w.Code != status {
		t.Fatalf("%s %s: status %d, want %d: %s", method, path, w.Code, status, w.Body.String())
	}
	if status == http.StatusOK {
		if ct := w.Header().Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
			t.Fatalf("%s %s: content type %q", method, path, ct)
		}
		if method == "POST" && strings.TrimSpace(w.Body.String()) != `{"ok":true}` {
			t.Fatalf("%s %s: unexpected reply %s", method, path, w.Body.String())
		}
	}
	return w.Body.Bytes()
}

// TestControlOrigin checks that a request carrying Origin cannot change SMS storage.
func TestControlOrigin(t *testing.T) {
	hub := simmodem.NewHub(1)
	handler := simmodem.ControlHandler(hub)
	for _, origin := range []string{"https://example.com", ""} {
		req := httptest.NewRequest("POST", "/devices/sim0/sms", strings.NewReader(`{"from":"10690000","text":"测试"}`))
		req.Host = "127.0.0.1:9082"
		req.Header.Set("Content-Type", "text/plain")
		req.Header.Set("Origin", origin)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		if stored := hub.Device("sim0").Stored(); w.Code != http.StatusForbidden || stored != 0 {
			t.Fatalf("Origin %q: status %d, stored %d; want 403, 0", origin, w.Code, stored)
		}
	}
}

// TestControlHost checks the allowed HTTP authorities with and without ports.
func TestControlHost(t *testing.T) {
	handler := simmodem.ControlHandler(simmodem.NewHub(1))
	for _, tc := range []struct {
		host string
		want int
	}{
		{"evil.example:9082", 403}, {"", 403}, {"localhost:bad", 403},
		{"127.0.0.2", 403}, {"[::1", 403}, {"localhost:65536", 403},
		{"localhost:9082", 200}, {"127.0.0.1:9082", 200}, {"[::1]:9082", 200},
		{"LOCALHOST:1234", 200}, {"localhost", 200}, {"127.0.0.1", 200}, {"[::1]", 200},
	} {
		req := httptest.NewRequest("GET", "/devices", nil)
		req.Host = tc.host
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		if w.Code != tc.want {
			t.Errorf("Host %q: status %d, want %d", tc.host, w.Code, tc.want)
		}
	}
}

// TestControlBadRequestText distinguishes malformed requests from device errors.
func TestControlBadRequestText(t *testing.T) {
	handler := simmodem.ControlHandler(simmodem.NewHub(1))
	for _, tc := range []struct{ action, body, want string }{
		{"call", `{"from":"abc"}`, "号码格式不正确，只能包含数字，国际号码以 + 开头"},
		{"call", "x", "请求格式错误"},
		{"sms", `{"from":"10690000"}`, "请求格式错误"},
	} {
		reply := controlRequest(t, handler, "POST", "/devices/sim0/"+tc.action, tc.body, 400)
		if got := strings.TrimSpace(string(reply)); got != tc.want {
			t.Errorf("%s %s: got %q, want %q", tc.action, tc.body, got, tc.want)
		}
	}
}

// TestControlAPI checks SMS injection, call conflicts and the device inventory.
func TestControlAPI(t *testing.T) {
	hub := simmodem.NewHub(2)
	handler := simmodem.ControlHandler(hub)
	post := func(path, body string, status int) {
		t.Helper()
		controlRequest(t, handler, "POST", "/devices/"+path, body, status)
	}
	post("sim1/sms", `{"from":"10690000","text":"验证码 654321"}`, 200)
	if got := hub.Device("sim1").Stored(); got != 1 {
		t.Fatalf("sim1 stored = %d, want 1", got)
	}
	post("sim1/flash", `{"from":"10690000","text":"快递到楼下了"}`, 200)
	if got := hub.Device("sim1").Stored(); got != 2 {
		t.Fatalf("sim1 stored = %d, want 2", got)
	}
	post("sim0/flash", `{"from":"10690000"}`, 400)
	post("sim0/call", `{"from":"13900000002"}`, 200)
	post("sim0/call", `{"from":"13900000002"}`, 409)
	post("sim0/answer", "", 409)
	post("sim9/sms", "", 404)
	for _, body := range []string{"x", `"x"`, "", `{}`, `{"text":"缺少号码"}`, `{"from":"10690000"}`, `{"from":"10690000","text":"测试"}x`} {
		post("sim0/sms", body, 400)
	}
	post("sim1/call", `null`, 400)
	post("sim0/hangup", "x", 400)
	controlRequest(t, handler, "GET", "/devices", "x", 400)

	var got, want []map[string]any
	requireOK(t, json.Unmarshal(controlRequest(t, handler, "GET", "/devices", "", 200), &got))
	requireOK(t, json.Unmarshal([]byte(`[
		{"name":"sim0","imei":"866000000001001","number":"13800001001","call":"ringing","stored":0,"sent":[]},
		{"name":"sim1","imei":"866000000001002","number":"13800001002","call":"","stored":2,"sent":[]}
	]`), &want))
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("devices = %+v, want %+v", got, want)
	}
	post("sim0/hangup", "", 200)
	post("sim0/hangup", "", 409)
	post("sim0/answer", "", 409)
}

// TestControlAPICallsAndSent checks both call directions and the outgoing SMS wire format.
func TestControlAPICallsAndSent(t *testing.T) {
	hub := simmodem.NewHub(1)
	handler := simmodem.ControlHandler(hub)
	port, err := hub.Open("sim0")
	requireOK(t, err)
	session := modem.NewSession(port)
	defer func() {
		session.Close()
		<-session.Done()
	}()
	m := modem.New(session)
	ctx := t.Context()
	type device struct {
		// Call is the call state returned by the API.
		Call string
		// Sent holds the exact JSON keys of each outgoing message.
		Sent []map[string]string
	}
	read := func(call string) device {
		t.Helper()
		var list []device
		requireOK(t, json.Unmarshal(controlRequest(t, handler, "GET", "/devices", "", 200), &list))
		if len(list) != 1 || list[0].Call != call {
			t.Fatalf("devices = %+v, want one with call %q", list, call)
		}
		return list[0]
	}
	post := func(action, body string) {
		t.Helper()
		controlRequest(t, handler, "POST", "/devices/sim0/"+action, body, 200)
	}
	requireOK(t, m.Dial(ctx, "13900000000")) // remains alerting until the remote answers
	read("dialing")
	post("answer", "")
	read("active")
	post("hangup", "")
	post("call", `{"from":"13900000002"}`)
	requireOK(t, m.Answer(ctx))
	read("active")
	post("hangup", "")

	for _, msg := range []struct{ to, text string }{{"13900000001", "第一条"}, {"13900000002", "第二条"}} {
		_, err := m.SendSMS(ctx, msg.to, msg.text)
		requireOK(t, err)
	}
	sent := read("").Sent
	history := hub.Device("sim0").Sent()
	if len(sent) != 2 || len(history) != 2 {
		t.Fatalf("sent = %+v, device history = %+v", sent, history)
	}
	for i, msg := range sent {
		at, err := time.Parse(time.RFC3339Nano, msg["at"])
		requireOK(t, err)
		if len(msg) != 3 || msg["to"] != history[i].To || msg["text"] != history[i].Text || !at.Equal(history[i].At) {
			t.Fatalf("sent[%d] = %+v, want %+v", i, msg, history[i])
		}
	}
}

// TestControlAPIDeviceOrder checks numeric hub order across the first two-digit device name.
func TestControlAPIDeviceOrder(t *testing.T) {
	handler := simmodem.ControlHandler(simmodem.NewHub(12))
	var list []struct {
		// Name is the inventory entry's hub name.
		Name string
	}
	requireOK(t, json.Unmarshal(controlRequest(t, handler, "GET", "/devices", "", 200), &list))
	if len(list) != 12 {
		t.Fatalf("device count = %d, want 12", len(list))
	}
	for i, d := range list {
		if want := fmt.Sprintf("sim%d", i); d.Name != want {
			t.Fatalf("device %d = %s, want %s", i, d.Name, want)
		}
	}
}
