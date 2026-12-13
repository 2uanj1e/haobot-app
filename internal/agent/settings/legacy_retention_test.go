package settings

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/f0rmatting/haobot/internal/agent/assistant"
	"github.com/f0rmatting/haobot/internal/agent/store"
)

func TestForeverRollback(t *testing.T) {
	for _, migrate := range []bool{true, false} {
		s, db := open(t)
		ctx := t.Context()
		if migrate {
			if err := db.SetSetting(ctx, keyAssistant, `{"keepDays":-1,"ownerName":"X","future":42}`); err != nil {
				t.Fatal(err)
			}
		} else {
			cfg := assistant.DefaultConfig()
			cfg.KeepDays = -1
			if err := s.SetAssistant(ctx, cfg, nil); err != nil {
				t.Fatal(err)
			}
		}
		cfg, err := s.Assistant(ctx)
		if err != nil || cfg.KeepDays != -1 {
			t.Fatal("forever lost")
		}
		raw, _ := db.Setting(ctx, keyAssistant)
		var legacy struct {
			KeepDays    int
			KeepForever bool
			Future      int
		}
		if err := json.Unmarshal([]byte(raw), &legacy); err != nil {
			t.Fatal(err)
		}
		now := time.Now()
		rec, err := db.StartCall(ctx, store.CallRecord{StartedAt: now.AddDate(-9, 0, 0)})
		if err != nil {
			t.Fatal(err)
		}
		if err = db.SetCallRecording(ctx, rec.ID, "protected.wav"); err != nil {
			t.Fatal(err)
		}
		paths, err := db.ExpireRecordings(ctx, now.AddDate(0, 0, -legacy.KeepDays))
		if err != nil || len(paths) != 0 || legacy.KeepDays != 3650 || !legacy.KeepForever || migrate && legacy.Future != 42 {
			t.Errorf("legacy days=%d would delete %d protected files", legacy.KeepDays, len(paths))
		}
		cfg.KeepDays = 30
		if err := s.SetAssistant(ctx, cfg, nil); err != nil {
			t.Fatal(err)
		}
		got, err := s.Assistant(ctx)
		if err != nil || got.KeepDays != 30 {
			t.Fatal("finite duration not restored")
		}
	}
}
