package store

import (
	"database/sql"
	"errors"
	"path/filepath"
	"testing"
	"time"
)

func TestAppDevices(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "old.db")
	old, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	// Create the upstream schema with an existing setting, before app_devices existed.
	if _, err := old.Exec(schema); err != nil {
		t.Fatal(err)
	}
	if _, err := old.Exec("INSERT INTO settings (key, value) VALUES ('existing', 'kept')"); err != nil {
		t.Fatal(err)
	}
	if err := old.Close(); err != nil {
		t.Fatal(err)
	}
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if v, err := s.Setting(ctx, "existing"); err != nil || v != "kept" {
		t.Fatal("existing setting lost during migration", err)
	}
	now := time.Unix(1700000000, 0)
	if err := s.AddAppDevice(ctx, "甲", "hash-a", now); err != nil {
		t.Fatal(err)
	}
	if err := s.AddAppDevice(ctx, "乙", "hash-b", now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if err := s.AddAppDevice(ctx, "重复", "hash-a", now); err == nil {
		t.Fatal("duplicate token hash accepted")
	}
	for _, tc := range []struct{ after, seen time.Duration }{
		{10 * time.Minute, 0}, {time.Hour, 0}, {2 * time.Hour, 2 * time.Hour},
	} {
		d, err := s.AppDeviceByToken(ctx, "hash-a", now.Add(tc.after))
		if err != nil || !d.CreatedAt.Equal(now) || !d.LastSeenAt.Equal(now.Add(tc.seen)) {
			t.Fatalf("lookup after %v: %+v, err=%v", tc.after, d, err)
		}
		items, err := s.AppDevices(ctx)
		if err != nil || len(items) != 2 {
			t.Fatalf("list after %v: %d phones, err=%v", tc.after, len(items), err)
		}
		first, second := "乙", "甲"
		if tc.seen > 0 {
			first, second = "甲", "乙"
		}
		if items[0].Name != first || items[1].Name != second || (items[0] != d && items[1] != d) {
			t.Fatalf("list after %v: %+v", tc.after, items)
		}
	}
	d, err := s.AppDeviceByToken(ctx, "hash-a", now)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteAppDevice(ctx, d.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AppDeviceByToken(ctx, "hash-a", now); !errors.Is(err, ErrNotFound) {
		t.Fatalf("lookup after removal: %v", err)
	}
	if err := s.DeleteAppDevice(ctx, d.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("delete missing phone: %v", err)
	}
}
