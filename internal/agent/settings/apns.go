package settings

import (
	"context"
	"crypto/ecdsa"
	"encoding/base64"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/f0rmatting/haobot/internal/agent/apns"
	"github.com/f0rmatting/haobot/internal/agent/notify"
	"github.com/f0rmatting/haobot/internal/agent/store"
)

const (
	keyAPNs    = "notify.apple"     // team and key IDs, in clear
	keyAPNsKey = "notify.apple.key" // the .p8 file, sealed
)

// ErrInvalidAPNs marks Apple push settings rejected before saving.
var ErrInvalidAPNs = errors.New("苹果推送设置无效")

var appleID = regexp.MustCompile(`^[A-Z0-9]{10}$`)

// APNs is the owner's Apple push key. Key is nil until a .p8 is uploaded.
type APNs struct {
	TeamID, KeyID string
	Key           *ecdsa.PrivateKey
}

type apnsIDs struct {
	TeamID string `json:"teamId"`
	KeyID  string `json:"keyId"`
}

func (s *Settings) APNs(ctx context.Context) (APNs, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var ids apnsIDs
	if _, err := s.getJSON(ctx, keyAPNs, &ids); err != nil {
		return APNs{}, err
	}
	cfg := APNs{TeamID: ids.TeamID, KeyID: ids.KeyID}
	p8, err := s.secret(ctx, keyAPNsKey)
	if err != nil {
		return cfg, fmt.Errorf("读取苹果推送密钥：%w", err)
	}
	if p8 == "" {
		return cfg, nil
	}
	if cfg.Key, err = apns.ParseKey([]byte(p8)); err != nil {
		return cfg, fmt.Errorf("读取苹果推送密钥：%w", err)
	}
	return cfg, nil
}

// appleConfig tells Notify whether a key has been uploaded; s.mu is held.
func (s *Settings) appleConfig(ctx context.Context) (notify.AppleConfig, error) {
	sealed, err := s.store.Setting(ctx, keyAPNsKey)
	return notify.AppleConfig{Configured: sealed != ""}, err
}

// AppleCredentials is the key as apns.Client takes it; false until one is
// uploaded.
func (s *Settings) AppleCredentials(ctx context.Context) (apns.Credentials, bool, error) {
	cfg, err := s.APNs(ctx)
	if err != nil || cfg.Key == nil {
		return apns.Credentials{}, false, err
	}
	return apns.Credentials{TeamID: cfg.TeamID, KeyID: cfg.KeyID, Key: cfg.Key}, true, nil
}

// PushSounds gives the ringtone and message sound the owner chose. They are
// kept with Bark's settings, which the app already changes.
func (s *Settings) PushSounds(ctx context.Context) (call, sms string) {
	cfg, err := s.Notify(ctx)
	if err != nil {
		return "", ""
	}
	return cfg.Bark.CallSound, cfg.Bark.SMSSound
}

// SetAPNs saves the IDs and, when p8 is not nil, a new key file. A nil p8
// keeps the stored file; there must be one.
func (s *Settings) SetAPNs(ctx context.Context, teamID, keyID string, p8 *string) (err error) {
	teamID, keyID = strings.TrimSpace(teamID), strings.TrimSpace(keyID)
	if !appleID.MatchString(teamID) {
		return fmt.Errorf("%w：团队编号应为 10 位大写字母或数字", ErrInvalidAPNs)
	}
	if !appleID.MatchString(keyID) {
		return fmt.Errorf("%w：密钥编号应为 10 位大写字母或数字", ErrInvalidAPNs)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	previous, err := s.store.Setting(ctx, keyAPNsKey)
	if err != nil {
		return err
	}
	if p8 == nil {
		if previous == "" {
			return fmt.Errorf("%w：请上传推送密钥文件", ErrInvalidAPNs)
		}
	} else {
		if _, err := apns.ParseKey([]byte(*p8)); err != nil {
			return fmt.Errorf("%w：%s", ErrInvalidAPNs, err)
		}
		if err := s.setSecret(ctx, keyAPNsKey, strings.TrimSpace(*p8)+"\n"); err != nil {
			return err
		}
		// Put the old file back if the IDs cannot be written with it.
		defer func() {
			if err != nil {
				err = errors.Join(err, s.store.SetSetting(context.WithoutCancel(ctx), keyAPNsKey, previous))
			}
		}()
	}
	s.push = nil
	return s.setJSON(ctx, keyAPNs, apnsIDs{TeamID: teamID, KeyID: keyID})
}

// DeleteAPNs forgets the key and its IDs. Phones keep their registrations.
func (s *Settings) DeleteAPNs(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.push = nil
	if err := s.store.SetSetting(ctx, keyAPNsKey, ""); err != nil {
		return err
	}
	return s.store.SetSetting(ctx, keyAPNs, "")
}

// SavePhonePush registers a phone's push tokens with its 32-byte content key,
// which is sealed before it reaches the database.
func (s *Settings) SavePhonePush(ctx context.Context, p store.AppPush, key []byte) error {
	if len(key) != 32 {
		return errors.New("推送加密密钥应为 32 字节")
	}
	sealed, err := s.box.Seal(base64.StdEncoding.EncodeToString(key))
	if err != nil {
		return err
	}
	p.SealedKey = sealed
	return s.store.SaveAppPush(ctx, p)
}

// PhonePushes returns every registered phone with its content key opened. A
// registration that cannot be opened is skipped and shown to the owner, so
// one damaged row does not stop pushes to the other phones.
func (s *Settings) PhonePushes(ctx context.Context) ([]notify.ApplePhone, error) {
	rows, err := s.store.AppPushes(ctx)
	if err != nil {
		return nil, err
	}
	phones := make([]notify.ApplePhone, 0, len(rows))
	for _, r := range rows {
		key, err := s.openPushKey(r.SealedKey)
		if err != nil {
			if err := s.store.SetAppPushError(ctx, r.DeviceID, "推送登记损坏，请在手机上重新打开号码托管", time.Now()); err != nil {
				return nil, err
			}
			continue
		}
		phones = append(phones, notify.ApplePhone{
			ID: r.DeviceID, Name: r.Name, AlertToken: r.AlertToken, VoIPToken: r.VoIPToken,
			Topic: r.Topic, Env: apns.Env(r.Env), Key: key,
		})
	}
	return phones, nil
}

func (s *Settings) openPushKey(sealed string) ([]byte, error) {
	encoded, err := s.box.Open(sealed)
	if err != nil {
		return nil, err
	}
	key, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil || len(key) != 32 {
		return nil, errors.New("推送加密密钥损坏")
	}
	return key, nil
}
