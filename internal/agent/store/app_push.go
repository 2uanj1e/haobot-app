package store

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// One row per paired phone that registered for Apple pushes. push_key is the
// phone's content key, sealed by settings; the store never sees it in clear.
const appPushSchema = `
CREATE TABLE IF NOT EXISTS app_push (
	device_id     INTEGER PRIMARY KEY,
	alert_token   TEXT NOT NULL DEFAULT '',
	voip_token    TEXT NOT NULL DEFAULT '',
	topic         TEXT NOT NULL,
	env           TEXT NOT NULL,
	push_key      TEXT NOT NULL,
	updated_at    INTEGER NOT NULL,
	last_error    TEXT NOT NULL DEFAULT '',
	last_error_at INTEGER NOT NULL DEFAULT 0
);
`

// AppPush is a phone's push registration.
type AppPush struct {
	DeviceID    int64 // app_devices.id
	Name        string
	AlertToken  string
	VoIPToken   string
	Topic       string
	Env         string
	SealedKey   string
	UpdatedAt   time.Time
	LastError   string
	LastErrorAt time.Time
}

// SaveAppPush registers or replaces a phone's push tokens and clears its last
// error. Another phone record holding one of the same tokens is the same app
// paired again, so that record's registration is removed.
func (s *Store) SaveAppPush(ctx context.Context, p AppPush) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `DELETE FROM app_push WHERE device_id != ?
		AND ((? != '' AND alert_token = ?) OR (? != '' AND voip_token = ?))`,
		p.DeviceID, p.AlertToken, p.AlertToken, p.VoIPToken, p.VoIPToken); err != nil {
		return err
	}
	result, err := tx.ExecContext(ctx, `INSERT INTO app_push
		(device_id, alert_token, voip_token, topic, env, push_key, updated_at, last_error, last_error_at)
		SELECT ?, ?, ?, ?, ?, ?, ?, '', 0 WHERE EXISTS (SELECT 1 FROM app_devices WHERE id = ?)
		ON CONFLICT (device_id) DO UPDATE SET alert_token = excluded.alert_token,
			voip_token = excluded.voip_token, topic = excluded.topic, env = excluded.env,
			push_key = excluded.push_key, updated_at = excluded.updated_at, last_error = '', last_error_at = 0`,
		p.DeviceID, p.AlertToken, p.VoIPToken, p.Topic, p.Env, p.SealedKey, p.UpdatedAt.Unix(), p.DeviceID)
	if err != nil {
		return err
	}
	if n, err := result.RowsAffected(); err != nil {
		return err
	} else if n == 0 {
		return ErrNotFound
	}
	return tx.Commit()
}

const appPushColumns = `p.device_id, d.name, p.alert_token, p.voip_token, p.topic, p.env, p.push_key,
	p.updated_at, p.last_error, p.last_error_at FROM app_push p JOIN app_devices d ON d.id = p.device_id`

func scanAppPush(row scanner) (AppPush, error) {
	var p AppPush
	var updated, failed int64
	if err := row.Scan(&p.DeviceID, &p.Name, &p.AlertToken, &p.VoIPToken, &p.Topic, &p.Env, &p.SealedKey,
		&updated, &p.LastError, &failed); err != nil {
		return p, err
	}
	p.UpdatedAt = time.Unix(updated, 0)
	if failed != 0 {
		p.LastErrorAt = time.Unix(failed, 0)
	}
	return p, nil
}

// AppPushes lists the registrations of phones that are still paired.
func (s *Store) AppPushes(ctx context.Context) ([]AppPush, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+appPushColumns+` ORDER BY p.device_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	pushes := []AppPush{}
	for rows.Next() {
		p, err := scanAppPush(rows)
		if err != nil {
			return nil, err
		}
		pushes = append(pushes, p)
	}
	return pushes, rows.Err()
}

func (s *Store) AppPushFor(ctx context.Context, deviceID int64) (AppPush, bool, error) {
	p, err := scanAppPush(s.db.QueryRowContext(ctx, `SELECT `+appPushColumns+` WHERE p.device_id = ?`, deviceID))
	if errors.Is(err, sql.ErrNoRows) {
		return AppPush{}, false, nil
	}
	return p, err == nil, err
}

// ForgetAppPushToken clears a token Apple has retired, unless the phone has
// registered a new one since.
func (s *Store) ForgetAppPushToken(ctx context.Context, deviceID int64, voip bool, token string) error {
	column := "alert_token"
	if voip {
		column = "voip_token"
	}
	_, err := s.db.ExecContext(ctx, `UPDATE app_push SET `+column+` = '' WHERE device_id = ? AND `+column+` = ?`,
		deviceID, token)
	return err
}

// SetAppPushError records the last failed push to a phone; "" clears it.
func (s *Store) SetAppPushError(ctx context.Context, deviceID int64, msg string, at time.Time) error {
	var stamp int64
	if msg != "" {
		stamp = at.Unix()
	}
	_, err := s.db.ExecContext(ctx, `UPDATE app_push SET last_error = ?, last_error_at = ? WHERE device_id = ?`,
		msg, stamp, deviceID)
	return err
}
