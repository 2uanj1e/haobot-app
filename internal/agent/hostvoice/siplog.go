package hostvoice

import (
	"context"
	"log/slog"

	"github.com/emiago/sipgo/sip"

	"github.com/f0rmatting/haobot/internal/agent/ims"
)

// UseSIPLogger sends the SIP library's own logging to log, through
// SIPLogger. Call it once at startup when host voice is on.
func UseSIPLogger(log *slog.Logger) {
	sip.SetDefaultLogger(SIPLogger(log))
}

// SIPLogger is a logger for the SIP library: warnings and errors only,
// without their attributes (they carry whole SIP messages) except an
// error, and with IP addresses and long digit runs (IMSI, IMEI, phone
// numbers) masked.
func SIPLogger(log *slog.Logger) *slog.Logger {
	if log == nil {
		log = slog.Default()
	}
	return slog.New(sipHandler{next: log.Handler()})
}

type sipHandler struct{ next slog.Handler }

// redact masks addresses and long digit runs (IMSI, IMEI, numbers), as
// the signalling summaries do.
func redact(s string) string { return ims.Redact(s) }

func (h sipHandler) Enabled(ctx context.Context, level slog.Level) bool {
	return level >= slog.LevelWarn && h.next.Enabled(ctx, level)
}

func (h sipHandler) Handle(ctx context.Context, r slog.Record) error {
	out := slog.NewRecord(r.Time, r.Level, "sip: "+redact(r.Message), r.PC)
	r.Attrs(func(a slog.Attr) bool {
		if a.Key == "err" || a.Key == "error" {
			out.AddAttrs(slog.String("err", redact(a.Value.String())))
		}
		return true
	})
	return h.next.Handle(ctx, out)
}

// WithAttrs drops the attributes: the library adds messages and addresses
// this way too.
func (h sipHandler) WithAttrs([]slog.Attr) slog.Handler { return h }

func (h sipHandler) WithGroup(string) slog.Handler { return h }
