package web

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/coder/websocket"
	"github.com/f0rmatting/haobot/internal/agent/service"
)

// Cover rejections before callAudio too (authentication, scope and card
// lookup). Never log a URL, raw header, WebSocket error or target identifier.
type audioResponse struct {
	http.ResponseWriter
	log *slog.Logger
}

func (w audioResponse) Unwrap() http.ResponseWriter { return w.ResponseWriter }

const audioPattern = "GET /api/devices/{id}/call/audio"
const audioErrorHeader = "X-Call-Audio-Error"

func (w audioResponse) WriteHeader(status int) {
	if status >= 400 {
		reason := w.Header().Get(audioErrorHeader)
		if reason == "" {
			switch status {
			case 401:
				reason = "auth"
			case 404, 503:
				reason = "card"
			case 422:
				reason = "scope"
			case 400, 403, 405, 426, 501:
				reason = "upgrade"
			default:
				reason = "server"
			}
			w.Header().Set(audioErrorHeader, reason)
		}
		w.log.Warn("通话声音连接被拒绝", "reason", reason, "status", status)
	}
	w.ResponseWriter.WriteHeader(status)
}

func (s *Server) audioDiagnostics(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		next(audioResponse{w, s.Log}, r)
	}
}

func wantsAudioErrors(r *http.Request, a service.CallTarget) bool {
	return a.Phone != 0 && r.Header.Get("X-Call-Audio-Errors") == "1"
}

func (s *Server) rejectAudioScope(w http.ResponseWriter, r *http.Request) {
	if conn, err := websocket.Accept(w, r, nil); err == nil {
		s.audioError(r.Context(), conn, "scope")
	}
}

func (s *Server) audioError(ctx context.Context, conn *websocket.Conn, code service.AudioRejection) {
	defer conn.CloseNow()
	s.Log.Warn("通话声音连接被拒绝", "reason", string(code))
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	_ = conn.Write(ctx, websocket.MessageText, []byte("audio-error:"+string(code)))
}

func (s *Server) openCallAudio(w http.ResponseWriter, r *http.Request, svc *service.Service) (*websocket.Conn, *service.AudioStream) {
	a := callTarget(r)
	var conn *websocket.Conn
	var err error
	// URLSession can hide the HTTP response to a failed upgrade. New phones
	// opt into a single text error on a verified socket. No PCM is exchanged
	// unless AttachCallAudio authorizes this exact stream. Legacy callers
	// retain their HTTP rejection and the default same-origin check.
	if wantsAudioErrors(r, a) {
		conn, err = websocket.Accept(w, r, nil)
		if err != nil {
			return nil, nil
		}
	}
	best, _ := audioFormat(r.URL.Query())
	stream, err := svc.AttachCallAudio(a, best)
	if err != nil {
		var code service.AudioRejection
		if !errors.As(err, &code) {
			code = "server"
		}
		if conn != nil {
			s.audioError(r.Context(), conn, code)
		} else {
			w.Header().Set(audioErrorHeader, string(code))
			s.opError(w, err)
		}
		return nil, nil
	}
	if conn == nil {
		conn, err = websocket.Accept(w, r, nil)
		if err != nil {
			stream.Close()
			return nil, nil
		}
	}
	s.Log.Info("通话声音已连接", "phone", a.Phone != 0, "listening", a.State == "assistant")
	return conn, stream
}
