package assistant

import "testing"

func TestRetentionValidation(t *testing.T) {
	for _, days := range []int{-2, -1, 0, 1, 7, 90, 365, 3650, 3651} {
		cfg := DefaultConfig()
		cfg.KeepDays = days
		cfg.Normalize()
		want := days
		if days == 0 {
			want = 90
		}
		if cfg.KeepDays != want || (cfg.Validate() == nil) != (days >= -1 && days <= 3650) {
			t.Errorf("keepDays=%d normalized to %d, validation error %v", days, cfg.KeepDays, cfg.Validate())
		}
	}
}
