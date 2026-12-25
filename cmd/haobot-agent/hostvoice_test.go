package main

import (
	"context"
	"flag"
	"io"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/f0rmatting/haobot/internal/agent/hostvoice"
	"github.com/f0rmatting/haobot/internal/agent/service"
	"github.com/f0rmatting/haobot/internal/agent/settings"
	"github.com/f0rmatting/haobot/internal/agent/transport"
)

func TestHostVoiceFlag(t *testing.T) {
	got, err := parseHostVoice("sim0,1-1.2")
	if err != nil || !slices.Equal(got, hostVoiceList{"sim0", "1-1.2"}) {
		t.Fatalf("sim0,1-1.2 = %q, %v", got, err)
	}
	if got, err := parseHostVoice(""); err != nil || got != nil {
		t.Fatalf("empty = %q, %v", got, err)
	}
	for _, bad := range []string{"sim0, x", "sim", "1-", "usb1", "sim0,,sim1"} {
		if _, err := parseHostVoice(bad); err == nil || err.Error() != "-host-voice 写的是模拟模块名（如 sim0）或 USB 位置（如 1-1），用逗号分隔" {
			t.Fatalf("%q: %v", bad, err)
		}
	}

	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	list := registerHostVoice(fs)
	if err := fs.Parse([]string{"-host-voice", " sim0 , sim1 "}); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(*list, hostVoiceList{"sim0", "sim1"}) {
		t.Fatalf("parsed %q", *list)
	}
	if err := fs.Parse([]string{"-host-voice", "x"}); err == nil {
		t.Fatal("bad value accepted")
	}
}

func TestHostVoiceEnv(t *testing.T) {
	parse := func(args ...string) hostVoiceList {
		t.Helper()
		fs := flag.NewFlagSet("serve", flag.ContinueOnError)
		fs.SetOutput(io.Discard)
		list := registerHostVoice(fs)
		if err := fs.Parse(args); err != nil {
			t.Fatal(err)
		}
		return *list
	}
	t.Setenv("HAOBOT_HOST_VOICE", "1-1")
	if got := parse(); !slices.Equal(got, hostVoiceList{"1-1"}) {
		t.Fatalf("from the environment: %q", got)
	}
	if got := parse("-host-voice", "sim0"); !slices.Equal(got, hostVoiceList{"sim0"}) {
		t.Fatalf("the flag over the environment: %q", got)
	}
	if got := parse("-host-voice", ""); got != nil {
		t.Fatalf("an empty flag over the environment: %q", got)
	}
	t.Setenv("HAOBOT_HOST_VOICE", "")
	if got := parse(); got != nil {
		t.Fatalf("empty: %q", got)
	}

	if _, err := hostVoiceFromEnv("x"); err == nil || !strings.HasPrefix(err.Error(), "环境变量 HAOBOT_HOST_VOICE：") {
		t.Fatalf("x: %v", err)
	}
	saved := exit
	t.Cleanup(func() { exit = saved })
	code := -1
	exit = func(c int) { code = c }
	t.Setenv("HAOBOT_HOST_VOICE", "x")
	if parse(); code != 2 {
		t.Fatalf("a bad value exits with %d, want 2", code)
	}
}

func TestHostVoiceQuality(t *testing.T) {
	saved := exit
	t.Cleanup(func() { exit = saved })
	code := -1
	exit = func(c int) { code = c }
	parse := func(args ...string) (hostvoice.Quality, error) {
		fs := flag.NewFlagSet("serve", flag.ContinueOnError)
		fs.SetOutput(io.Discard)
		quality := registerHostVoiceQuality(fs)
		err := fs.Parse(args)
		return *quality, err
	}
	for _, c := range []struct {
		env  string
		args []string
		want hostvoice.Quality
	}{
		{"", nil, hostvoice.High}, {"high", nil, hostvoice.High}, {"standard", nil, hostvoice.Standard}, {"evs", nil, hostvoice.EVS},
		{"standard", []string{"-host-voice-quality", "high"}, hostvoice.High},
		{"", []string{"-host-voice-quality", "standard"}, hostvoice.Standard},
	} {
		t.Setenv("HAOBOT_HOST_VOICE_QUALITY", c.env)
		if got, err := parse(c.args...); err != nil || got != c.want {
			t.Errorf("%q %q: %q, %v", c.env, c.args, got, err)
		}
	}
	if code != -1 {
		t.Fatalf("exits with %d", code)
	}
	if _, err := parse("-host-voice-quality", "x"); err == nil {
		t.Fatal("takes x")
	}
	t.Setenv("HAOBOT_HOST_VOICE_QUALITY", "x")
	if parse(); code != 2 {
		t.Fatalf("a bad value exits with %d, want 2", code)
	}
}

func TestWaitStopped(t *testing.T) {
	var n atomic.Int32
	n.Store(2)
	go func() {
		time.Sleep(50 * time.Millisecond)
		n.Store(0)
	}()
	start := time.Now()
	if !waitStopped(func() int { return int(n.Load()) }, time.Second) || time.Since(start) > 500*time.Millisecond {
		t.Fatal("did not see the sessions end")
	}
	if waitStopped(func() int { return 1 }, 50*time.Millisecond) {
		t.Fatal("waited past the budget")
	}
	start = time.Now()
	new(hostVoice).waitStopped(func() int { return 1 }, nil)
	if time.Since(start) > 10*time.Millisecond {
		t.Fatal("waited although host voice is off")
	}
}

// The owner's choice wins over the list; without one the list decides.
func TestVoiceChoice(t *testing.T) {
	at := time.Now()
	lines := map[string]settings.VoiceLine{"to-host": {Line: settings.LineHost, At: at}, "to-module": {Line: settings.LineModule, At: at}}
	for _, tc := range []struct {
		device, port string
		want         service.VoiceChoice
	}{
		{"new", "1-1", service.VoiceChoice{}},
		{"new", "1-3", service.VoiceChoice{Host: true}},
		{"to-host", "1-1", service.VoiceChoice{Host: true, Set: true, At: at}},
		{"to-module", "1-3", service.VoiceChoice{Set: true, At: at}},
	} {
		h := &hostVoice{list: hostVoiceList{"1-3"}, line: func(_ context.Context, id string) (settings.VoiceLine, error) { return lines[id], nil }}
		got, err := h.choice(t.Context(), tc.device, transport.Config{Kind: transport.KindUSB, Location: tc.port})
		if err != nil || got != tc.want || h.used.Load() != tc.want.Host {
			t.Errorf("%s at %s: %+v, %v, used %v", tc.device, tc.port, got, err, h.used.Load())
		}
	}
}
