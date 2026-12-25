package notify

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/f0rmatting/haobot/internal/agent/service"
)

func testOutage(since time.Time, over bool) service.Outage {
	o := service.Outage{ID: "k7", DeviceID: testCard, Device: "主号", Since: since, Reason: "主机没登记上，还在重试：连不上运营商", CanSwitch: true}
	if over {
		o.Until, o.CanSwitch = since.Add(65*time.Minute), false
	}
	return o
}

func TestOutagePush(t *testing.T) {
	cfg := Config{
		Rules: DefaultRules(), Telegram: testConfig(""), Apple: AppleConfig{Configured: true},
		Bark: BarkConfig{Enabled: true, Key: barkTestKey, OpenApp: true},
	}
	n := Notifier{Config: func(context.Context) (Config, error) { return cfg, nil }}
	n.init()
	since := time.Now().Add(-5 * time.Minute)
	n.Outage(testOutage(since, false), false)
	for _, k := range []Kind{KindApple, KindBark, KindTelegram} {
		if len(n.queues[k]) != 1 {
			t.Errorf("%s: %d notes", k, len(n.queues[k]))
		}
	}
	bark := func(note Note) map[string]string {
		t.Helper()
		f, err := barkPayload(cfg.Bark, note)
		if err != nil {
			t.Fatal(err)
		}
		return f
	}
	loud := bark(<-n.queues[KindBark])
	if loud["title"] != "⚠️ 接不到电话 · 主号" || loud["id"] != "outage-k7" || !strings.Contains(loud["body"], "已经 5 分钟") {
		t.Errorf("bark %v", loud)
	}
	absentBarkFields(t, loud, "level", "call")
	// Its end replaces it, silently in quiet mode.
	n.Outage(testOutage(since, true), true)
	quiet := bark(<-n.queues[KindBark])
	if quiet["title"] != "✅ 电话恢复了 · 主号" || quiet["id"] != "outage-k7" || quiet["level"] != "passive" {
		t.Errorf("bark %v", quiet)
	}
	<-n.queues[KindApple]
	f := &fakeAPNs{}
	a, _ := newApple(f, testPhone(1))
	if err := a.Send(t.Context(), <-n.queues[KindApple]); err != nil {
		t.Fatal(err)
	}
	if p := f.sent()[0]; p.Priority != 5 {
		t.Errorf("a quiet outage alerts: %+v", p)
	}

	cfg.Rules.SkipOutages = true
	n.Outage(testOutage(since, false), false)
	if len(n.queues[KindApple])+len(n.queues[KindBark]) != 0 {
		t.Error("pushed although the rules say not to")
	}
}

// What the push says goes with what the card's page says.
func TestOutageAdvice(t *testing.T) {
	now := time.Now()
	module := service.Outage{Since: now.Add(-5 * time.Minute), Reason: "模组自带的 VoLTE 关着", CanRetry: true}
	if n := OutageNote(module, false, now); !strings.Contains(n.Body, "「再试一次」") || strings.Contains(n.Body, "改成走模组") {
		t.Errorf("%q", n.Body)
	}
	module.Until, module.CanRetry, module.Left = now, false, "模组自带的 VoLTE 还没就绪，可能接不到电话"
	if n := OutageNote(module, false, now); n.Title != "电话可能恢复了" || !strings.Contains(n.Body, module.Left) || strings.Contains(n.Body, "正常了") {
		t.Errorf("%q: %q", n.Title, n.Body)
	}
}

func TestOutageTimes(t *testing.T) {
	day := time.Date(2026, 12, 20, 23, 50, 0, 0, time.Local)
	for _, tc := range []struct {
		until time.Time
		want  string
	}{
		{day.Add(20 * time.Second), "23:50 到 23:50 接不到电话（1 分钟）"},
		{day.Add(2 * time.Hour), "12-20 23:50 到 01:50 接不到电话（2 小时）"},
	} {
		if got := OutageNote(service.Outage{Since: day, Until: tc.until}, false, tc.until).Body; !strings.HasPrefix(got, tc.want) {
			t.Errorf("%q, want %q", got, tc.want)
		}
	}
}
