package settings

import (
	"context"
	"errors"
	"fmt"

	"github.com/f0rmatting/haobot/internal/agent/notify"
)

const (
	keyBark       = "notify.bark"
	keyBarkDevice = "notify.bark.key"
	keyBarkSecret = "notify.bark.secret"
)

// ErrInvalidBark marks a Bark configuration rejected before saving.
var ErrInvalidBark = errors.New("Bark 设置无效")

// ErrRetypeBarkKey refuses to keep a stored device key for another push server.
var ErrRetypeBarkKey = errors.New("服务器换了：为了防止已保存的设备码被发到别的服务器，请重新填写设备码")

func (s *Settings) bark(ctx context.Context) (notify.BarkConfig, error) {
	var cfg notify.BarkConfig
	if _, err := s.getJSON(ctx, keyBark, &cfg); err != nil {
		return cfg, err
	}
	var err error
	if cfg.Key, err = s.secret(ctx, keyBarkDevice); err != nil {
		return cfg, fmt.Errorf("读取 Bark 设备码：%w", err)
	}
	if cfg.Secret, err = s.secret(ctx, keyBarkSecret); err != nil {
		return cfg, fmt.Errorf("读取 Bark 加密密钥：%w", err)
	}
	return cfg, nil
}

// BarkUpdate replaces the channel settings together and changes each sound
// and credential independently. Nil fields keep their stored values.
type BarkUpdate struct {
	Channel             *notify.BarkConfig // enabled, server, link and openApp only
	Key, Secret         *string
	CallSound, SMSSound *string
}

// SetBark saves a complete configuration, retaining omitted credentials.
func (s *Settings) SetBark(ctx context.Context, cfg notify.BarkConfig, key, secret *string) error {
	return s.UpdateBark(ctx, BarkUpdate{
		Channel: &cfg, Key: key, Secret: secret, CallSound: &cfg.CallSound, SMSSound: &cfg.SMSSound,
	})
}

// UpdateBark merges omitted values under the same lock as validation and storage.
func (s *Settings) UpdateBark(ctx context.Context, change BarkUpdate) (err error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	var stored notify.BarkConfig
	if _, err := s.getJSON(ctx, keyBark, &stored); err != nil {
		return err
	}
	cfg := stored
	if c := change.Channel; c != nil {
		cfg.Enabled, cfg.Server, cfg.Link, cfg.OpenApp = c.Enabled, c.Server, c.Link, c.OpenApp
	}
	if change.CallSound != nil {
		cfg.CallSound = *change.CallSound
	}
	if change.SMSSound != nil {
		cfg.SMSSound = *change.SMSSound
	}

	credentials := []struct {
		name     string
		input    *string
		value    *string
		previous string
	}{
		{name: keyBarkDevice, input: change.Key, value: &cfg.Key},
		{name: keyBarkSecret, input: change.Secret, value: &cfg.Secret},
	}
	for i := range credentials {
		c := &credentials[i]
		c.previous, err = s.store.Setting(ctx, c.name)
		if err != nil {
			return err
		}
		if c.input != nil {
			*c.value = *c.input
		} else if *c.value, err = s.box.Open(c.previous); err != nil {
			return err
		}
	}
	if err := cfg.Validate(); err != nil {
		return fmt.Errorf("%w：%s", ErrInvalidBark, err)
	}
	if change.Key == nil && cfg.Key != "" && cfg.Host() != stored.Host() {
		return ErrRetypeBarkKey
	}

	s.push = nil
	for _, c := range credentials {
		if c.input == nil {
			continue
		}
		if err := s.setSecret(ctx, c.name, *c.value); err != nil {
			return err
		}
		// The store writes one setting at a time. Restore this sealed value
		// if a later write fails, even if the request has been cancelled.
		defer func() {
			if err != nil {
				err = errors.Join(err, s.store.SetSetting(context.WithoutCancel(ctx), c.name, c.previous))
			}
		}()
	}
	return s.setJSON(ctx, keyBark, cfg)
}
