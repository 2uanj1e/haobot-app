// Package callrules applies the owner's incoming-call rules in Beijing time.
package callrules

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
	_ "time/tzdata"
	"unicode"
)

type Action string

const (
	Default       Action = ""
	Ring          Action = "ring"
	Assistant     Action = "assistant"
	Hangup        Action = "hangup"
	HandledByRule        = "rule"
)

type Rule struct {
	Number string `json:"number"`
	Action Action `json:"action"`
	Note   string `json:"note"`
}

type Quiet struct {
	Enabled  bool   `json:"enabled"`
	From     string `json:"from"`
	To       string `json:"to"`
	Override string `json:"override"`
	Until    string `json:"until"`
	Source   string `json:"source"`
}

// Anchor the safety deadline on write. Reads and unrelated edits must never
// move it forward if the phone misses a Focus-off automation.
func (q *Quiet) normalizeOverride(now time.Time) {
	switch q.Override {
	case "":
		q.Source, q.Until = "", ""
	case "on":
		if q.Source == "" {
			q.Source = "manual"
		}
		if q.Source == "focus" && q.Until == "" {
			q.Until = now.UTC().Add(16 * time.Hour).Format(time.RFC3339Nano)
		}
	}
}

func (q Quiet) active(now time.Time) bool {
	if q.Override == "on" {
		if q.Until == "" {
			return true
		}
		if until, err := time.Parse(time.RFC3339, q.Until); err == nil && now.Before(until) {
			return true
		}
	}
	if !q.Enabled {
		return false
	}
	hm := now.In(Zone).Format("15:04")
	if q.From > q.To {
		return hm >= q.From || hm < q.To
	}
	return hm >= q.From && hm < q.To
}

type Config struct {
	Rules   []Rule `json:"rules"`
	Quiet   Quiet  `json:"quiet"`
	Decline string `json:"decline"`
}

type Decision struct {
	Action Action
	Quiet  bool
}

// Zone is available even on systems without a zoneinfo directory.
var Zone = func() *time.Location {
	z, err := time.LoadLocation("Asia/Shanghai")
	if err != nil {
		panic(err)
	}
	return z
}()

func DefaultConfig() Config {
	return Config{Rules: []Rule{}, Quiet: Quiet{From: "23:00", To: "07:00"}, Decline: "assistant"}
}

var mobile = regexp.MustCompile(`^1[3-9][0-9]{9}$`)

func Clean(number string) string {
	n := strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) || r == '-' || r == '(' || r == ')' {
			return -1
		}
		return r
	}, number)
	for _, prefix := range []string{"+86", "0086"} {
		if rest, ok := strings.CutPrefix(n, prefix); ok && mobile.MatchString(rest) {
			return rest
		}
	}
	return n
}

func (c *Config) Normalize() {
	c.Quiet.normalizeOverride(time.Now())
	if c.Rules == nil {
		c.Rules = []Rule{}
	}
	for i := range c.Rules {
		r := &c.Rules[i]
		r.Number = Clean(r.Number)
		note := []rune(strings.TrimSpace(r.Note))
		r.Note = string(note[:min(len(note), 40)])
	}
}

func (c Config) Validate() error {
	if len(c.Rules) > 200 {
		return errors.New("规则最多 200 条")
	}
	seen := make(map[string]bool, len(c.Rules))
	for _, r := range c.Rules {
		switch r.Action {
		case Ring, Assistant, Hangup:
		default:
			return errors.New("规则只能是始终响铃、交给 AI 或直接挂断")
		}
		n := Clean(r.Number)
		if seen[n] {
			switch {
			case mobile.MatchString(n):
				n = n[:3] + " " + n[3:7] + " " + n[7:]
			case n == "":
				n = "隐藏号码"
			}
			return fmt.Errorf("%s 已经有规则了", n)
		}
		seen[n] = true
	}
	for _, v := range []string{c.Quiet.From, c.Quiet.To} {
		if _, err := time.Parse("15:04", v); len(v) != 5 || err != nil {
			return errors.New("时间要写成 07:00 这样")
		}
	}
	if c.Quiet.From == c.Quiet.To {
		return errors.New("免打扰的开始和结束不能一样")
	}
	if c.Quiet.Override != "" && c.Quiet.Override != "on" {
		return errors.New("临时免打扰状态无效")
	}
	if c.Quiet.Source != "" && c.Quiet.Source != "manual" && c.Quiet.Source != "focus" {
		return errors.New("免打扰来源无效")
	}
	if c.Quiet.Until != "" {
		if _, err := time.Parse(time.RFC3339, c.Quiet.Until); err != nil {
			return errors.New("免打扰截止时间无效")
		}
	}
	if c.Decline != "assistant" && c.Decline != "hangup" {
		return errors.New("拒接时只能交给 AI 或直接挂断")
	}
	return nil
}

func (c Config) Decide(number string, now time.Time) Decision {
	d := Decision{Quiet: c.Quiet.active(now)}
	if d.Quiet {
		d.Action = Assistant
	}
	n := Clean(number)
	for _, r := range c.Rules {
		if Clean(r.Number) == n {
			d.Action = r.Action
			break
		}
	}
	return d
}
