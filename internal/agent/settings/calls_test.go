package settings

import (
	"reflect"
	"strings"
	"testing"

	"github.com/f0rmatting/haobot/internal/agent/callrules"
)

func TestCallsSetting(t *testing.T) {
	s, st := open(t)
	ctx := t.Context()
	cfg, err := s.Calls(ctx)
	if err != nil || !reflect.DeepEqual(cfg, callrules.DefaultConfig()) {
		t.Fatalf("defaults: %+v %v", cfg, err)
	}
	cfg.Decline = "hangup"
	cfg.Rules = []callrules.Rule{{Number: "0086 (138) 0000-1001", Action: callrules.Ring, Note: "  " + strings.Repeat("甲", 41) + "  "}}
	if err := s.SetCalls(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	got, err := New(st, s.box).Calls(ctx)
	want := callrules.DefaultConfig()
	want.Decline = "hangup"
	want.Rules = []callrules.Rule{{Number: "13800001001", Action: callrules.Ring, Note: strings.Repeat("甲", 40)}}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("saved: %+v %v", got, err)
	}
	raw, err := st.Setting(ctx, "calls")
	if err != nil || raw == "" {
		t.Fatalf("missing calls setting: %v", err)
	}
}
