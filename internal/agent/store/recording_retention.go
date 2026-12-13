package store

import (
	"context"
	"time"
)

// ExpiredRecordingLinks groups old calls by file in one scan. A newer
// reference protects the file, but the older calls still lose their links.
func (s *Store) ExpiredRecordingLinks(ctx context.Context, before time.Time) (map[string][]int64, map[string]bool, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, recording, started_at < ? FROM calls WHERE recording <> '' ORDER BY id`, before.Unix())
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	old := make(map[string][]int64)
	keep := make(map[string]bool)
	for rows.Next() {
		var id int64
		var path string
		var expired bool
		if err := rows.Scan(&id, &path, &expired); err != nil {
			return nil, nil, err
		}
		if expired {
			old[path] = append(old[path], id)
		} else {
			keep[path] = true
		}
	}
	return old, keep, rows.Err()
}

// ClearRecordingLinks changes only the specific references just processed.
// Never include a call that arrived after the expiry scan.
func (s *Store) ClearRecordingLinks(ctx context.Context, links map[string][]int64) error {
	if len(links) == 0 {
		return nil
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	stmt, err := tx.PrepareContext(ctx, `UPDATE calls SET recording = '' WHERE id = ? AND recording = ?`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	for path, ids := range links {
		for _, id := range ids {
			if _, err := stmt.ExecContext(ctx, id, path); err != nil {
				return err
			}
		}
	}
	return tx.Commit()
}
