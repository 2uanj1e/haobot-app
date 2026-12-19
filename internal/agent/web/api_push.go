package web

import (
	"context"
	"encoding/base64"
	"errors"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/f0rmatting/haobot/internal/agent/notify"
	"github.com/f0rmatting/haobot/internal/agent/settings"
	"github.com/f0rmatting/haobot/internal/agent/store"
)

func (s *Server) routePush(authed func(string, http.HandlerFunc)) {
	authed("PUT /api/app/push", s.putAppPush)
	authed("GET /api/app/push", s.getAppPush)
	authed("GET /api/settings/apns", s.getAPNs)
	authed("PUT /api/settings/apns", s.putAPNs)
	authed("DELETE /api/settings/apns", s.deleteAPNs)
	authed("POST /api/settings/apns/test", s.testAPNs)
}

var (
	pushTokenPattern = regexp.MustCompile(`^[0-9a-fA-F]{64,200}$`)
	pushTopicPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9.-]{2,150}$`)
)

// putAppPush registers the calling phone's push tokens and content key.
func (s *Server) putAppPush(w http.ResponseWriter, r *http.Request) {
	id, isPhone := r.Context().Value(phoneIDKey{}).(int64)
	if !isPhone {
		writeError(w, http.StatusForbidden, "只有手机能登记推送")
		return
	}
	var req struct {
		AlertToken  string `json:"alertToken"`
		VoIPToken   string `json:"voipToken"`
		Topic       string `json:"topic"`
		Environment string `json:"environment"`
		Key         string `json:"key"`
	}
	if !decode(w, r, &req) {
		return
	}
	key, err := base64.StdEncoding.DecodeString(req.Key)
	problem := ""
	switch {
	case req.AlertToken == "" && req.VoIPToken == "":
		problem = "缺少推送登记"
	case req.AlertToken != "" && !pushTokenPattern.MatchString(req.AlertToken),
		req.VoIPToken != "" && !pushTokenPattern.MatchString(req.VoIPToken):
		problem = "推送登记格式不对"
	case !pushTopicPattern.MatchString(req.Topic) || strings.HasSuffix(req.Topic, ".voip"):
		problem = "App 标识不对"
	case req.Environment != "development" && req.Environment != "production":
		problem = "推送环境只能是 development 或 production"
	case err != nil || len(key) != 32:
		problem = "推送加密密钥应为 32 字节"
	}
	if problem != "" {
		writeError(w, http.StatusUnprocessableEntity, problem)
		return
	}
	err = s.Settings.SavePhonePush(r.Context(), store.AppPush{
		DeviceID: id, AlertToken: strings.ToLower(req.AlertToken), VoIPToken: strings.ToLower(req.VoIPToken),
		Topic: req.Topic, Env: req.Environment, UpdatedAt: time.Now(),
	}, key)
	if errors.Is(err, store.ErrNotFound) {
		writeJSON(w, http.StatusUnauthorized, apiError{Error: "这台手机已被移除，请重新扫码", Code: "phone_removed"})
		return
	}
	if err != nil {
		s.serverError(w, err)
		return
	}
	ok(w)
}

func errorTime(at time.Time) *time.Time {
	if at.IsZero() {
		return nil
	}
	return &at
}

// getAppPush tells the phone whether pushes can reach it.
func (s *Server) getAppPush(w http.ResponseWriter, r *http.Request) {
	id, isPhone := r.Context().Value(phoneIDKey{}).(int64)
	if !isPhone {
		writeError(w, http.StatusForbidden, "只有手机能查看推送登记")
		return
	}
	cfg, err := s.Settings.APNs(r.Context())
	if err != nil {
		s.serverError(w, err)
		return
	}
	push, found, err := s.Store.AppPushFor(r.Context(), id)
	if err != nil {
		s.serverError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"configured":  cfg.Key != nil,
		"registered":  found && (push.AlertToken != "" || push.VoIPToken != ""),
		"lastError":   push.LastError,
		"lastErrorAt": errorTime(push.LastErrorAt),
	})
}

type apnsPhone struct {
	ID          int64      `json:"id"`
	Name        string     `json:"name"`
	Registered  bool       `json:"registered"`
	Environment string     `json:"environment"`
	LastError   string     `json:"lastError"`
	LastErrorAt *time.Time `json:"lastErrorAt"`
}

// writeAPNs answers with the key's IDs and each paired phone, never the key.
func (s *Server) writeAPNs(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	cfg, err := s.Settings.APNs(ctx)
	if err != nil {
		s.serverError(w, err)
		return
	}
	devices, err := s.Store.AppDevices(ctx)
	if err != nil {
		s.serverError(w, err)
		return
	}
	pushes, err := s.Store.AppPushes(ctx)
	if err != nil {
		s.serverError(w, err)
		return
	}
	byPhone := make(map[int64]store.AppPush, len(pushes))
	for _, p := range pushes {
		byPhone[p.DeviceID] = p
	}
	phones := make([]apnsPhone, 0, len(devices))
	for _, d := range devices {
		p, found := byPhone[d.ID]
		phones = append(phones, apnsPhone{
			ID: d.ID, Name: d.Name, Registered: found && (p.AlertToken != "" || p.VoIPToken != ""),
			Environment: p.Env, LastError: p.LastError, LastErrorAt: errorTime(p.LastErrorAt),
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"configured": cfg.Key != nil, "teamId": cfg.TeamID, "keyId": cfg.KeyID, "phones": phones,
	})
}

func (s *Server) getAPNs(w http.ResponseWriter, r *http.Request) { s.writeAPNs(w, r) }

func (s *Server) putAPNs(w http.ResponseWriter, r *http.Request) {
	var req struct {
		TeamID string  `json:"teamId"`
		KeyID  string  `json:"keyId"`
		Key    *string `json:"key"`
	}
	if !decode(w, r, &req) {
		return
	}
	if err := s.Settings.SetAPNs(r.Context(), req.TeamID, req.KeyID, req.Key); err != nil {
		if errors.Is(err, settings.ErrInvalidAPNs) {
			writeError(w, http.StatusUnprocessableEntity, err.Error())
		} else {
			s.serverError(w, err)
		}
		return
	}
	s.Devices.Note(r.Context(), "info", "苹果推送密钥已保存")
	s.writeAPNs(w, r)
}

func (s *Server) deleteAPNs(w http.ResponseWriter, r *http.Request) {
	if err := s.Settings.DeleteAPNs(r.Context()); err != nil {
		s.serverError(w, err)
		return
	}
	s.Devices.Note(r.Context(), "info", "苹果推送密钥已删除")
	s.writeAPNs(w, r)
}

// testAPNs sends a test notification to every registered phone and says how
// each one went.
func (s *Server) testAPNs(w http.ResponseWriter, r *http.Request) {
	if s.Notifier == nil || s.Notifier.Apple == nil {
		writeError(w, http.StatusServiceUnavailable, "苹果推送没有接好")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 25*time.Second)
	defer cancel()
	results, err := s.Notifier.Apple.Deliver(ctx, notify.TestNote(notify.KindApple))
	switch {
	case errors.Is(err, notify.ErrAppleNotSet):
		writeError(w, http.StatusBadRequest, "请先保存苹果推送密钥")
		return
	case err != nil:
		s.serverError(w, err)
		return
	case len(results) == 0:
		writeError(w, http.StatusBadRequest, "还没有手机登记推送：在手机上打开号码托管并允许通知")
		return
	}
	type failure struct {
		Name  string `json:"name"`
		Error string `json:"error"`
	}
	sent, failed := 0, []failure{}
	for _, res := range results {
		if res.Err != nil {
			failed = append(failed, failure{res.Phone.Name, res.Err.Error()})
		} else {
			sent++
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"sent": sent, "failed": failed})
}
