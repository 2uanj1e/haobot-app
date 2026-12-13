package notify

import (
	"cmp"
	"fmt"

	"github.com/f0rmatting/haobot/internal/agent/service"
)

const EventAssistant Event = "assistant"

func (n *Notifier) assistantNote(cfg Config, e service.CallEvent) {
	if !cfg.Rules.Ringing {
		return
	}
	note := Note{
		Event: EventAssistant,
		Title: "AI 正在替你接 " + cmp.Or(n.name(e.Record.Peer), number(e.Record.Number)),
		Body:  "点开可以旁听，或者接过来",
	}
	if e.Record.ID != 0 {
		note.Ref = fmt.Sprintf("call-%d", e.Record.ID)
	}
	n.enqueue(Config{Bark: cfg.Bark}, note)
}
