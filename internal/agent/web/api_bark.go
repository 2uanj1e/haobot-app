package web

import (
	"cmp"
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/f0rmatting/haobot/internal/agent/notify"
	"github.com/f0rmatting/haobot/internal/agent/settings"
)

type barkJSON struct {
	// Enabled turns on delivery to this channel.
	Enabled bool `json:"enabled"`
	// Server is the effective push server.
	Server string `json:"server"`
	// Link is the admin page opened from a notification.
	Link    string `json:"link"`
	OpenApp bool   `json:"openApp"`
	// HasKey reports whether a device key is stored.
	HasKey bool `json:"hasKey"`
	// KeyHint shows the last four characters of keys longer than eight.
	KeyHint string `json:"keyHint"`
	// HasSecret reports whether an encryption key is stored.
	HasSecret bool `json:"hasSecret"`
}

func toBarkJSON(cfg notify.BarkConfig) barkJSON {
	var hint string
	if len(cfg.Key) > 8 {
		hint = cfg.Key[len(cfg.Key)-4:]
	}
	return barkJSON{
		Enabled: cfg.Enabled, Server: cmp.Or(cfg.Server, notify.DefaultBarkServer), Link: cfg.Link, OpenApp: cfg.OpenApp,
		HasKey: cfg.Key != "", KeyHint: hint, HasSecret: cfg.Secret != "",
	}
}

// putBark replaces enabled, server, link and openApp together. An omitted server selects
// the default and an omitted link clears it. An omitted or null key/secret
// keeps the stored credential, and an empty string removes it.
func (s *Server) putBark(w http.ResponseWriter, r *http.Request) {
	var req struct {
		notify.BarkConfig
		// Key replaces or clears the stored device key when present.
		Key *string `json:"key"`
		// Secret replaces or clears the stored encryption key when present.
		Secret *string `json:"secret"`
	}
	if !decode(w, r, &req) {
		return
	}
	cfg := req.BarkConfig
	cfg.Server = strings.TrimSpace(cfg.Server)
	cfg.Link = strings.TrimSpace(cfg.Link)
	if req.Key != nil {
		*req.Key = strings.TrimSpace(*req.Key)
		if strings.Contains(*req.Key, "://") {
			server, key, err := notify.ParseBarkTarget(*req.Key)
			if err != nil {
				writeError(w, http.StatusBadRequest, err.Error())
				return
			}
			cfg.Server, *req.Key = server, key
		}
	}
	if req.Secret != nil {
		*req.Secret = strings.TrimSpace(*req.Secret)
	}
	if err := s.Settings.SetBark(r.Context(), cfg, req.Key, req.Secret); err != nil {
		switch {
		case errors.Is(err, settings.ErrRetypeBarkKey):
			writeError(w, http.StatusUnprocessableEntity, err.Error())
		case errors.Is(err, settings.ErrInvalidBark):
			writeError(w, http.StatusBadRequest, err.Error())
		default:
			s.serverError(w, err)
		}
		return
	}
	s.noteChannel(r.Context(), notify.KindBark, cfg.Enabled)
	ok(w)
}

func (s *Server) testBark(w http.ResponseWriter, r *http.Request) {
	cfg, err := s.Settings.Notify(r.Context())
	if err != nil {
		s.serverError(w, err)
		return
	}
	if cfg.Bark.Key == "" {
		writeError(w, http.StatusBadRequest, "请先保存 Bark 设备码")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 25*time.Second)
	defer cancel()
	start := time.Now()
	if err := s.Notifier.Send(ctx, notify.KindBark, cfg, notify.TestNote(notify.KindBark)); err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]int64{"latencyMs": time.Since(start).Milliseconds()})
}
