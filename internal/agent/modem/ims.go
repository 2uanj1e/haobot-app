package modem

// handoff: what the host IMS client needs from the module: the USIM's AKA
// answer, the module's own VoLTE switch and the P-CSCF addresses of the
// ims connection. See docs/superpowers/specs/2026-12-20-host-ims-design.md.

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net/netip"
	"strconv"
	"strings"
	"time"

	"github.com/f0rmatting/haobot/internal/agent/aka"
)

// Quectel AT+QCFG="ims" modes.
const (
	IMSByMBN = 0 // as the operator configuration file says
	IMSOn    = 1
	IMSOff   = 2
)

const simTimeout = 10 * time.Second

// IMSMode reads the module's own VoLTE setting and whether VoLTE is ready.
func (m *Modem) IMSMode(ctx context.Context) (mode int, ready bool, err error) {
	lines, err := m.s.Command(ctx, `AT+QCFG="ims"`, shortTimeout)
	if err != nil {
		return 0, false, err
	}
	value, ok := field(lines, "+QCFG:")
	if !ok {
		return 0, false, errors.New("模组没有报告 VoLTE 设置")
	}
	parts := splitFields(value)
	if len(parts) < 3 || parts[0] != "ims" {
		return 0, false, fmt.Errorf("看不懂模组的 VoLTE 设置：%s", value)
	}
	mode, err1 := strconv.Atoi(parts[1])
	state, err2 := strconv.Atoi(parts[2])
	if err1 != nil || err2 != nil {
		return 0, false, fmt.Errorf("看不懂模组的 VoLTE 设置：%s", value)
	}
	return mode, state == 1, nil
}

// SetIMSMode switches the module's own VoLTE: IMSByMBN, IMSOn or IMSOff.
func (m *Modem) SetIMSMode(ctx context.Context, mode int) error {
	if mode < IMSByMBN || mode > IMSOff {
		return fmt.Errorf("VoLTE 设置只能是 0、1、2，不是 %d", mode)
	}
	_, err := m.s.Command(ctx, `AT+QCFG="ims",`+strconv.Itoa(mode), shortTimeout)
	return err
}

// PCSCF returns the P-CSCF addresses the network gave the connection cid,
// the 8th and 9th fields of AT+CGCONTRDP.
func (m *Modem) PCSCF(ctx context.Context, cid int) ([]netip.Addr, error) {
	lines, err := m.s.Command(ctx, "AT+CGCONTRDP="+strconv.Itoa(cid), shortTimeout)
	if err != nil {
		return nil, err
	}
	return parsePCSCF(lines)
}

// PDNContext is one line of a bare AT+CGCONTRDP: an active connection.
type PDNContext struct {
	CID   int
	APN   string
	PCSCF int // P-CSCF addresses on the line
}

// Contexts lists the module's active connections.
func (m *Modem) Contexts(ctx context.Context) ([]PDNContext, error) {
	lines, err := m.s.Command(ctx, "AT+CGCONTRDP", shortTimeout)
	if err != nil {
		return nil, err
	}
	var out []PDNContext
	for _, line := range lines {
		value, ok := strings.CutPrefix(line, "+CGCONTRDP:")
		if !ok {
			continue
		}
		parts := splitFields(strings.TrimSpace(value))
		if len(parts) < 3 {
			continue
		}
		cid, err := strconv.Atoi(strings.TrimSpace(parts[0]))
		if err != nil {
			continue
		}
		pcscf, _ := parsePCSCF([]string{line})
		out = append(out, PDNContext{CID: cid, APN: strings.TrimSpace(parts[2]), PCSCF: len(pcscf)})
	}
	return out, nil
}

func parsePCSCF(lines []string) ([]netip.Addr, error) {
	var out []netip.Addr
	for _, line := range lines {
		value, ok := strings.CutPrefix(line, "+CGCONTRDP:")
		if !ok {
			continue
		}
		parts := splitFields(strings.TrimSpace(value))
		for _, p := range parts[min(len(parts), 7):min(len(parts), 9)] {
			if addr, ok := parseModemAddr(p); ok {
				out = append(out, addr)
			}
		}
	}
	if len(out) == 0 {
		return nil, errors.New("网络没有给出 P-CSCF 地址")
	}
	return out, nil
}

// parseModemAddr reads an address the way modules print it: 16 dotted
// decimals for IPv6, 4 for IPv4, or the usual text form.
func parseModemAddr(s string) (netip.Addr, bool) {
	s = strings.TrimSpace(s)
	if s == "" {
		return netip.Addr{}, false
	}
	parts := strings.Split(s, ".")
	if len(parts) == 16 {
		var b [16]byte
		for i, p := range parts {
			n, err := strconv.Atoi(p)
			if err != nil || n < 0 || n > 255 {
				return netip.Addr{}, false
			}
			b[i] = byte(n)
		}
		addr := netip.AddrFrom16(b)
		return addr, !addr.IsUnspecified()
	}
	addr, err := netip.ParseAddr(s)
	if err != nil || addr.IsUnspecified() {
		return netip.Addr{}, false
	}
	return addr, true
}

// AuthenticateUSIM asks the USIM to answer an AKA challenge through
// AT+CSIM.
func (m *Modem) AuthenticateUSIM(ctx context.Context, rand, autn [16]byte) (aka.Result, error) {
	res, _, err := m.authenticate(ctx, rand, autn)
	return res, err
}

// TryUSIM finds out whether AuthenticateUSIM works, with a challenge no
// network made: a USIM that can answer refuses it for its MAC, which
// changes nothing on the card. first is the status word the card refused
// the first try with, if the USIM had to be selected, or 0.
func (m *Modem) TryUSIM(ctx context.Context) (first uint16, err error) {
	var random, autn [16]byte
	rand.Read(random[:])
	rand.Read(autn[:])
	_, first, err = m.authenticate(ctx, random, autn)
	if errors.Is(err, aka.ErrMACFailure) {
		return first, nil
	}
	if err == nil {
		err = errors.New("SIM 接受了假的鉴权数据")
	}
	return first, err
}

const (
	// selectUSIM is SELECT of 7FFF, the ADF of the application active on
	// the channel, with no answer wanted. Unlike a SELECT by name it leaves
	// the application's session and PIN alone (TS 102 221 8.3, 8.5.4).
	selectUSIM = "00A4000C027FFF"
	usimTries  = 3
)

// authenticate runs AUTHENTICATE on the card's basic channel, which the
// module uses as well. The card runs it only while the USIM is its selected
// directory (TS 31.102 7.1.1). A file read elsewhere, EF_DIR by ReadISIM for
// one, moves the selection away, and then the card refuses without looking
// at the challenge: 6985 on the EC20. So the USIM is selected and the same
// challenge sent again, more than once as the module may read a file in
// between. If it does so before GET RESPONSE, the answer is lost and the
// SIM asks for a resynchronisation when it sees the challenge again: the
// network then sends another, which is better than giving up. first is the
// first refusal, or 0.
func (m *Modem) authenticate(ctx context.Context, random, autn [16]byte) (res aka.Result, first uint16, err error) {
	for try := 1; ; try++ {
		data, sw, err := m.apdu(ctx, aka.AuthenticateAPDU(random, autn))
		if err != nil {
			return aka.Result{}, first, err
		}
		if !notRun(sw) || try == usimTries {
			res, err := aka.ParseAuthenticate(data, sw)
			return res, first, err
		}
		if first == 0 {
			first = sw
		}
		_, ssw, err := m.apdu(ctx, selectUSIM)
		if err != nil {
			return aka.Result{}, first, fmt.Errorf("SIM 鉴权失败（状态字 %04X），选 USIM 时出错：%w", sw, err)
		}
		if hi := ssw >> 8; hi != 0x90 && hi != 0x91 {
			return aka.Result{}, first, fmt.Errorf("SIM 鉴权失败（状态字 %04X），也选不中 USIM（状态字 %04X）", sw, ssw)
		}
	}
}

// notRun reports whether a status word means that the card did not start on
// the command: not allowed, wrong parameters, or an unknown instruction or
// class (TS 102 221 10.2.1).
func notRun(sw uint16) bool {
	switch sw >> 8 {
	case 0x69, 0x6A, 0x6D, 0x6E:
		return true
	}
	return false
}

// apdu sends one APDU, fetching the answer with GET RESPONSE when the card
// says 61xx.
func (m *Modem) apdu(ctx context.Context, apdu string) ([]byte, uint16, error) {
	data, sw, err := m.csim(ctx, apdu)
	if err == nil && sw>>8 == 0x61 {
		return m.csim(ctx, fmt.Sprintf("00C00000%02X", sw&0xFF))
	}
	return data, sw, err
}

// csim sends one APDU and splits the reply into data and status word.
func (m *Modem) csim(ctx context.Context, apdu string) ([]byte, uint16, error) {
	lines, err := m.s.Command(ctx, fmt.Sprintf(`AT+CSIM=%d,"%s"`, len(apdu), apdu), simTimeout)
	if err != nil {
		var cmdErr *CommandError
		if errors.As(err, &cmdErr) {
			return nil, 0, fmt.Errorf("模组不接受 SIM 卡指令（%s）", cmdErr.Result)
		}
		return nil, 0, err
	}
	value, ok := field(lines, "+CSIM:")
	if !ok {
		return nil, 0, errors.New("模组没有返回 SIM 卡的应答")
	}
	parts := splitFields(value)
	if len(parts) < 2 {
		return nil, 0, errors.New("SIM 卡的应答格式不对")
	}
	raw, err := hex.DecodeString(parts[1])
	if err != nil || len(raw) < 2 {
		return nil, 0, errors.New("SIM 卡的应答格式不对")
	}
	n := len(raw)
	return raw[:n-2], uint16(raw[n-2])<<8 | uint16(raw[n-1]), nil
}
