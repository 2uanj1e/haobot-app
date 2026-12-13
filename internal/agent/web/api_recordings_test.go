package web

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/f0rmatting/haobot/internal/agent/service"
	"github.com/f0rmatting/haobot/internal/agent/settings"
	"github.com/f0rmatting/haobot/internal/agent/store"
	"github.com/f0rmatting/haobot/internal/agent/transport"
)

func retentionServer(t *testing.T) *Server {
	t.Helper()
	db, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	log := slog.New(slog.DiscardHandler)
	devices := service.NewManager(service.Options{}, nil, transport.KindSim, db, log)
	s, err := New(Deps{Store: db, Devices: devices, Settings: settings.New(db, nil), Log: log, RecordingDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.AddAppDevice(t.Context(), "fixture", hashToken("test-phone"), time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := db.SetPasswordHash(t.Context(), Username, "fixture"); err != nil {
		t.Fatal(err)
	}
	if err := db.CreateSession(t.Context(), hashToken("test-browser"), Username, time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	return s
}

func seedRecording(t *testing.T, s *Server, name string, size int, at time.Time) int64 {
	t.Helper()
	path := filepath.Join(s.RecordingDir, name)
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, make([]byte, size), 0600); err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	c, err := s.Store.StartCall(ctx, store.CallRecord{DeviceID: "sim0", StartedAt: at, Status: store.CallCompleted})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Store.SetCallRecording(ctx, c.ID, name); err != nil {
		t.Fatal(err)
	}
	if err := s.Store.SaveCallNote(ctx, c.ID, "[]", "{}"); err != nil {
		t.Fatal(err)
	}
	return c.ID
}

func checkRecording(t *testing.T, s *Server, id int64, name string, present bool) {
	t.Helper()
	c, err := s.Store.GetCall(t.Context(), id)
	if err != nil || c.Transcript != "[]" || c.Summary != "{}" || (c.Recording == name) != present || (!present && c.Recording != "") {
		t.Fatal("wrong recording link or lost call text", err)
	}
	_, err = os.Stat(filepath.Join(s.RecordingDir, name))
	if present && err != nil || !present && !os.IsNotExist(err) {
		t.Fatal("wrong file state", err)
	}
}

type retentionResult struct {
	Count        int
	Bytes        int64
	Confirmation string
	KeepDays     int
}

func retentionRequest(t *testing.T, s *Server, method, path string, body any, status int) retentionResult {
	t.Helper()
	data, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequestWithContext(t.Context(), method, path, bytes.NewReader(data))
	req.Header.Set("Content-Type", "application/json")
	res := httptest.NewRecorder()
	if method == "PUT" {
		req.AddCookie(&http.Cookie{Name: sessionCookie, Value: "test-browser"})
		req.Header.Set("Sec-Fetch-Site", "same-origin")
	} else {
		req.Header.Set("Authorization", "Bearer test-phone")
	}
	s.Handler().ServeHTTP(res, req)
	if res.Code != status {
		t.Fatalf("%s %s returned %d, want %d", method, path, res.Code, status)
	}
	var out retentionResult
	if err := json.Unmarshal(res.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	return out
}

const usagePath = "/api/settings/recordings"
const retentionSettings = "/api/settings/assistant"

func TestRecordingRetentionSave(t *testing.T) {
	for _, method := range []string{"PUT", "PATCH"} {
		t.Run(method, func(t *testing.T) {
			s := retentionServer(t)
			now := time.Now()
			old := seedRecording(t, s, "sim0/old.wav", 1100, now.AddDate(0, 0, -200))
			recent := seedRecording(t, s, "sim1/new.wav", 2100, now.AddDate(0, 0, -1))
			if err := os.WriteFile(filepath.Join(s.RecordingDir, "extra.wav"), make([]byte, 37), 0600); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(filepath.Join(s.RecordingDir, "extra.wav"), filepath.Join(s.RecordingDir, "alias.wav")); err != nil {
				t.Fatal(err)
			}
			usage := retentionRequest(t, s, "GET", usagePath, nil, 200)
			if usage.Count != 3 || usage.Bytes != 3237 {
				t.Fatal("wrong storage totals")
			}
			for _, days := range []int{180, -1} {
				result := retentionRequest(t, s, method, retentionSettings, map[string]int{"keepDays": days}, 200)
				if result.KeepDays != days {
					t.Fatal("duration not saved")
				}
				checkRecording(t, s, old, "sim0/old.wav", true)
			}
			preview := retentionRequest(t, s, "GET", usagePath+"?keepDays=7", nil, 200)
			if preview.Count != 1 || preview.Bytes != 1100 || preview.Confirmation == "" || preview.KeepDays != 7 {
				t.Fatal("wrong dry run")
			}
			checkRecording(t, s, old, "sim0/old.wav", true)
			retentionRequest(t, s, method, retentionSettings, map[string]int{"keepDays": 7}, 409)
			req := map[string]any{"keepDays": 7, "recordingConfirmation": preview.Confirmation}
			added := seedRecording(t, s, "another.wav", 21, now.AddDate(0, 0, -9))
			retentionRequest(t, s, method, retentionSettings, req, 409)
			if cfg, err := s.Settings.Assistant(t.Context()); err != nil || cfg.KeepDays != -1 {
				t.Fatal("stale preview changed retention")
			}
			checkRecording(t, s, old, "sim0/old.wav", true)
			preview = retentionRequest(t, s, "GET", usagePath+"?keepDays=7", nil, 200)
			if preview.Count != 2 || preview.Bytes != 1121 {
				t.Fatal("wrong refreshed dry run")
			}
			req["recordingConfirmation"] = preview.Confirmation
			if result := retentionRequest(t, s, method, retentionSettings, req, 200); result.KeepDays != 7 {
				t.Fatal("shorter duration not saved")
			}
			checkRecording(t, s, old, "sim0/old.wav", false)
			checkRecording(t, s, added, "another.wav", false)
			checkRecording(t, s, recent, "sim1/new.wav", true)
			usage = retentionRequest(t, s, "GET", usagePath, nil, 200)
			if usage.Count != 2 || usage.Bytes != 2137 {
				t.Fatal("wrong storage after cleanup")
			}
		})
	}
}

func TestRecordingRetentionCleanup(t *testing.T) {
	s := retentionServer(t)
	now := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	cutoff := now.AddDate(0, 0, -90)
	old := seedRecording(t, s, "old.wav", 10, cutoff.Add(-time.Second))
	fresh := seedRecording(t, s, "boundary.wav", 11, cutoff)
	shared := seedRecording(t, s, "shared.wav", 31, cutoff.Add(-time.Hour))
	other := seedRecording(t, s, "shared.wav", 31, now)
	cfg, err := s.Settings.Assistant(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	cfg.KeepDays = -1
	if err := s.Settings.SetAssistant(t.Context(), cfg, nil); err != nil {
		t.Fatal(err)
	}
	if err := s.PruneRecordings(t.Context(), now); err != nil {
		t.Fatal(err)
	}
	checkRecording(t, s, old, "old.wav", true)
	checkRecording(t, s, shared, "shared.wav", true)
	cfg.KeepDays = 0
	if err := s.Settings.SetAssistant(t.Context(), cfg, nil); err != nil {
		t.Fatal(err)
	}
	if err := s.PruneRecordings(t.Context(), now); err != nil {
		t.Fatal(err)
	}
	checkRecording(t, s, old, "old.wav", false)
	checkRecording(t, s, fresh, "boundary.wav", true)
	checkRecording(t, s, other, "shared.wav", true)
	c, err := s.Store.GetCall(t.Context(), shared)
	if err != nil || c.Recording != "" || c.Transcript != "[]" || c.Summary != "{}" {
		t.Fatal("shared file must only lose its old link")
	}
}

func TestRecordingRetentionEmpty(t *testing.T) {
	s := retentionServer(t)
	for _, d := range []string{"-2", "0", "3651", "bad"} {
		retentionRequest(t, s, "GET", usagePath+"?keepDays="+d, nil, 422)
	}
	retentionRequest(t, s, "PATCH", retentionSettings, map[string]int{"keepDays": 30}, 409)
	preview := retentionRequest(t, s, "GET", usagePath+"?keepDays=30", nil, 200)
	if preview.Count != 0 || preview.Bytes != 0 || preview.Confirmation == "" {
		t.Fatal("wrong empty preview")
	}
	req := map[string]any{"keepDays": 7, "recordingConfirmation": preview.Confirmation}
	retentionRequest(t, s, "PATCH", retentionSettings, req, 409)
	req["keepDays"] = 30
	retentionRequest(t, s, "PATCH", retentionSettings, req, 200)
	if result := retentionRequest(t, s, "PATCH", retentionSettings, map[string]int{"keepDays": 0}, 200); result.KeepDays != 90 {
		t.Fatal("zero must default to 90")
	}
}

func TestRecordingRetentionStaleDuration(t *testing.T) {
	s := retentionServer(t)
	preview := retentionRequest(t, s, "GET", usagePath+"?keepDays=30", nil, 200)
	retentionRequest(t, s, "PATCH", retentionSettings, map[string]any{"keepDays": 30, "recordingConfirmation": preview.Confirmation}, 200)
	// A second client has already changed the duration. A delayed submit
	// must not replace that decision, even when it would now lengthen it.
	next := retentionRequest(t, s, "GET", usagePath+"?keepDays=7", nil, 200)
	retentionRequest(t, s, "PATCH", retentionSettings, map[string]any{"keepDays": 7, "recordingConfirmation": next.Confirmation}, 200)
	retentionRequest(t, s, "PUT", retentionSettings, map[string]any{"keepDays": 30, "recordingConfirmation": preview.Confirmation}, 409)
	if cfg, err := s.Settings.Assistant(t.Context()); err != nil || cfg.KeepDays != 7 {
		t.Fatal("stale confirmation changed retention")
	}
}

func TestRecordingRetentionAccess(t *testing.T) {
	s := retentionServer(t)
	for _, path := range []string{usagePath, usagePath + "?keepDays=7"} {
		req := httptest.NewRequest("GET", path, nil)
		res := httptest.NewRecorder()
		s.Handler().ServeHTTP(res, req)
		if res.Code != 401 {
			t.Fatalf("unauthenticated status %d", res.Code)
		}
		req.AddCookie(&http.Cookie{Name: sessionCookie, Value: "test-browser"})
		res = httptest.NewRecorder()
		s.Handler().ServeHTTP(res, req)
		if res.Code != 200 {
			t.Fatalf("browser GET status %d", res.Code)
		}
	}
}
