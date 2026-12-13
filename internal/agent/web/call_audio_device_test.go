package web

import (
	"bytes"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// Exercise phone authentication, the actual upgrade handler and the simulated modem.
// Use net.Pipe so no requests leave the process.
func TestPhoneAnswerAudio(t *testing.T) {
	s, d := phoneCallServer(t)
	var logs bytes.Buffer
	s.Log = slog.New(slog.NewTextHandler(&logs, nil))
	h := s.Handler()
	svc := s.Devices.Device(d.IMEI())
	const caller = "13900000008"
	const stream = "private-test-stream"
	if err := d.IncomingCall(caller); err != nil {
		t.Fatal(err)
	}
	awaitCall(t, func() bool { return len(svc.Snapshot().Calls) == 1 })
	gen := svc.Snapshot().Calls[0].Generation
	if gen == "" {
		t.Fatal("missing ringing generation")
	}
	request := func(method, action, state string) *http.Request {
		r := httptest.NewRequestWithContext(t.Context(), method, "/api/devices/"+d.IMEI()+"/call/"+action, nil)
		r.Header.Set("Authorization", "Bearer test-phone")
		r.Header.Set("X-Call-Stream", stream)
		r.Header.Set("X-Call-Generation", gen)
		r.Header.Set("X-Call-State", state)
		return r
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, request("POST", "answer", "ringing"))
	if w.Code != 200 {
		t.Fatalf("answer status %d", w.Code)
	}
	owner := svc.Snapshot().Calls[0].Owner
	if owner.Phone == 0 || owner.Stream != stream || owner.Generation != gen {
		t.Fatal("answer lost owner")
	}

	upgrade := func(rejection string) {
		t.Helper()
		req := request("GET", "audio", "owned")
		req.Header.Set("Connection", "Upgrade")
		req.Header.Set("Upgrade", "websocket")
		req.Header.Set("Sec-WebSocket-Version", "13")
		req.Header.Set("Sec-WebSocket-Key", "dGhlIHNhbXBsZSBub25jZQ==")
		req.Header.Set("X-Call-Audio-Errors", "1")
		switch rejection {
		case "stream":
			req.Header.Set("X-Call-Stream", "other-stream")
		case "scope":
			req.Header.Del("X-Call-Generation")
		}
		client, server := net.Pipe()
		defer client.Close()
		client.SetDeadline(time.Now().Add(5 * time.Second))
		rec := &socketRecorder{httptest.NewRecorder(), server}
		done := make(chan struct{})
		go func() { defer close(done); defer server.Close(); h.ServeHTTP(rec, req) }()
		defer func() { client.Close(); <-done }()
		var first [2]byte
		if _, err := io.ReadFull(client, first[:]); err != nil {
			t.Fatal("no first frame", err)
		}
		if rejection != "" {
			if first[0] != 0x81 || first[1] > 80 {
				t.Fatal("expected a short text rejection, no PCM")
			}
			body := make([]byte, first[1])
			if _, err := io.ReadFull(client, body); err != nil || string(body) != "audio-error:"+rejection {
				t.Fatal("missing rejection", rejection)
			}
			return
		}
		if first != [2]byte{0x82, 126} {
			t.Fatal("no binary downlink")
		}
		go io.Copy(io.Discard, client)
		// One masked binary 320-byte packet, with a zero mask for this test.
		if _, err := client.Write(append([]byte{0x82, 0xfe, 1, 64, 0, 0, 0, 0}, make([]byte, 320)...)); err != nil {
			t.Fatal(err)
		}
		awaitCall(t, func() bool { return svc.Snapshot().Audio.MicFrames > 0 })
	}
	upgrade("")
	awaitCall(t, func() bool { return svc.Snapshot().Audio.Listeners == 0 })
	for _, tc := range []struct {
		key, value, reason string
		status             int
	}{
		{"X-Call-Generation", "wrong", "generation", 422},
		{"X-Call-Generation", "", "scope", 422},
		{"Authorization", "", "auth", 401},
		{"Connection", "", "upgrade", 426},
	} {
		req := request("GET", "audio", "owned")
		req.Header.Set(tc.key, tc.value)
		out := httptest.NewRecorder()
		h.ServeHTTP(out, req)
		if out.Code != tc.status || out.Header().Get("X-Call-Audio-Error") != tc.reason {
			t.Errorf("missing %s diagnostic, status %d", tc.reason, out.Code)
		}
	}
	if !strings.Contains(logs.String(), "通话声音已连接") {
		t.Error("missing attach log")
	}
	upgrade("stream")
	upgrade("scope")
	if strings.Count(logs.String(), "通话声音连接被拒绝") != 6 {
		t.Error("missing rejection logs")
	}
	for _, reason := range []string{"stream", "generation", "scope", "auth", "upgrade"} {
		if !strings.Contains(logs.String(), "reason="+reason) {
			t.Errorf("missing reason %s", reason)
		}
	}
	for _, secret := range []string{caller, stream, gen, d.IMEI(), "test-phone", "other-stream", "dGhlIHNhbXBsZSBub25jZQ=="} {
		if strings.Contains(logs.String(), secret) {
			t.Error("private value in audio diagnostics")
		}
	}
}
