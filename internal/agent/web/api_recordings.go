package web

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/f0rmatting/haobot/internal/agent/assistant"
	"github.com/f0rmatting/haobot/internal/agent/service"
)

type recordingStats struct {
	Count int   `json:"count"`
	Bytes int64 `json:"bytes"`
}

func isRecording(name string) bool {
	return strings.EqualFold(filepath.Ext(name), ".wav")
}

func recordingUsage(ctx context.Context, dir string) (recordingStats, error) {
	var stats recordingStats
	if dir == "" {
		return stats, nil
	}
	err := filepath.WalkDir(dir, func(name string, d fs.DirEntry, err error) error {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if d.Type().IsRegular() && isRecording(name) {
			info, err := d.Info()
			if errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			if err != nil {
				return err
			}
			if info.Mode().IsRegular() {
				stats.Count++
				stats.Bytes += info.Size()
			}
		}
		return nil
	})
	return stats, err
}

type recordingPlan struct {
	recordingStats
	KeepDays     int    `json:"keepDays"`
	Confirmation string `json:"confirmation"`
	links        map[string][]int64
	files        []string
}

// A confirmation is valid only for a preview issued by this running server.
var recordingPreviewKey = []byte(rand.Text())

func shorterRetention(old, next int) bool {
	return next > 0 && (old == assistant.KeepForever || next < old)
}

// Preview, confirm and hourly cleanup all use the existing call-start cutoff.
// The fingerprint changes if any affected file, reference or duration changes.
func (s *Server) recordingPlan(ctx context.Context, old, days int, now time.Time) (recordingPlan, error) {
	p := recordingPlan{KeepDays: days}
	if days < 1 || days > 3650 {
		return p, errors.New("invalid recording period")
	}
	links, keep, err := s.Store.ExpiredRecordingLinks(ctx, now.AddDate(0, 0, -days))
	if err != nil {
		return p, err
	}
	p.links = links
	hash := hmac.New(sha256.New, recordingPreviewKey)
	fmt.Fprintln(hash, old, days)
	if len(links) > 0 {
		root, err := os.OpenRoot(s.RecordingDir)
		if err != nil {
			return p, err
		}
		defer root.Close()
		names := make([]string, 0, len(links))
		for path := range links {
			names = append(names, path)
		}
		slices.Sort(names)
		for _, path := range names {
			if err := ctx.Err(); err != nil {
				return p, err
			}
			if !fs.ValidPath(path) || !isRecording(path) {
				return p, errors.New("invalid recording path")
			}
			fmt.Fprintf(hash, "%q %v %t\n", path, links[path], keep[path])
			if keep[path] {
				continue
			}
			info, err := root.Lstat(path)
			if errors.Is(err, fs.ErrNotExist) {
				continue
			}
			if err != nil {
				return p, err
			}
			if !info.Mode().IsRegular() {
				return p, errors.New("invalid recording file")
			}
			fmt.Fprintln(hash, info.Size(), info.ModTime().UnixNano())
			p.files = append(p.files, path)
			p.Count++
			p.Bytes += info.Size()
		}
	}
	p.Confirmation = hex.EncodeToString(hash.Sum(nil))
	return p, nil
}

// Failed removals keep their references for the next hourly retry.
func (s *Server) applyRecordingPlan(ctx context.Context, p recordingPlan) error {
	if len(p.links) == 0 {
		return nil
	}
	var failed bool
	if len(p.files) > 0 {
		root, err := os.OpenRoot(s.RecordingDir)
		if err != nil {
			return err
		}
		defer root.Close()
		for _, path := range p.files {
			if err := root.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
				delete(p.links, path)
				failed = true
			}
		}
	}
	if err := s.Store.ClearRecordingLinks(ctx, p.links); err != nil {
		return err
	}
	if s.Devices != nil && len(p.links) > 0 {
		s.Devices.Hub().Publish(service.TopicCalls)
	}
	if failed {
		return errors.New("recording cleanup incomplete")
	}
	return nil
}

func (s *Server) PruneRecordings(ctx context.Context, now time.Time) error {
	assistantPatchMu.Lock()
	defer assistantPatchMu.Unlock()
	cfg, err := s.Settings.Assistant(ctx)
	if err != nil || cfg.KeepDays == assistant.KeepForever {
		return err
	}
	p, err := s.recordingPlan(ctx, cfg.KeepDays, cfg.KeepDays, now)
	if err != nil {
		return err
	}
	return s.applyRecordingPlan(ctx, p)
}

func (s *Server) getRecordings(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	if !r.URL.Query().Has("keepDays") {
		stats, err := recordingUsage(ctx, s.RecordingDir)
		if err != nil {
			writeError(w, 500, "读取录音用量失败")
			return
		}
		writeJSON(w, 200, stats)
		return
	}
	days, err := strconv.Atoi(r.URL.Query().Get("keepDays"))
	if err != nil || days < 1 || days > 3650 {
		writeError(w, 422, "录音保留天数需要在 1 到 3650 之间")
		return
	}
	assistantPatchMu.Lock()
	defer assistantPatchMu.Unlock()
	cfg, err := s.Settings.Assistant(ctx)
	if err != nil {
		s.serverError(w, err)
		return
	}
	if !shorterRetention(cfg.KeepDays, days) {
		writeError(w, 409, "录音保留期限已变，请刷新后再试")
		return
	}
	p, err := s.recordingPlan(ctx, cfg.KeepDays, days, time.Now())
	if err != nil {
		writeError(w, 500, "无法确认要删除的录音，请稍后再试")
		return
	}
	writeJSON(w, 200, p)
}

// The caller holds assistantPatchMu from reading settings through the save.
// A stale client cannot shorten retention by sending only the new number.
func (s *Server) saveAssistant(w http.ResponseWriter, r *http.Request, old int, cfg assistant.Config, key *string, confirmation string) bool {
	ctx := r.Context()
	var plan recordingPlan
	if shorterRetention(old, cfg.KeepDays) {
		p, err := s.recordingPlan(ctx, old, cfg.KeepDays, time.Now())
		if err != nil {
			writeError(w, 500, "无法确认要删除的录音，请稍后再试")
			return false
		}
		if !hmac.Equal([]byte(confirmation), []byte(p.Confirmation)) {
			writeError(w, 409, "请重新确认要删除的录音")
			return false
		}
		plan = p
	} else if confirmation != "" {
		writeError(w, 409, "录音保留期限已变，请刷新后再试")
		return false
	}
	if err := s.Settings.SetAssistant(ctx, cfg, key); err != nil {
		s.serverError(w, err)
		return false
	}
	if err := s.applyRecordingPlan(context.WithoutCancel(ctx), plan); err != nil {
		writeError(w, 500, "保留期限已更改，部分录音未清理完，稍后会自动重试")
		return false
	}
	return true
}
