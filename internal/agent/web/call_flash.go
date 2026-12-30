package web

import (
	"cmp"

	"github.com/f0rmatting/haobot/internal/agent/classify"
	"github.com/f0rmatting/haobot/internal/agent/service"
	"github.com/f0rmatting/haobot/internal/agent/store"
)

// flashJSON is a class 0 SMS that came with a call.
type flashJSON struct {
	Text string `json:"text"`
	// Code is the verification code in it, which a locked phone must not show.
	Code string `json:"code,omitempty"`
	// From and its Name are left out when the call is with the sender. Anyone
	// can send such an SMS, so the page says when it was someone else.
	From string `json:"from,omitempty"`
	Name string `json:"name,omitempty"`
}

func (s *Server) toFlashJSON(c service.CallInfo) []flashJSON {
	var out []flashJSON
	for _, f := range c.Flash {
		j := flashJSON{Text: f.Text, Code: classify.MessageCode(f.Text, "")}
		if peer := store.NormalizePeer(f.From); peer == "" || peer != store.NormalizePeer(c.Number) {
			j.From, j.Name = cmp.Or(f.From, "未知号码"), s.caller(f.From).Name
		}
		out = append(out, j)
	}
	return out
}
