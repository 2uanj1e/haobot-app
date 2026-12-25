package notify

// handoff: tells of a card on which calls cannot come in, and when they can
// again, see service/outage.go.

import (
	"cmp"
	"context"
	"fmt"
	"time"

	"github.com/f0rmatting/haobot/internal/agent/service"
)

// EventOutage marks a card that calls cannot reach, or can again.
const EventOutage Event = "outage"

// Outage pushes an outage of a card, or its end, unless the rules say not
// to. quiet keeps it silent.
func (n *Notifier) Outage(o service.Outage, quiet bool) {
	cfg, err := n.Config(context.Background())
	if err != nil || cfg.Rules.SkipOutages {
		return
	}
	n.enqueue(cfg, OutageNote(o, quiet, time.Now()))
}

// OutageNote describes an outage at now, or its end.
func OutageNote(o service.Outage, quiet bool, now time.Time) Note {
	card := cmp.Or(o.Device, "一张 SIM 卡")
	n := Note{Event: EventOutage, Ref: "outage-" + o.ID, Quiet: quiet, Tags: []string{card},
		CardID: o.DeviceID, CardName: card}
	if !o.Until.IsZero() {
		n.Icon, n.Title, n.Color = "✅", "电话恢复了", "green"
		now := "，现在正常了"
		if o.Left != "" {
			n.Icon, n.Title, n.Color = "⚠️", "电话可能恢复了", "orange"
			now = "。现在：" + o.Left
		}
		n.Body = fmt.Sprintf("%s 到 %s 接不到电话（%s）%s。这期间的来电不会有记录。",
			clock(o.Since, o.Until), clock(o.Until, o.Until), span(o.Until.Sub(o.Since)), now)
		return n
	}
	n.Icon, n.Title, n.Color = "⚠️", "接不到电话", "red"
	n.Body = fmt.Sprintf("从 %s 开始，已经 %s。%s。恢复了会再通知你。", clock(o.Since, now), span(now.Sub(o.Since)), o.Reason)
	switch {
	case o.CanSwitch:
		n.Body += "着急用的话，可以在这张卡的页面里改成走模组。"
	case o.CanRetry:
		n.Body += "可以在这张卡的页面里点「再试一次」，模组会重启一次。"
	}
	return n
}

// clock is the time of t, with its date unless that is the day of ref.
func clock(t, ref time.Time) string {
	if t.Local().Format("01-02") == ref.Local().Format("01-02") {
		return t.Local().Format("15:04")
	}
	return t.Local().Format("01-02 15:04")
}

func span(d time.Duration) string {
	m := max(1, int(d.Round(time.Minute).Minutes()))
	if m < 60 {
		return fmt.Sprintf("%d 分钟", m)
	}
	if m%60 == 0 {
		return fmt.Sprintf("%d 小时", m/60)
	}
	return fmt.Sprintf("%d 小时 %d 分钟", m/60, m%60)
}
