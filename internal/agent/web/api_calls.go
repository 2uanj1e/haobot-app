package web

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/coder/websocket"

	"github.com/f0rmatting/haobot/internal/agent/modem"
	"github.com/f0rmatting/haobot/internal/agent/service"
	"github.com/f0rmatting/haobot/internal/agent/store"
)

type callJSON struct {
	QueueRevision int                 `json:"queueRevision"`
	QueueFeatures bool                `json:"queueFeatures,omitempty"`
	Queue         *service.QueueInfo  `json:"queue,omitempty"`
	Redial        *service.RedialInfo `json:"redial,omitempty"`
	Generation    string              `json:"generation"`
	Operation     string              `json:"operation,omitempty"`
	Silent        bool                `json:"silent"`
	OnPhone       bool                `json:"onPhone,omitempty"` // for the web page: an iPhone has this call
	Unowned       bool                `json:"unowned,omitempty"` // for the web page: its caller hears nobody
	owner         int64
	ID            int              `json:"id"`
	Incoming      bool             `json:"incoming"`
	State         string           `json:"state"` // active, held, dialing, alerting, incoming, waiting
	Number        string           `json:"number"`
	StartedAt     time.Time        `json:"startedAt"`
	AnsweredAt    *time.Time       `json:"answeredAt"`
	RecordID      int64            `json:"recordId"`
	Codec         string           `json:"codec,omitempty"` // as in callRecordJSON
	Rate          int              `json:"rate,omitempty"`
	Flash         []flashJSON      `json:"flash,omitempty"`   // handoff: see call_flash.go
	Quality       *callQualityJSON `json:"quality,omitempty"` // handoff: see call_quality.go
	caller
}

var callStates = map[modem.CallState]string{
	modem.CallActive: "active", modem.CallHeld: "held", modem.CallDialing: "dialing",
	modem.CallAlerting: "alerting", modem.CallIncoming: "incoming", modem.CallWaiting: "waiting",
}

type audioJSON struct {
	Active      bool   `json:"active"`
	Listeners   int    `json:"listeners"`
	Error       string `json:"error,omitempty"`
	Rate        int    `json:"rate"`
	RxPerSecond int    `json:"rxPerSecond"`
	MaxGapMs    int    `json:"maxGapMs"`
	MicFrames   int64  `json:"micFrames"`
	FillFrames  int64  `json:"fillFrames"`
}

func (s *Server) toCallsJSON(snap service.Snapshot) ([]callJSON, audioJSON) {
	calls := make([]callJSON, 0, len(snap.Calls))
	for _, c := range snap.Calls {
		state := callStates[c.State]
		if c.PickingUp {
			state = "answering"
		}
		calls = append(calls, callJSON{
			Generation: c.Generation, Operation: c.Operation, owner: c.Owner.Phone, Unowned: c.Unowned && snap.Audio.Listeners == 0,
			Redial: c.Redial, Queue: c.Queue, QueueFeatures: !c.Incoming, QueueRevision: c.QueueRevision,
			ID: c.ID, Incoming: c.Incoming, State: state, Number: c.Number, StartedAt: c.StartedAt,
			AnsweredAt: timePtr(c.AnsweredAt), RecordID: c.RecordID, Codec: c.Codec, Rate: c.Rate, caller: s.caller(c.Number),
			Flash: s.toFlashJSON(c), Quality: toQualityJSON(c.Quality),
		})
	}
	a := snap.Audio
	return calls, audioJSON{a.Active, a.Listeners, a.Error, a.Rate, a.RxPerSecond, a.MaxGapMs, a.MicFrames, a.FillFrames}
}

type callRecordJSON struct {
	ID         int64      `json:"id"`
	DeviceID   string     `json:"deviceId"`
	Peer       string     `json:"peer"`
	Number     string     `json:"number"`
	Direction  string     `json:"direction"`
	Status     string     `json:"status"`
	StartedAt  time.Time  `json:"startedAt"`
	AnsweredAt *time.Time `json:"answeredAt"`
	EndedAt    *time.Time `json:"endedAt"`
	// DurationSec is the talk time of an answered call.
	DurationSec int  `json:"durationSec"`
	Seen        bool `json:"seen"`
	// HandledBy is "assistant" for calls the AI assistant answered;
	// Summary and Transcript are its notes.
	HandledBy    string          `json:"handledBy"`
	HasRecording bool            `json:"hasRecording"`
	Summary      json.RawMessage `json:"summary"`
	Transcript   json.RawMessage `json:"transcript"`
	// Codec is "EVS", "AMR-WB" or "AMR", Rate in Hz. Both are left out when not
	// known, so that calls from before them stay as phones have them.
	Codec string `json:"codec,omitempty"`
	Rate  int    `json:"rate,omitempty"`
	caller
}

func (s *Server) toCallRecordJSON(c store.CallRecord) callRecordJSON {
	out := callRecordJSON{
		ID: c.ID, DeviceID: c.DeviceID, Peer: c.Peer, Number: c.Number, Direction: c.Direction, Status: c.Status,
		StartedAt: c.StartedAt, AnsweredAt: timePtr(c.AnsweredAt), EndedAt: timePtr(c.EndedAt), Seen: c.Seen,
		HandledBy: c.HandledBy, HasRecording: c.Recording != "", Summary: rawJSON(c.Summary), Transcript: rawJSON(c.Transcript), Codec: c.Codec, Rate: c.Rate,
		caller: s.caller(c.Peer),
	}
	if !c.AnsweredAt.IsZero() && !c.EndedAt.IsZero() {
		out.DurationSec = int(c.EndedAt.Sub(c.AnsweredAt).Seconds())
	}
	return out
}

func (s *Server) listCalls(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	page, size := pageParams(r)
	calls, total, err := s.Store.ListCalls(r.Context(), q.Get("device"), callKind(q), size, (page-1)*size)
	if err != nil {
		s.serverError(w, err)
		return
	}
	items := make([]callRecordJSON, 0, len(calls))
	for _, c := range calls {
		items = append(items, s.toCallRecordJSON(c))
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items, "total": total, "page": page, "pageSize": size})
}

func (s *Server) markCallsSeen(w http.ResponseWriter, r *http.Request) {
	if err := s.Store.MarkCallsSeen(r.Context()); err != nil {
		s.serverError(w, err)
		return
	}
	s.Devices.Hub().Publish(service.TopicCalls)
	ok(w)
}

func (s *Server) deleteCalls(w http.ResponseWriter, r *http.Request) {
	var req struct {
		IDs []int64 `json:"ids"`
	}
	if !decode(w, r, &req) {
		return
	}
	files, err := s.Store.CallRecordings(r.Context(), req.IDs)
	if err != nil {
		s.serverError(w, err)
		return
	}
	n, err := s.Store.DeleteCalls(r.Context(), req.IDs)
	if err != nil {
		s.serverError(w, err)
		return
	}
	for _, f := range files {
		os.Remove(s.recordingPath(f))
	}
	s.Devices.Hub().Publish(service.TopicCalls)
	writeJSON(w, http.StatusOK, map[string]int{"affected": n})
}

// recordingPath resolves a stored recording path inside the recordings
// directory; Clean on a rooted path cannot climb out of it.
func (s *Server) recordingPath(rel string) string {
	return filepath.Join(s.RecordingDir, filepath.Clean("/"+rel))
}

// callRecording serves a call's WAV recording, with range requests so the
// player can seek.
func (s *Server) callRecording(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeError(w, http.StatusBadRequest, "无效的通话记录")
		return
	}
	c, err := s.Store.GetCall(r.Context(), id)
	if err != nil || c.Recording == "" || s.RecordingDir == "" {
		writeError(w, http.StatusNotFound, "这通电话没有录音")
		return
	}
	f, err := os.Open(s.recordingPath(c.Recording))
	if err != nil {
		writeError(w, http.StatusNotFound, "录音文件不存在")
		return
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		s.serverError(w, err)
		return
	}
	w.Header().Set("Content-Type", "audio/wav")
	w.Header().Set("Cache-Control", "private, max-age=3600")
	name := fmt.Sprintf("通话录音-%s-%s.wav", c.Number, c.StartedAt.Format("20060102-150405"))
	w.Header().Set("Content-Disposition", "inline; filename*=UTF-8''"+url.PathEscape(name))
	http.ServeContent(w, r, "", info.ModTime(), f)
}

func (s *Server) dial(w http.ResponseWriter, r *http.Request) {
	s.placeCall(w, r, (*service.Service).Dial)
}

func (s *Server) redial(w http.ResponseWriter, r *http.Request) {
	s.placeCall(w, r, (*service.Service).Redial)
}

func (s *Server) placeCall(w http.ResponseWriter, r *http.Request, dial func(*service.Service, context.Context, string) error) {
	svc, found := s.device(w, r)
	if !found {
		return
	}
	var req struct {
		To string `json:"to"`
	}
	if !decode(w, r, &req) {
		return
	}
	if err := dial(svc, r.Context(), req.To); err != nil {
		s.opError(w, err)
		return
	}
	ok(w)
}

func (s *Server) logCallControl(r *http.Request, action string, extra ...any) {
	a := callTarget(r)
	shortGen := a.Generation
	if len(shortGen) > 6 {
		shortGen = shortGen[:6]
	}
	args := []any{"action", action, "phone", a.Phone != 0, "state", a.State, "gen", shortGen}
	args = append(args, extra...)
	s.Log.Info("通话控制", args...)
}

func (s *Server) answerCall(w http.ResponseWriter, r *http.Request) {
	svc, found := s.device(w, r)
	if !found {
		return
	}
	var req struct {
		Hold *bool `json:"hold"`
	}
	if !decode(w, r, &req) {
		return
	}
	hold := true
	if req.Hold != nil {
		hold = *req.Hold
	}
	s.logCallControl(r, "answer", "hold", hold)
	if err := svc.AnswerCall(r.Context(), hold); err != nil {
		s.opError(w, err)
		return
	}
	ok(w)
}

func (s *Server) holdCall(w http.ResponseWriter, r *http.Request) {
	svc, found := s.device(w, r)
	if !found {
		return
	}
	var req struct {
		Held bool `json:"held"`
	}
	if !decode(w, r, &req) {
		return
	}
	s.logCallControl(r, "hold", "held", req.Held)
	if err := svc.Hold(r.Context(), req.Held); err != nil {
		s.opError(w, err)
		return
	}
	ok(w)
}

func (s *Server) hangupCall(w http.ResponseWriter, r *http.Request) {
	svc, found := s.device(w, r)
	if !found {
		return
	}
	s.logCallControl(r, "hangup")
	if err := svc.Hangup(r.Context()); err != nil {
		s.opError(w, err)
		return
	}
	ok(w)
}

func (s *Server) callAction(action func(*service.Service, context.Context) error) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		svc, found := s.device(w, r)
		if !found {
			return
		}
		if err := action(svc, r.Context()); err != nil {
			s.opError(w, err)
			return
		}
		ok(w)
	}
}

func (s *Server) waitInQueue(w http.ResponseWriter, r *http.Request) {
	svc, found := s.device(w, r)
	if !found {
		return
	}
	var req struct {
		Enabled *bool `json:"enabled"`
		service.QueueOptions
	}
	if !decode(w, r, &req) {
		return
	}
	if req.Enabled == nil {
		writeError(w, http.StatusBadRequest, "请选择开始等候或接手")
		return
	}
	if err := svc.ConfigureQueue(r.Context(), *req.Enabled, req.QueueOptions); err != nil {
		s.opError(w, err)
		return
	}
	ok(w)
}

func (s *Server) queueReplay(w http.ResponseWriter, r *http.Request) {
	svc, found := s.device(w, r)
	if !found {
		return
	}
	w.Header().Set("Cache-Control", "no-store, private")
	replay, err := svc.ReplayQueue(r.Context())
	if err != nil {
		s.opError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, replay)
}

func (s *Server) dtmf(w http.ResponseWriter, r *http.Request) {
	svc, found := s.device(w, r)
	if !found {
		return
	}
	var req struct {
		Key string `json:"key"`
	}
	if !decode(w, r, &req) {
		return
	}
	if err := svc.SendDTMF(r.Context(), req.Key); err != nil {
		s.opError(w, err)
		return
	}
	ok(w)
}

type forwardingJSON struct {
	Reason  int    `json:"reason"`
	Name    string `json:"name"`
	Enabled bool   `json:"enabled"`
	Number  string `json:"number"`
}

// getForwarding asks the network; it can take several seconds.
func (s *Server) getForwarding(w http.ResponseWriter, r *http.Request) {
	svc, found := s.device(w, r)
	if !found {
		return
	}
	list, err := svc.Forwarding(r.Context())
	if err != nil {
		s.opError(w, err)
		return
	}
	out := make([]forwardingJSON, 0, len(list))
	for _, f := range list {
		out = append(out, forwardingJSON{f.Reason, modem.ForwardReasons[f.Reason], f.Enabled, f.Number})
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": out})
}

func (s *Server) putForwarding(w http.ResponseWriter, r *http.Request) {
	svc, found := s.device(w, r)
	if !found {
		return
	}
	var req forwardingJSON
	if !decode(w, r, &req) {
		return
	}
	if _, known := modem.ForwardReasons[req.Reason]; !known {
		writeError(w, http.StatusBadRequest, "未知的转移类型")
		return
	}
	if err := svc.SetForwarding(r.Context(), req.Reason, req.Enabled, req.Number); err != nil {
		s.opError(w, err)
		return
	}
	ok(w)
}

// callAudio streams call audio over a WebSocket in both directions, see
// call_audio_format.go. The browser does the resampling.
func (s *Server) callAudio(w http.ResponseWriter, r *http.Request) {
	svc, found := s.device(w, r)
	if !found {
		return
	}
	conn, stream := s.openCallAudio(w, r, svc)
	if conn == nil {
		return
	}
	defer stream.Close()
	defer conn.CloseNow()

	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	// A silent busy line can leave a dead TCP connection looking like an
	// attending caller. Ping only during automated outbound assistance.
	go func() {
		tick := time.NewTicker(3 * time.Second)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
				for _, c := range svc.Snapshot().Calls {
					if c.Queue == nil && (c.Redial == nil || !c.AnsweredAt.IsZero()) {
						continue
					}
					probe, done := context.WithTimeout(ctx, 3*time.Second)
					err := conn.Ping(probe)
					done()
					if err != nil {
						cancel()
						return
					}
					break
				}
			}
		}
	}()
	_, packed := audioFormat(r.URL.Query())
	go func() {
		defer cancel()
		var from speaking
		defer from.close()
		defer func() {
			if from.bad > 0 {
				s.Log.Warn("通话声音里有解不开的上行包", "count", from.bad)
			}
		}()
		first, opus := true, false
		for {
			kind, data, err := conn.Read(ctx)
			if err != nil {
				return
			}
			voice, err := from.take(kind, data)
			if err != nil {
				s.Log.Warn("通话声音断开", "err", err)
				return
			}
			if len(voice) > 0 {
				if now := from.dec != nil; first || now != opus {
					s.Log.Info("通话声音收到首个上行包", "opus", now)
					first, opus = false, now
				}
				stream.Write(voice)
			}
		}
	}()
	to := hearing{conn: conn, packed: packed}
	defer to.close()
	for {
		select {
		case <-ctx.Done():
			conn.Close(websocket.StatusNormalClosure, "")
			return
		case <-stream.Done():
			return
		case frame := <-stream.Frames():
			select {
			case <-stream.Done():
				return
			default:
			}
			wctx, done := context.WithTimeout(ctx, 2*time.Second)
			err := to.send(wctx, frame)
			done()
			if err != nil {
				return
			}
		}
	}
}

func (s *Server) routeCalls(authed func(string, http.HandlerFunc)) {
	authed("GET /api/calls", s.listCalls)
	authed("POST /api/calls/seen", s.markCallsSeen)
	authed("GET /api/calls/callbacks", s.callbacks)
	authed("POST /api/calls/{id}/callback-done", s.callbackDone)
	authed("POST /api/calls/delete", s.deleteCalls)
	authed("GET /api/calls/{id}/recording", s.callRecording)
	authed("POST /api/devices/{id}/call/dial", s.dial)
	authed("POST /api/devices/{id}/call/redial", s.redial)
	authed("POST /api/devices/{id}/call/queue", s.waitInQueue)
	authed("POST /api/devices/{id}/call/queue/replay", s.queueReplay)
	authed("POST /api/devices/{id}/call/answer", s.answerCall)
	authed("POST /api/devices/{id}/call/hold", s.holdCall)
	authed("POST /api/devices/{id}/call/hangup", s.hangupCall)
	authed("POST /api/devices/{id}/call/dtmf", s.dtmf)
	authed(audioPattern, s.callAudio)
	authed("GET /api/devices/{id}/forwarding", s.getForwarding)
	authed("PUT /api/devices/{id}/forwarding", s.putForwarding)
}

// callKind reads the call log filter: ?kind=missed|assistant, or the older
// ?missed=1.
func callKind(q url.Values) string {
	if q.Get("missed") == "1" {
		return store.CallsMissed
	}
	switch k := q.Get("kind"); k {
	case store.CallsMissed, store.CallsAssistant:
		return k
	}
	return ""
}

// callbackJSON is a call that may need a call back, with why.
type callbackJSON struct {
	callRecordJSON
	Reason   string `json:"reason"`   // what the call was about
	Callback string `json:"callback"` // the assistant's note on calling back
	Urgency  string `json:"urgency"`
}

// needsCallback reads the assistant's callback note; "不需要" and the like
// mean no.
func needsCallback(note string) bool {
	note = strings.TrimSpace(note)
	if note == "" {
		return false
	}
	if note == "无" || note == "否" {
		return false
	}
	for _, no := range []string{"不需要", "无需", "不用"} {
		if strings.HasPrefix(note, no) {
			return false
		}
	}
	return true
}

// callbacks lists the calls of the last 3 days still waiting for a call
// back: missed calls, and calls the assistant says need one.
func (s *Server) callbacks(w http.ResponseWriter, r *http.Request) {
	calls, err := s.Store.CallbackCandidates(r.Context(), time.Now().Add(-72*time.Hour))
	if err != nil {
		s.serverError(w, err)
		return
	}
	items := []callbackJSON{}
	for _, c := range calls {
		item := callbackJSON{callRecordJSON: s.toCallRecordJSON(c)}
		if c.HandledBy == store.HandledByAssistant {
			var sum struct{ Brief, Purpose, Callback, Urgency string }
			if json.Unmarshal([]byte(c.Summary), &sum) != nil || !needsCallback(sum.Callback) {
				continue
			}
			item.Reason, item.Callback, item.Urgency = cmp.Or(sum.Brief, sum.Purpose), sum.Callback, sum.Urgency
		} else {
			item.Reason = "未接来电"
		}
		items = append(items, item)
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (s *Server) callbackDone(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeError(w, http.StatusBadRequest, "通话编号无效")
		return
	}
	if err := s.Store.MarkCallbackDone(r.Context(), id); errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "通话记录不存在")
		return
	} else if err != nil {
		s.serverError(w, err)
		return
	}
	s.Devices.Hub().Publish(service.TopicCalls)
	ok(w)
}
