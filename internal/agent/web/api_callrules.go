package web

import (
	"context"
	"net/http"
	"sync"

	"github.com/f0rmatting/haobot/internal/agent/callrules"
	"github.com/f0rmatting/haobot/internal/agent/service"
)

func (s *Server) getCallRules(w http.ResponseWriter, r *http.Request) {
	cfg, err := s.Settings.Calls(r.Context())
	if err != nil {
		s.serverError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, cfg)
}

func (s *Server) putCallRules(w http.ResponseWriter, r *http.Request) {
	// Omission means the caller is only editing the schedule or number rules.
	// An explicit empty override means "go back to the schedule".
	var in struct {
		callrules.Config
		Quiet struct {
			callrules.Quiet
			Override *string `json:"override"`
		} `json:"quiet"`
	}
	if !decode(w, r, &in) {
		return
	}
	s.updateCallRules(w, r, func(cfg *callrules.Config) {
		q := in.Quiet.Quiet
		if in.Quiet.Override == nil {
			q.Override, q.Source, q.Until = cfg.Quiet.Override, cfg.Quiet.Source, cfg.Quiet.Until
		} else {
			q.Override = *in.Quiet.Override
		}
		*cfg = in.Config
		cfg.Quiet = q
	})
}

func (s *Server) putQuietNow(w http.ResponseWriter, r *http.Request) {
	var in struct {
		On     *bool  `json:"on"`
		Until  string `json:"until"`
		Source string `json:"source"`
	}
	if !decode(w, r, &in) {
		return
	}
	if in.On == nil || (in.Source != "focus" && in.Source != "manual") {
		writeError(w, http.StatusUnprocessableEntity, "请指定免打扰开关和来源")
		return
	}
	s.updateCallRules(w, r, func(cfg *callrules.Config) {
		cfg.Quiet.Override = ""
		if *in.On {
			cfg.Quiet.Override = "on"
		}
		cfg.Quiet.Source, cfg.Quiet.Until = in.Source, in.Until
	})
}

func (s *Server) updateCallRules(w http.ResponseWriter, r *http.Request, change func(*callrules.Config)) {
	cfg, problem, err := s.saveCallRules(r.Context(), change)
	if problem != "" {
		writeError(w, http.StatusUnprocessableEntity, problem)
		return
	}
	if err != nil {
		s.serverError(w, err)
		return
	}
	if s.Devices != nil {
		s.Devices.Hub().Publish(service.TopicStatus)
	}
	writeJSON(w, http.StatusOK, cfg)
}

// Serialize both read-modify-write paths so a concurrent automation and
// schedule edit cannot undo each other. Keep network I/O outside the lock.
var callRulesMu sync.Mutex

func (s *Server) saveCallRules(ctx context.Context, change func(*callrules.Config)) (callrules.Config, string, error) {
	callRulesMu.Lock()
	defer callRulesMu.Unlock()
	cfg, err := s.Settings.Calls(ctx)
	if err != nil {
		return cfg, "", err
	}
	previous := cfg.Quiet
	change(&cfg)
	// Check the submitted deadline before normalization clears it for "off".
	if err := cfg.Validate(); err != nil {
		return cfg, err.Error(), nil
	}
	source := cfg.Quiet.Source
	cfg.Normalize()
	if err := s.Settings.SetCalls(ctx, cfg); err != nil {
		return cfg, "", err
	}
	q := cfg.Quiet
	if previous.Override != q.Override || previous.Source != q.Source || previous.Until != q.Until {
		s.noteQuietChange(ctx, source, q.Override == "on")
	}
	return cfg, "", nil
}

func (s *Server) noteQuietChange(ctx context.Context, source string, on bool) {
	text := "手动"
	if source == "focus" {
		text = "手机专注模式"
	}
	if on {
		text += "开启了临时免打扰"
	} else {
		text += "结束了临时免打扰，恢复按时间段执行"
	}
	if s.Devices != nil {
		s.Devices.Note(ctx, "info", text)
	} else if s.Log != nil {
		s.Log.Info(text)
	}
}
