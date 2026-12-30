package web

import (
	"encoding/json"
	"testing"

	"github.com/f0rmatting/haobot/internal/agent/quality"
	"github.com/f0rmatting/haobot/internal/agent/service"
)

func TestQualityJSON(t *testing.T) {
	for want, q := range map[string]service.CallQuality{
		`null`:                          {},
		`{"line":"good"}`:               {Line: quality.Good, Phone: quality.Good},
		`{"line":"poor","side":"home"}`: {Line: quality.Poor, Side: service.SideHome},
		`{"line":"fair","side":"peer","gone":true}`: {Line: quality.Fair, Side: service.SidePeer, Gone: true},
		`{"line":"good","phone":"fair"}`:            {Line: quality.Good, Phone: quality.Fair},
		`{"phone":"poor"}`:                          {Phone: quality.Poor},
		`{"gone":true}`:                             {Gone: true},
	} {
		if got, err := json.Marshal(toQualityJSON(q)); err != nil || string(got) != want {
			t.Errorf("%+v: %s, %v, want %s", q, got, err, want)
		}
	}
}
