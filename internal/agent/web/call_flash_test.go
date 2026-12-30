package web

import (
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/f0rmatting/haobot/internal/agent/service"
	"github.com/f0rmatting/haobot/internal/agent/store"
)

// The page is told who sent a class 0 SMS unless the call is with them.
func TestFlashJSON(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "h.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	s := &Server{Deps: Deps{Store: st}}
	for _, tc := range []struct {
		name, number string
		flash        []service.FlashText
		want         string
	}{
		{"none", "13900000002", nil, `null`},
		{"the caller", "13900000002", []service.FlashText{{From: "+8613900000002", Text: "请接一下"}}, `[{"text":"请接一下"}]`},
		{"somebody else", "13900000002", []service.FlashText{{From: "10690000", Text: "快递"}}, `[{"text":"快递","from":"10690000"}]`},
		{"a hidden caller", "", []service.FlashText{{From: "10690000", Text: "快递"}}, `[{"text":"快递","from":"10690000"}]`},
		{"no sender", "13900000002", []service.FlashText{{Text: "快递"}}, `[{"text":"快递","from":"未知号码"}]`},
		{"a code", "13900000002", []service.FlashText{{From: "10690000", Text: "验证码 384921，稍后来电核实"}},
			`[{"text":"验证码 384921，稍后来电核实","code":"384921","from":"10690000"}]`},
	} {
		got, err := json.Marshal(s.toFlashJSON(service.CallInfo{Number: tc.number, Flash: tc.flash}))
		if err != nil || string(got) != tc.want {
			t.Errorf("%s: %s, %v, want %s", tc.name, got, err, tc.want)
		}
	}
}
