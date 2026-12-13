package callrules

import (
	"testing"
	"time"
)

func at(t *testing.T, s string) time.Time {
	t.Helper()
	v, err := time.ParseInLocation("2006-01-02 15:04", s, Zone)
	if err != nil {
		t.Fatal(err)
	}
	return v.UTC()
}

func TestQuietHours(t *testing.T) {
	c := DefaultConfig()
	c.Quiet = Quiet{Enabled: true, From: "23:00", To: "07:00"}
	if !c.Decide("", time.Date(2026, 12, 13, 19, 0, 0, 0, time.UTC)).Quiet {
		t.Fatal("19:00 UTC must be quiet at 03:00 in Beijing")
	}
	for _, tc := range []struct {
		when  string
		quiet bool
	}{
		{"2026-12-13 22:59", false}, {"2026-12-13 23:00", true}, {"2026-12-14 03:00", true},
		{"2026-12-14 06:59", true}, {"2026-12-14 07:00", false}, {"2026-12-14 12:00", false},
	} {
		if got := c.Decide("13800001001", at(t, tc.when)).Quiet; got != tc.quiet {
			t.Errorf("%s：免打扰 = %v，应为 %v", tc.when, got, tc.quiet)
		}
	}
	c.Quiet = Quiet{Enabled: true, From: "12:00", To: "14:00"}
	if !c.Decide("", at(t, "2026-12-14 13:00")).Quiet || c.Decide("", at(t, "2026-12-14 14:00")).Quiet {
		t.Error("不跨半夜的时段算错了")
	}
}

func TestQuietOverride(t *testing.T) {
	c := DefaultConfig()
	noon := at(t, "2026-12-14 12:00")
	check := func(now time.Time, want Decision) {
		t.Helper()
		if got := c.Decide("", now); got != want {
			t.Fatalf("at %v: %+v, want %+v", now, got, want)
		}
	}
	quiet := Decision{Assistant, true}
	check(noon, Decision{})
	c.Quiet.Override = "on"
	check(noon.Add(24*time.Hour), quiet)
	c.Quiet.Until = "2026-12-14T12:00:00+08:00"
	check(noon.Add(-time.Nanosecond), quiet)
	check(noon, Decision{})
	c.Quiet.Enabled = true
	check(noon.Add(12*time.Hour), quiet) // expired override falls back to the schedule
	c.Quiet.Until = "bad"
	check(noon, Decision{})
	c.Quiet.Override, c.Quiet.Until = "", ""
	check(noon, Decision{})
	check(noon.Add(12*time.Hour), quiet)
}

func TestFocusExpiry(t *testing.T) {
	c := DefaultConfig()
	now := at(t, "2026-12-14 12:00")
	c.Quiet.Override, c.Quiet.Source = "on", "focus"
	c.Quiet.normalizeOverride(now)
	limit := now.Add(16 * time.Hour)
	c.Quiet.normalizeOverride(now.Add(time.Hour)) // unrelated edits must not extend it
	if c.Quiet.Until != limit.Format(time.RFC3339) || !c.Decide("", limit.Add(-time.Nanosecond)).Quiet || c.Decide("", limit).Quiet {
		t.Fatalf("focus expiry: %+v", c.Quiet)
	}
	c.Rules = []Rule{{Number: "101", Action: Ring}}
	if got := c.Decide("101", now); got != (Decision{Ring, true}) {
		t.Fatalf("rule precedence: %+v", got)
	}
}

func TestDecide(t *testing.T) {
	c := DefaultConfig()
	if c.Rules == nil || len(c.Rules) != 0 || c.Decline != "assistant" || c.Quiet != (Quiet{From: "23:00", To: "07:00"}) {
		t.Fatalf("defaults: %+v", c)
	}
	c.Rules = []Rule{{Number: "+86 138-0000-1001", Action: Ring}, {Number: "", Action: Hangup}}
	c.Normalize()
	c.Quiet.Enabled = true
	for _, tc := range []struct {
		number, when string
		want         Decision
	}{
		{"13800001001", "03:00", Decision{Ring, true}}, {"0086 (138) 0000-1001", "13:00", Decision{Ring, false}},
		{"", "03:00", Decision{Hangup, true}}, {"13900000002", "03:00", Decision{Assistant, true}},
		{"13900000002", "13:00", Decision{Default, false}},
	} {
		if got := c.Decide(tc.number, at(t, "2026-12-14 "+tc.when)); got != tc.want {
			t.Errorf("%s %s: %+v, want %+v", tc.number, tc.when, got, tc.want)
		}
	}
	c.Quiet.Enabled = false
	if got := c.Decide("13900000002", at(t, "2026-12-14 03:00")); got != (Decision{Default, false}) {
		t.Errorf("disabled quiet: %+v", got)
	}
}

func TestValidate(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*Config)
		want   string
	}{
		{"action", func(c *Config) { c.Rules = []Rule{{Action: "bad"}} }, "规则只能是始终响铃、交给 AI 或直接挂断"},
		{"duplicate", func(c *Config) {
			c.Rules = []Rule{{Number: "+86 138-0000-1001", Action: Ring}, {Number: "13800001001", Action: Hangup}}
		}, "138 0000 1001 已经有规则了"},
		{"limit", func(c *Config) { c.Rules = make([]Rule, 201) }, "规则最多 200 条"},
		{"short", func(c *Config) { c.Quiet.From = "7:00" }, "时间要写成 07:00 这样"},
		{"late", func(c *Config) { c.Quiet.To = "24:00" }, "时间要写成 07:00 这样"},
		{"equal", func(c *Config) { c.Quiet.To = c.Quiet.From }, "免打扰的开始和结束不能一样"},
		{"decline", func(c *Config) { c.Decline = "bad" }, "拒接时只能交给 AI 或直接挂断"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := DefaultConfig()
			tc.change(&c)
			c.Normalize()
			err := c.Validate()
			if err == nil || err.Error() != tc.want {
				t.Fatalf("validation: %v", err)
			}
		})
	}
}
