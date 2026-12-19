package web

import (
	"cmp"
	"context"
	"encoding/json"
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
	Link      string   `json:"link"`
	OpenApp   bool     `json:"openApp"`
	CallSound string   `json:"callSound"`
	SMSSound  string   `json:"smsSound"`
	Sounds    []string `json:"sounds"`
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
		CallSound: cfg.CallSoundChoice(), SMSSound: cfg.SMSSound, Sounds: notify.BarkSounds,
		HasKey: cfg.Key != "", KeyHint: hint, HasSecret: cfg.Secret != "",
	}
}

// An omitted sound keeps its current value. An explicit "" resets it.
// Reject null and other non-string inputs.
type barkSound struct{ value *string }

func (s *barkSound) UnmarshalJSON(data []byte) error {
	if err := json.Unmarshal(data, &s.value); err != nil || s.value == nil {
		return errors.New("铃声名称应为字符串")
	}
	return nil
}

// putBark replaces the web form's channel settings together. Phones can
// change only the sounds, never the destination or credentials.
func (s *Server) putBark(w http.ResponseWriter, r *http.Request) {
	if _, phone := r.Context().Value(phoneIDKey{}).(int64); phone {
		var sounds struct {
			CallSound barkSound `json:"callSound"`
			SMSSound  barkSound `json:"smsSound"`
		}
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBody))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&sounds); err != nil || (sounds.CallSound.value == nil && sounds.SMSSound.value == nil) {
			writeError(w, http.StatusBadRequest, "手机 App 只能设置来电铃声和短信铃声")
			return
		}
		s.saveBark(w, r, settings.BarkUpdate{CallSound: sounds.CallSound.value, SMSSound: sounds.SMSSound.value})
		return
	}
	var req struct {
		notify.BarkConfig
		CallSound barkSound `json:"callSound"`
		SMSSound  barkSound `json:"smsSound"`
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
	s.saveBark(w, r, settings.BarkUpdate{
		Channel: &cfg, Key: req.Key, Secret: req.Secret,
		CallSound: req.CallSound.value, SMSSound: req.SMSSound.value,
	})
}

func (s *Server) saveBark(w http.ResponseWriter, r *http.Request, change settings.BarkUpdate) {
	if err := s.Settings.UpdateBark(r.Context(), change); err != nil {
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
	if change.Channel != nil {
		s.noteChannel(r.Context(), notify.KindBark, change.Channel.Enabled)
	}
	ok(w)
}

func (s *Server) testBark(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Sound barkSound `json:"sound"`
		Call  bool      `json:"call"`
	}
	if !decode(w, r, &req) {
		return
	}
	cfg, err := s.Settings.Notify(r.Context())
	if err != nil {
		s.serverError(w, err)
		return
	}
	if cfg.Bark.Key == "" {
		writeError(w, http.StatusBadRequest, "请先保存 Bark 设备码")
		return
	}
	note := notify.TestNote(notify.KindBark)
	if req.Sound.value != nil {
		sound := *req.Sound.value
		if valid := notify.ValidBarkSound(sound) || (req.Call && notify.ValidCallSound(sound)); !valid {
			writeError(w, http.StatusBadRequest, "铃声无效，请选择 Bark 自带铃声或 Bark 默认")
			return
		}
		// Override only this send's copy, using the real event's delivery options.
		if req.Call {
			cfg.Bark.CallSound = sound
			note = notify.Note{Event: notify.EventRinging, Title: "铃声试听：" + cfg.Bark.EffectiveCallSound(), Body: "来电铃声试听"}
		} else {
			cfg.Bark.SMSSound = sound
			note = notify.Note{Event: notify.EventSMS, Title: "铃声试听：" + cmp.Or(sound, "Bark 默认"), Body: "短信铃声试听"}
		}
	}
	ctx, cancel := context.WithTimeout(r.Context(), 25*time.Second)
	defer cancel()
	start := time.Now()
	if err := s.Notifier.Send(ctx, notify.KindBark, cfg, note); err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]int64{"latencyMs": time.Since(start).Milliseconds()})
}
