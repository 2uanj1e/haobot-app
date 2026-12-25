package hostvoice

import (
	"strings"
	"testing"
	"time"

	"github.com/f0rmatting/haobot/internal/agent/modem"
)

func TestAccessInfo(t *testing.T) {
	lte := func(duplex, tac, eci string) modem.ServingCell {
		return modem.ServingCell{
			RAT: "LTE", MCC: "460", MNC: "00", TAC: tac, CellID: eci, Valid: true,
			Raw: `"servingcell","NOCONN","LTE","` + duplex + `",460,00,` + eci + `,1,1650,3,5,5,` + tac + `,-85,-10,-65,20`,
		}
	}
	for _, c := range []struct {
		name string
		cell modem.ServingCell
		want string
	}{
		{"FDD", lte("FDD", "1A", "1a2b"), "3GPP-E-UTRAN-FDD; utran-cell-id-3gpp=46000001A0001A2B"},
		{"TDD", lte("TDD", "5A0F", "8F0A31B"), "3GPP-E-UTRAN-TDD; utran-cell-id-3gpp=460005A0F8F0A31B"},
		{"three-digit MNC", func() modem.ServingCell { c := lte("FDD", "1", "1"); c.MNC = "011"; return c }(), "3GPP-E-UTRAN-FDD; utran-cell-id-3gpp=46001100010000001"},
		{"not LTE", modem.ServingCell{RAT: "WCDMA", Valid: false, MCC: "460", MNC: "00"}, ""},
		{"no cell", modem.ServingCell{}, ""},
		{"ECI too long", lte("FDD", "1A", "123456789"), ""},
		{"TAC not hex", lte("FDD", "-", "1A2B"), ""},
	} {
		if got := AccessInfo(c.cell); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}

func TestLineSendsAccessInfo(t *testing.T) {
	b := newBench(t)
	b.start(t)
	var last string
	waitFor(t, 3*time.Second, "a REGISTER", func() bool {
		r := b.hub.Core().LastRegister(b.dev.Number())
		if r == nil {
			return false
		}
		if h := r.GetHeader("P-Access-Network-Info"); h != nil {
			last = h.Value()
		}
		return true
	})
	if !strings.HasPrefix(last, "3GPP-E-UTRAN-FDD; utran-cell-id-3gpp=46000") {
		t.Fatalf("P-Access-Network-Info %q", last)
	}
}
