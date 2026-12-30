package web

import (
	"github.com/f0rmatting/haobot/internal/agent/quality"
	"github.com/f0rmatting/haobot/internal/agent/service"
)

// callQualityJSON is how the voice of a call that is up gets through, see
// service.CallQuality. The clients judge the last bit of the way themselves:
// from here to them.
type callQualityJSON struct {
	Line string `json:"line,omitempty"` // good, fair or poor; missing while unknown, and on a module's call
	Side string `json:"side,omitempty"` // whose reception makes it bad: home or peer; missing when nobody can tell
	Gone bool   `json:"gone,omitempty"` // nothing comes from the far end any more
	// Phone is fair or poor when the voice of whoever speaks here arrives badly.
	Phone string `json:"phone,omitempty"`
}

func toQualityJSON(q service.CallQuality) *callQualityJSON {
	j := callQualityJSON{Line: q.Line.String(), Side: string(q.Side), Gone: q.Gone}
	if q.Phone == quality.Fair || q.Phone == quality.Poor {
		j.Phone = q.Phone.String()
	}
	if j == (callQualityJSON{}) {
		return nil
	}
	return &j
}
