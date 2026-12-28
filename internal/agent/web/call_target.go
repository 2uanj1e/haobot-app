package web

import (
	"net/http"
	"strings"
	"time"

	"github.com/f0rmatting/haobot/internal/agent/callrules"
	"github.com/f0rmatting/haobot/internal/agent/service"
)

func callTarget(r *http.Request) service.CallTarget {
	phone, _ := r.Context().Value(phoneIDKey{}).(int64)
	if phone != 0 {
		return service.CallTarget{
			Phone: phone, Stream: r.Header.Get("X-Call-Stream"),
			Operation: r.Header.Get("X-Call-Operation"), Generation: r.Header.Get("X-Call-Generation"),
			State: r.Header.Get("X-Call-State"),
		}
	}
	q := r.URL.Query()
	return service.CallTarget{Generation: q.Get("generation"), State: q.Get("state"), Stream: q.Get("stream"), Operation: q.Get("operation")}
}

func (s *Server) guardCall(pattern string, next http.HandlerFunc) http.HandlerFunc {
	if !strings.Contains(pattern, "/call/") {
		return next
	}
	return func(w http.ResponseWriter, r *http.Request) {
		a := callTarget(r)
		dial := strings.HasSuffix(pattern, "/dial") || strings.HasSuffix(pattern, "/redial")
		byOperation := strings.HasSuffix(pattern, "/dial-status") || strings.HasSuffix(pattern, "/hangup") || strings.HasSuffix(pattern, "/audio")
		if len(a.Operation) > 80 || len(a.Stream) > 80 || len(a.Generation) > 80 ||
			(dial && a.Phone != 0 && a.Operation == "") ||
			(!dial && a.Generation == "" && !(byOperation && a.Operation != "")) {
			if pattern == audioPattern && wantsAudioErrors(r, a) {
				s.rejectAudioScope(w, r)
				return
			}
			writeError(w, 422, "通话已变化，请刷新后重试")
			return
		}
		next(w, r.WithContext(service.WithCallTarget(r.Context(), a)))
	}
}

func (s *Server) dialStatus(w http.ResponseWriter, r *http.Request) {
	svc, ok := s.device(w, r)
	if !ok {
		return
	}
	state, err := svc.DialStatus(r.Context())
	if err != nil {
		s.opError(w, err)
		return
	}
	writeJSON(w, 200, map[string]string{"state": state})
}

// Evaluate silence on the gateway even if the assistant is unavailable.
// Failed rules reads stay silent until the next status refresh.
func (s *Server) callDecisions(r *http.Request, devices []deviceJSON) {
	var cfg callrules.Config
	loaded, failed := false, false
	now := time.Now()
	phone, _ := r.Context().Value(phoneIDKey{}).(int64)
	for _, d := range devices {
		for i := range d.Calls {
			c := &d.Calls[i]
			if phone != c.owner {
				c.Operation = ""
			}
			c.OnPhone = phone == 0 && c.owner != 0
			c.Unowned = phone == 0 && c.Unowned
			if !c.Incoming || c.AnsweredAt != nil {
				continue
			}
			if !loaded {
				read := s.Calls
				if read == nil {
					read = s.Settings.Calls
				}
				var err error
				cfg, err = read(r.Context())
				loaded, failed = true, err != nil
			}
			decision := cfg.Decide(c.Number, now)
			c.Silent = failed || decision.Quiet || decision.Action == callrules.Assistant || decision.Action == callrules.Hangup
		}
	}
}
