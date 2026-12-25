package main

import (
	"context"

	"github.com/f0rmatting/haobot/internal/agent/notify"
	"github.com/f0rmatting/haobot/internal/agent/service"
)

// tellOutage records an outage of a card, or its end, and pushes it.
func tellOutage(ctx context.Context, o service.Outage, devices *service.Manager, notifier *notify.Notifier, quiet bool) {
	if o.Until.IsZero() {
		devices.Note(ctx, "warn", "【"+o.Device+"】接不到电话："+o.Reason)
	} else {
		text := "【" + o.Device + "】又能接电话了"
		if o.Left != "" {
			text += "，不过" + o.Left
		}
		devices.Note(ctx, "info", text)
	}
	notifier.Outage(o, quiet)
}
