package hostvoice

import (
	"strconv"
	"strings"

	"github.com/f0rmatting/haobot/internal/agent/modem"
)

// AccessInfo is the P-Access-Network-Info for the module's serving LTE
// cell (3GPP TS 24.229 7.2A.4): the access type, then the MCC, MNC, TAC (4
// hex digits) and E-UTRAN cell id (7 hex digits). It is "" when the cell is
// not a valid LTE cell. Whether the cell is TDD comes from the raw AT+QENG
// line, so the upstream ServingCell stays as it is.
func AccessInfo(cell modem.ServingCell) string {
	if !cell.Valid || cell.RAT != "LTE" {
		return ""
	}
	tac, ok1 := hexPad(cell.TAC, 4)
	eci, ok2 := hexPad(cell.CellID, 7)
	if !ok1 || !ok2 || !digits(cell.MCC, 3, 3) || !digits(cell.MNC, 2, 3) {
		return ""
	}
	access := "3GPP-E-UTRAN-FDD"
	if duplex(cell.Raw) == "TDD" {
		access = "3GPP-E-UTRAN-TDD"
	}
	return access + "; utran-cell-id-3gpp=" + cell.MCC + cell.MNC + tac + eci
}

// duplex is the fourth field of the raw servingcell line: FDD or TDD.
func duplex(raw string) string {
	for line := range strings.SplitSeq(raw, "\n") {
		fields := strings.Split(line, ",")
		if len(fields) > 3 && strings.Trim(strings.TrimSpace(fields[0]), `"`) == "servingcell" {
			return strings.ToUpper(strings.Trim(strings.TrimSpace(fields[3]), `"`))
		}
	}
	return ""
}

// hexPad upper-cases a hex number and pads it with zeros to width.
func hexPad(s string, width int) (string, bool) {
	s = strings.TrimSpace(s)
	if s == "" || len(s) > width {
		return "", false
	}
	if _, err := strconv.ParseUint(s, 16, 32); err != nil {
		return "", false
	}
	return strings.Repeat("0", width-len(s)) + strings.ToUpper(s), true
}

func digits(s string, min, max int) bool {
	if len(s) < min || len(s) > max {
		return false
	}
	return strings.Trim(s, "0123456789") == ""
}
