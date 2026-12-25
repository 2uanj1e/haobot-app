package web

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/f0rmatting/haobot/internal/agent/classify"
	"github.com/f0rmatting/haobot/internal/agent/hostvoice"
	"github.com/f0rmatting/haobot/internal/agent/modem"
	"github.com/f0rmatting/haobot/internal/agent/service"
	"github.com/f0rmatting/haobot/internal/agent/settings"
	"github.com/f0rmatting/haobot/internal/agent/simmodem"
	"github.com/f0rmatting/haobot/internal/agent/transport"
)

// The phone moves a card's calls to the host and back: the module restarts
// each time, and calls come in both ways.
func TestSwitchVoiceLine(t *testing.T) {
	var conf *settings.Settings
	ready := make(chan struct{})
	s, d := phoneCallServer(t, func(o *service.Options) {
		dev := simmodem.Default.Device("sim0")
		dev.SetRebootTime(300 * time.Millisecond)
		dev.SetIMSNeedsRestart(true)
		o.PollInterval = 200 * time.Millisecond
		o.HostVoice = hostvoice.Factory(slog.New(slog.DiscardHandler), hostvoice.High)
		o.VoiceChoice = func(ctx context.Context, id string, _ transport.Config) (service.VoiceChoice, error) {
			select {
			case <-ready:
			default:
				return service.VoiceChoice{}, nil // before the server exists
			}
			v, err := conf.VoiceLine(ctx, id)
			return service.VoiceChoice{Host: v.Line == settings.LineHost, Set: v.Line != "", At: v.At}, err
		}
	})
	conf = s.Settings
	close(ready)
	s.Worker = &classify.Worker{}
	id := d.IMEI()

	voice := func() voiceJSON {
		t.Helper()
		w := httptest.NewRecorder()
		req := httptest.NewRequest("GET", "/api/status", nil)
		req.Header.Set("Authorization", "Bearer test-phone")
		s.Handler().ServeHTTP(w, req)
		var got statusJSON
		if err := json.Unmarshal(w.Body.Bytes(), &got); w.Code != 200 || err != nil || len(got.Devices) != 1 {
			t.Fatalf("%d %s, %v", w.Code, w.Body, err)
		}
		return got.Devices[0].Voice
	}
	put := func(line string) (int, string) {
		t.Helper()
		w := httptest.NewRecorder()
		req := httptest.NewRequest("PUT", "/api/devices/"+id+"/voice-line", strings.NewReader(`{"line":"`+line+`"}`))
		req.Header.Set("Authorization", "Bearer test-phone")
		req.Header.Set("Content-Type", "application/json")
		s.Handler().ServeHTTP(w, req)
		return w.Code, w.Body.String()
	}
	wait := func(line string) {
		t.Helper()
		deadline := time.Now().Add(30 * time.Second)
		for v := voice(); v.Line != line || v.Using != line || v.State != "ok"; v = voice() {
			if v.Line != line || v.State != "switching" || v.Detail == "" || v.Since != nil {
				t.Fatalf("while switching to %s: %+v", line, v)
			}
			if time.Now().After(deadline) {
				t.Fatalf("still %+v", v)
			}
			time.Sleep(20 * time.Millisecond)
		}
	}
	ring := func(host bool) *service.Service {
		t.Helper()
		if host {
			awaitCall(t, func() bool { return simmodem.Default.Core().Invite(d.Number(), "10010") == nil })
		} else {
			awaitCall(t, func() bool { return d.IncomingCall("10010") == nil })
		}
		svc := s.Devices.Device(id)
		awaitCall(t, func() bool { return len(svc.Snapshot().Calls) == 1 })
		return svc
	}

	awaitCall(t, func() bool { return voice().State == "ok" })
	if v := voice(); v.Line != "module" || v.Using != "module" || v.Detail != "" {
		t.Fatalf("at first %+v", v)
	}
	if code, body := put("x"); code != 400 {
		t.Fatalf("%d %s", code, body)
	}
	if code, body := put("module"); code != 200 || d.Reboots() != 0 {
		t.Fatalf("already on the module: %d %s, %d reboots", code, body, d.Reboots())
	}

	if code, body := put("host"); code != 200 {
		t.Fatalf("%d %s", code, body)
	}
	wait("host")
	if d.IMSMode() != modem.IMSOff || d.Reboots() != 1 {
		t.Fatalf("setting %d, %d reboots", d.IMSMode(), d.Reboots())
	}
	svc := ring(true)
	if code, body := put("module"); code != 422 || !strings.Contains(body, "正在通话") {
		t.Fatalf("in a call: %d %s", code, body)
	}
	if err := svc.Hangup(t.Context()); err != nil {
		t.Fatal(err)
	}
	awaitCall(t, func() bool { return len(svc.Snapshot().Calls) == 0 })

	if code, body := put("module"); code != 200 {
		t.Fatalf("%d %s", code, body)
	}
	wait("module")
	if d.IMSMode() != modem.IMSOn || d.Reboots() != 2 {
		t.Fatalf("setting %d, %d reboots", d.IMSMode(), d.Reboots())
	}
	ring(false)
}

func TestVoiceJSON(t *testing.T) {
	now := time.Now()
	since := now.Add(-20 * time.Minute)
	broken := service.Snapshot{Connected: true, Modem: modem.Status{SIM: modem.SIMReady, Registered: true}, HostVoice: &service.HostVoiceState{Error: "网络拒绝"},
		Voice: service.VoiceState{Known: true, Checked: true, Choice: service.VoiceChoice{Host: true}}}
	const refused, away = "主机没登记上，还在重试：网络拒绝", "模组没连上，连上后才能切换"
	worked := broken
	worked.Voice.Worked = true
	fallback := broken
	fallback.HostVoice, fallback.Voice.Module, fallback.Voice.Problem = nil, service.ModuleIMSReady, "数据口打不开"
	stuck := fallback
	stuck.Voice.Choice.Host, stuck.Voice.Choice.Set, stuck.Voice.Module, stuck.Voice.Problem = false, true, service.ModuleIMSOff, "不再重启"
	noSIM := broken
	noSIM.Modem.SIM = modem.SIMAbsent
	for name, tc := range map[string]struct {
		snap   service.Snapshot
		choice settings.VoiceLine
		want   voiceJSON
	}{
		"down": {broken, settings.VoiceLine{}, voiceJSON{"host", "host", "down", refused, &since, true, ""}},
		"just switched": {broken, settings.VoiceLine{Line: "host", At: now.Add(-time.Minute)},
			voiceJSON{"host", "host", "switching", refused, nil, false, ""}},
		"down again after the switch": {worked, settings.VoiceLine{Line: "host", At: now.Add(-time.Minute)},
			voiceJSON{"host", "host", "down", refused, &since, true, ""}},
		"switched long ago": {broken, settings.VoiceLine{Line: "host", At: now.Add(-time.Hour)},
			voiceJSON{"host", "host", "down", refused, &since, true, ""}},
		"on the module meanwhile": {fallback, settings.VoiceLine{Line: "host", At: now.Add(-time.Hour)},
			voiceJSON{"host", "module", "ok", "主机线路没启动，暂时走模组：数据口打不开", nil, true, ""}},
		"not switched back": {stuck, settings.VoiceLine{Line: "module", At: now.Add(-time.Minute)},
			voiceJSON{"module", "module", "down", "没切回模组通话：不再重启", &since, true, ""}},
		"no SIM": {noSIM, settings.VoiceLine{}, voiceJSON{"host", "host", "down", "没检测到 SIM 卡", &since, false, "SIM 卡没就绪，就绪后才能切换"}},
		"offline": {service.Snapshot{}, settings.VoiceLine{Line: "host", At: now.Add(-time.Hour)},
			voiceJSON{"host", "host", "down", "模组没连上，电话和短信都收不到", &since, false, away}},
		// The -host-voice list may say host: no session has asked yet.
		"offline, no choice": {service.Snapshot{}, settings.VoiceLine{},
			voiceJSON{"", "", "down", "模组没连上，电话和短信都收不到", &since, false, away}},
	} {
		got := toVoiceJSON(tc.snap, tc.choice, since, now)
		a, _ := json.Marshal(got)
		b, _ := json.Marshal(tc.want)
		if string(a) != string(b) {
			t.Errorf("%s: %s\nwant %s", name, a, b)
		}
	}
}
