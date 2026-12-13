package notify

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/f0rmatting/haobot/internal/agent/service"
	"github.com/f0rmatting/haobot/internal/agent/store"
)

func TestAssistantNote(t *testing.T) {
	cfg := Config{Bark: BarkConfig{Key: "test", Enabled: true, OpenApp: true}}
	n := Notifier{Config: func(context.Context) (Config, error) { return cfg, nil }}
	var payload map[string]string
	n.Bark.Client = &http.Client{Transport: barkTransport(func(r *http.Request) (*http.Response, error) {
		err := json.NewDecoder(r.Body).Decode(&payload)
		r.Body.Close()
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"code":200}`))}, err
	})}
	n.init()
	e := service.CallEvent{Kind: service.CallEventAssistant, Record: store.CallRecord{ID: 17, Number: "13900000002", Peer: "13900000002"}}
	n.Call(e)
	if len(n.queues[KindBark]) != 0 {
		t.Fatal("queued while ringing pushes are off")
	}
	cfg.Rules.Ringing = true
	for _, name := range []string{"", "张师傅"} {
		n.Name = func(string) string { return name }
		n.Call(e)
		select {
		case note := <-n.queues[KindBark]:
			n.deliver(t.Context(), KindBark, note)
		default:
			t.Fatal("missing push")
		}
		want := "AI 正在替你接 13900000002"
		if name != "" {
			want = "AI 正在替你接 " + name
		}
		if payload["title"] != want || payload["body"] != "点开可以旁听，或者接过来" || payload["group"] != "来电" || payload["level"] != "timeSensitive" || payload["url"] != "phonehandoff://calls" {
			t.Fatal("incorrect Bark notification")
		}
		absentBarkFields(t, payload, "call")
	}
}
