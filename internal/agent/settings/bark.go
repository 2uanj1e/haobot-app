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

// SetBark saves the validated Bark settings. A nil key or secret keeps the
// stored value, and an empty one removes it.
func (s *Settings) SetBark(ctx context.Context, cfg notify.BarkConfig, key, secret *string) (err error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	credentials := []struct {
		name     string
		input    *string
		value    *string
		previous string
	}{
		{name: keyBarkDevice, input: key, value: &cfg.Key},
		{name: keyBarkSecret, input: secret, value: &cfg.Secret},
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
	if key == nil && cfg.Key != "" {
		var stored notify.BarkConfig
		if _, err := s.getJSON(ctx, keyBark, &stored); err != nil {
			return err
		}
		if cfg.Host() != stored.Host() {
			return ErrRetypeBarkKey
		}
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
