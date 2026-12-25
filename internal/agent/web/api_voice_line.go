package web

// handoff: which way a card's calls go and whether they can come in, see
// service/voice_line.go.

import (
	"context"
	"net/http"
	"time"

	"github.com/f0rmatting/haobot/internal/agent/service"
	"github.com/f0rmatting/haobot/internal/agent/settings"
)

// switchTime is how long a card may take after its line was switched before
// it counts as down: the module restarts and the host registers. Once calls
// could come in, it is down at once when they no longer can.
const switchTime = 5 * time.Minute

type voiceJSON struct {
	// Line is the way chosen for the calls: host or module; empty while
	// that is not known, before the module has come up for the first time.
	Line string `json:"line"`
	// Using is the way they go now; it differs from Line when the host
	// line did not start and the module takes the calls meanwhile.
	Using string `json:"using"`
	// State is ok, starting, switching, down or off (the device or its
	// radio is turned off).
	State string `json:"state"`
	// Detail says why State is not ok, or what is not as it should be
	// although calls can come in.
	Detail string `json:"detail"`
	// Since is when calls stopped coming in.
	Since *time.Time `json:"since"`
	// Retry is set when choosing Line again may help.
	Retry bool `json:"retry"`
	// Blocked says why the line cannot be switched now, empty when it can.
	Blocked string `json:"blocked"`
}

// toVoiceJSON sums up a device's calls; choice is the owner's, or empty.
func toVoiceJSON(snap service.Snapshot, choice settings.VoiceLine, since, now time.Time) voiceJSON {
	line := snap.CallLine()
	name := func(host bool) string {
		if host {
			return settings.LineHost
		}
		return settings.LineModule
	}
	out := voiceJSON{State: string(line.State), Detail: line.Reason, Retry: snap.CanRetry(), Blocked: snap.SwitchBlocked()}
	if snap.Voice.Known {
		out.Line, out.Using = name(snap.Voice.Choice.Host), name(line.Host)
	}
	if choice.Line != "" {
		if out.Line != choice.Line {
			out.Using = choice.Line // no session has followed the choice yet
		}
		out.Line = choice.Line
	}
	broken := line.State == service.LineDown || line.State == service.LineStarting
	pending := !snap.Voice.Worked && snap.Voice.Problem == ""
	if age := now.Sub(choice.At); broken && pending && choice.Line != "" && age >= 0 && age < switchTime {
		out.State, out.Retry = "switching", false
	} else if broken {
		out.Since = timePtr(since)
	}
	return out
}

// voice describes a device's calls; snap has only its record when it is
// offline.
func (s *Server) voice(ctx context.Context, snap service.Snapshot) voiceJSON {
	// A choice that cannot be read shows as the problem of the session.
	choice, _ := s.Settings.VoiceLine(ctx, snap.Device.ID)
	return toVoiceJSON(snap, choice, s.Devices.Outage(snap.Device.ID), time.Now())
}

func (s *Server) putVoiceLine(w http.ResponseWriter, r *http.Request) {
	svc, found := s.device(w, r)
	if !found {
		return
	}
	var req struct {
		Line string `json:"line"`
	}
	if !decode(w, r, &req) {
		return
	}
	if req.Line != settings.LineHost && req.Line != settings.LineModule {
		writeError(w, http.StatusBadRequest, "通话只能走主机（host）或模组（module）")
		return
	}
	id := r.PathValue("id")
	err := svc.SwitchVoice(r.Context(), req.Line == settings.LineHost, func(ctx context.Context, c service.VoiceChoice) error {
		return s.Settings.SetVoiceLine(ctx, id, settings.VoiceLine{Line: req.Line, At: c.At})
	})
	if err != nil {
		s.opError(w, err)
		return
	}
	ok(w)
}
