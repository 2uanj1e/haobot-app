package web

import "net/http"

func (s *Server) decline(w http.ResponseWriter, r *http.Request) {
	svc, ok := s.device(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	calls := s.Calls
	if calls == nil {
		calls = s.Settings.Calls
	}
	cfg, err := calls(ctx)
	if err != nil {
		s.serverError(w, err)
		return
	}
	useAssistant := cfg.Decline == "assistant" && s.AssistantUsable != nil && s.AssistantUsable(ctx, svc.DeviceID())
	s.logCallControl(r, "decline", "toAssistant", useAssistant)
	handled, err := svc.Decline(ctx, useAssistant)
	if err != nil {
		s.opError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"handledBy": handled})
}
