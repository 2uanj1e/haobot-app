package store

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// Never reuse a removed ID: a browser may still display it or be watching for a new phone.
const appSchema = `
CREATE TABLE IF NOT EXISTS app_devices (
	id           INTEGER PRIMARY KEY AUTOINCREMENT,
	name         TEXT NOT NULL,
	token_hash   TEXT NOT NULL UNIQUE,
	created_at   INTEGER NOT NULL,
	last_seen_at INTEGER NOT NULL
);
` + appPushSchema

type AppDevice struct {
	ID         int64     `json:"id"`
	Name       string    `json:"name"`
	CreatedAt  time.Time `json:"createdAt"`
	LastSeenAt time.Time `json:"lastSeenAt"`
}

func (s *Store) AddAppDevice(ctx context.Context, name, tokenHash string, now time.Time) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO app_devices (name, token_hash, created_at, last_seen_at)
		VALUES (?, ?, ?, ?)`, name, tokenHash, now.Unix(), now.Unix())
	return err
}

func scanAppDevice(row scanner) (AppDevice, error) {
	var d AppDevice
	var created, seen int64
	if err := row.Scan(&d.ID, &d.Name, &created, &seen); err != nil {
		return d, err
	}
	d.CreatedAt, d.LastSeenAt = time.Unix(created, 0), time.Unix(seen, 0)
	return d, nil
}

func (s *Store) AppDevices(ctx context.Context) ([]AppDevice, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, name, created_at, last_seen_at FROM app_devices
		ORDER BY last_seen_at DESC, id DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	devices := []AppDevice{}
	for rows.Next() {
		d, err := scanAppDevice(rows)
		if err != nil {
			return nil, err
		}
		devices = append(devices, d)
	}
	return devices, rows.Err()
}

// AppDeviceByToken records use at most once an hour. A normal lookup only reads.
func (s *Store) AppDeviceByToken(ctx context.Context, tokenHash string, now time.Time) (AppDevice, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return AppDevice{}, err
	}
	defer tx.Rollback()
	d, err := scanAppDevice(tx.QueryRowContext(ctx, `SELECT id, name, created_at, last_seen_at FROM app_devices
		WHERE token_hash = ?`, tokenHash))
	if errors.Is(err, sql.ErrNoRows) {
		return AppDevice{}, ErrNotFound
	}
	if err != nil {
		return AppDevice{}, err
	}
	if now.Add(-time.Hour).Unix() > d.LastSeenAt.Unix() {
		if _, err := tx.ExecContext(ctx, `UPDATE app_devices SET last_seen_at = ? WHERE id = ?`, now.Unix(), d.ID); err != nil {
			return AppDevice{}, err
		}
		d.LastSeenAt = time.Unix(now.Unix(), 0)
	}
	return d, tx.Commit()
}

func (s *Store) DeleteAppDevice(ctx context.Context, id int64) error {
	_, err := s.DeleteAppDeviceReturningName(ctx, id)
	return err
}

// DeleteAppDeviceReturningName identifies the phone for the removal event in
// the same statement, and drops its push registration with it.
func (s *Store) DeleteAppDeviceReturningName(ctx context.Context, id int64) (string, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	var name string
	err = tx.QueryRowContext(ctx, `DELETE FROM app_devices WHERE id = ? RETURNING name`, id).Scan(&name)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNotFound
	}
	if err != nil {
		return "", err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM app_push WHERE device_id = ?`, id); err != nil {
		return "", err
	}
	return name, tx.Commit()
}
