package web

import (
	"errors"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/f0rmatting/haobot/internal/agent/assistant"
	"github.com/f0rmatting/haobot/internal/agent/store"
)

func (s *Server) routeApp(api, authed func(string, http.HandlerFunc)) {
	authed("POST /api/devices/{id}/call/dial-status", s.dialStatus)
	authed("POST /api/devices/{id}/call/decline", s.decline)
	authed("GET /api/settings/recordings", s.getRecordings)
	authed("GET /api/settings/calls", s.getCallRules)
	authed("PUT /api/settings/calls", s.putCallRules)
	authed("PUT /api/call-rules/quiet-now", s.putQuietNow)
	authed("POST /api/app/pairing", s.startPairing)
	api("POST /api/app/pair", s.pairPhone)
	authed("GET /api/app/devices", s.appDevices)
	authed("DELETE /api/app/devices/{id}", s.deleteAppDevice)
	authed("POST /api/app/unpair", s.unpairPhone)
	authed("GET /api/devices/{id}/assistant", s.getCardAssistant)
	authed("PUT /api/devices/{id}/assistant", s.putCardAssistant)
	authed("PATCH /api/settings/assistant", s.patchAssistant)
	messages, calls := s.copyMessages(), s.copyCalls()
	authed("GET /api/app/messages", messages)
	authed("GET /api/app/messages/{block}", messages)
	authed("GET /api/app/calls", calls)
	authed("GET /api/app/calls/{block}", calls)
	s.routePush(authed)
}

func (s *Server) startPairing(w http.ResponseWriter, r *http.Request) {
	code, expires, err := s.pairing.start(time.Now())
	if err != nil {
		s.serverError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"code": code, "expiresAt": expires})
}

func (s *Server) pairPhone(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Code string `json:"code"`
		Name string `json:"name"`
	}
	if !decode(w, r, &req) {
		return
	}
	now := time.Now()
	if !s.pairing.use(req.Code, now) {
		writeError(w, http.StatusForbidden, "配对码无效，请重新扫码")
		return
	}
	name := clip(req.Name, 40)
	if name == "" || strings.Contains(name, req.Code) {
		name = "iPhone"
	}
	token, err := newToken()
	if err != nil {
		s.serverError(w, err)
		return
	}
	if err := s.Store.AddAppDevice(r.Context(), name, hashToken(token), now); err != nil {
		s.serverError(w, err)
		return
	}
	s.Devices.Note(r.Context(), "info", "手机 App 已添加："+name)
	writeJSON(w, http.StatusOK, map[string]string{"token": token})
}

func (s *Server) appDevices(w http.ResponseWriter, r *http.Request) {
	devices, err := s.Store.AppDevices(r.Context())
	if err != nil {
		s.serverError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": devices})
}

func (s *Server) deleteAppDevice(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeError(w, http.StatusBadRequest, "无效的手机编号")
		return
	}
	s.removePhone(w, r, id)
}

func (s *Server) unpairPhone(w http.ResponseWriter, r *http.Request) {
	id, isPhone := r.Context().Value(phoneIDKey{}).(int64)
	if !isPhone {
		writeError(w, http.StatusForbidden, "请在手机 App 上退出")
		return
	}
	s.removePhone(w, r, id)
}

func (s *Server) removePhone(w http.ResponseWriter, r *http.Request, id int64) {
	name, err := s.Store.DeleteAppDeviceReturningName(r.Context(), id)
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "手机不存在")
		return
	}
	if err != nil {
		s.serverError(w, err)
		return
	}
	for _, svc := range s.Devices.Services() {
		svc.RevokePhone(id)
	}
	s.Devices.Note(r.Context(), "info", "手机 App 已移除："+name)
	ok(w)
}

func (s *Server) getCardAssistant(w http.ResponseWriter, r *http.Request) {
	id, found := s.knownDevice(w, r)
	if !found {
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"enabled": s.Settings.AssistantOn(r.Context(), id)})
}

func (s *Server) putCardAssistant(w http.ResponseWriter, r *http.Request) {
	id, found := s.knownDevice(w, r)
	if !found {
		return
	}
	var req struct {
		Enabled bool `json:"enabled"`
	}
	if !decode(w, r, &req) {
		return
	}
	if err := s.Settings.SetAssistantOn(r.Context(), id, req.Enabled); err != nil {
		s.serverError(w, err)
		return
	}
	ok(w)
}

// Serialize app PATCH, browser PUT and automatic recording cleanup.
var assistantPatchMu sync.Mutex

func (s *Server) patchAssistant(w http.ResponseWriter, r *http.Request) {
	assistantPatchMu.Lock()
	defer assistantPatchMu.Unlock()
	ctx := r.Context()
	stored, err := s.Settings.Assistant(ctx)
	if err != nil {
		s.serverError(w, err)
		return
	}
	patch := struct {
		assistant.Config
		Confirmation string `json:"recordingConfirmation"`
	}{Config: stored}
	if !decode(w, r, &patch) {
		return
	}
	cfg := patch.Config
	cfg.URL, cfg.Model, cfg.Voice = stored.URL, stored.Model, stored.Voice
	cfg.Normalize()
	if err := cfg.Validate(); err != nil {
		writeError(w, http.StatusUnprocessableEntity, err.Error())
		return
	}
	if !s.saveAssistant(w, r, stored.KeepDays, cfg, nil, patch.Confirmation) {
		return
	}
	if cfg.Enabled != stored.Enabled {
		state := "已关闭"
		if cfg.Enabled {
			state = "已开启"
		}
		s.Devices.Note(ctx, "info", "AI 接听助手"+state+"（模型 "+cfg.Model+"）")
	}
	writeJSON(w, http.StatusOK, s.assistantSettings(r, cfg))
}
