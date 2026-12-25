package simmodem

import (
	"encoding/hex"
	"errors"
	"fmt"
	"net/netip"
	"strconv"
	"strings"

	"github.com/damonto/wwan-go/qcom"

	"github.com/f0rmatting/haobot/internal/agent/aka"
	"github.com/f0rmatting/haobot/internal/agent/qmi"
	"github.com/f0rmatting/haobot/internal/agent/qmi/qmitest"
)

// The simulated USIMs use the key and OPc of 3GPP TS 35.208 test set 1.
var (
	simK   = [16]byte{0x46, 0x5b, 0x5c, 0xe8, 0xb1, 0x99, 0xb4, 0x9f, 0xaa, 0x5f, 0x0a, 0x2e, 0xe2, 0x38, 0xa6, 0xbc}
	simOPc = [16]byte{0xcd, 0x63, 0xcb, 0x71, 0x95, 0x4a, 0x9f, 0x4e, 0x48, 0xa5, 0x99, 0x4e, 0x37, 0xa0, 0x2b, 0xaf}
)

// PCSCFAddr is the simulated network's P-CSCF.
var PCSCFAddr = netip.MustParseAddr("fd8a:1::1")

// SIMKeys returns the Milenage key and OPc of the device's USIM.
func (d *Device) SIMKeys() (k, opc [16]byte) { return simK, simOPc }

// IMSI returns the identity reported by AT+CIMI.
func (d *Device) IMSI() string { return "4600000000010" + d.suffix }

// SetISIM puts an ISIM on the device's SIM, with identities of its own that
// the simulated network then wants for registering. Call it before the
// hub's first OpenQMI.
func (d *Device) SetISIM(id qmi.ISIM) {
	d.mu.Lock()
	d.isim = &id
	d.mu.Unlock()
}

// TestISIM is an ISIM for the device whose identities name its number, as
// an operator's do, on a home domain other than the one the IMSI gives.
func (d *Device) TestISIM() qmi.ISIM {
	const home = "gd.ims.mnc000.mcc460.3gppnetwork.org"
	return qmi.ISIM{
		IMPI: "+86" + d.Number() + "@" + home, Domain: home,
		IMPUs: []string{"sip:+86" + d.Number() + "@" + home, "tel:+86" + d.Number()},
	}
}

// FailISIM makes every read of the ISIM fail with this error, like a module
// that cannot open the application; 0 lets them through again.
func (d *Device) FailISIM(code qcom.QMIError) {
	d.mu.Lock()
	d.isimErr = code
	port, card := d.qmi, d.card()
	d.mu.Unlock()
	if port != nil {
		port.SetCard(card)
	}
}

// FailUSIM makes the USIM answer every AUTHENTICATE with this status word;
// 0 lets it work again.
func (d *Device) FailUSIM(sw uint16) {
	d.mu.Lock()
	d.usimSW = sw
	d.mu.Unlock()
}

func (d *Device) failsUSIM() uint16 {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.usimSW
}

// card is the device's SIM as its QMI port shows it; d.mu is held.
func (d *Device) card() qmitest.Card {
	return qmitest.Card{ISIM: d.isim, Refuse: d.isimErr, MF: func() { d.usimOff.Store(true) }}
}

// UEAddr is the address the device's ims connection gets: fd8a:2::<n> for
// the device whose number ends in n.
func (d *Device) UEAddr() netip.Addr {
	n, _ := strconv.Atoi(d.suffix)
	b := netip.MustParseAddr("fd8a:2::").As16()
	b[14], b[15] = byte(n>>8), byte(n)
	return netip.AddrFrom16(b)
}

// IMSMode returns the module's own VoLTE setting (AT+QCFG="ims").
func (d *Device) IMSMode() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.imsMode
}

func (d *Device) imsQuery() string {
	d.mu.Lock()
	defer d.mu.Unlock()
	ready := 0
	if d.imsHeldLocked() {
		ready = 1
	}
	return fmt.Sprintf(`+QCFG: "ims",%d,%d`, d.imsMode, ready)
}

// imsHeldLocked reports whether the module's own IMS is running. d.mu is
// held.
func (d *Device) imsHeldLocked() bool { return !d.rebooting && (d.imsOn || d.forceIMSOn) }

// imsEffectLocked is whether the module's own IMS runs once setting mode
// takes effect. d.mu is held.
func (d *Device) imsEffectLocked(mode int) bool {
	switch mode {
	case 1:
		return true
	case 2:
		return false
	}
	if d.zeroKeepsOff {
		return d.imsOn
	}
	return true
}

// SetIMSNeedsRestart makes AT+QCFG="ims" changes take effect only at the
// next reboot (AT+CFUN=1,1), as on real EC20 firmware. Until then the
// module's own IMS stays as it was.
func (d *Device) SetIMSNeedsRestart(on bool) {
	d.mu.Lock()
	d.imsAtReboot = on
	d.mu.Unlock()
}

// ZeroKeepsIMSOff copies the firmware quirk seen on a real EC20: once its
// own IMS is off, setting 0 (as the operator file says) does not turn it
// back on, not even after a reboot. Only 1 does.
func (d *Device) ZeroKeepsIMSOff(on bool) {
	d.mu.Lock()
	d.zeroKeepsOff = on
	d.mu.Unlock()
}

// ForceIMSOn keeps the module's own IMS ready whatever the setting, like
// firmware that ignores it.
func (d *Device) ForceIMSOn(on bool) {
	d.mu.Lock()
	d.forceIMSOn = on
	d.mu.Unlock()
}

// RefuseIMS makes the network refuse the ims connection with this call end
// reason; 0 accepts it again.
func (d *Device) RefuseIMS(reason uint16) {
	d.mu.Lock()
	d.imsRefuse = reason
	d.mu.Unlock()
}

// imsAdmission is why the ims connection is refused, or 0.
func (d *Device) imsAdmission() uint16 {
	d.mu.Lock()
	defer d.mu.Unlock()
	switch {
	case d.imsRefuse != 0:
		return d.imsRefuse
	case d.imsHeldLocked():
		return endModuleIMS
	}
	return 0
}

// allContexts answers a bare AT+CGCONTRDP: the internet connection, then
// the ims one.
func (d *Device) allContexts() string {
	return `+CGCONTRDP: 1,5,"cmnet","192.0.2.1.255.255.255.0","","192.0.2.53",""` + "\r\n" + d.contextDetails()
}

func (d *Device) setIMSMode(arg string) string {
	mode, err := strconv.Atoi(arg)
	if err != nil || mode < 0 || mode > 2 {
		return "ERROR"
	}
	d.mu.Lock()
	d.imsMode = mode
	if !d.imsAtReboot {
		d.imsOn = d.imsEffectLocked(mode)
	}
	hook := d.imsSet
	d.mu.Unlock()
	if hook != nil {
		hook()
	}
	return "OK"
}

// OnIMSSet runs fn each time AT+QCFG="ims",n takes effect, before the OK
// goes out: a slow fn makes a late OK.
func (d *Device) OnIMSSet(fn func()) {
	d.mu.Lock()
	d.imsSet = fn
	d.mu.Unlock()
}

// HangIMSStop makes the QMI port opened next leave Stop Network
// unanswered.
func (d *Device) HangIMSStop(on bool) {
	d.mu.Lock()
	d.imsHang = on
	d.mu.Unlock()
}

// contextDetails answers AT+CGCONTRDP=5 the way EC20 prints IPv6: local
// address, gateway, two DNS servers and two P-CSCF addresses.
func (d *Device) contextDetails() string {
	dotted := func(a netip.Addr) string {
		if !a.IsValid() {
			return ""
		}
		b := a.As16()
		parts := make([]string, 16)
		for i, x := range b {
			parts[i] = strconv.Itoa(int(x))
		}
		return strings.Join(parts, ".")
	}
	return fmt.Sprintf("+CGCONTRDP: 5,6,ims,%s, %s, %s, %s,%s,%s",
		dotted(d.UEAddr()), dotted(netip.MustParseAddr("fd8a:2::ffff")), dotted(netip.MustParseAddr("fd8a:1::53")),
		"", dotted(PCSCFAddr), "")
}

// csim runs one APDU sent with AT+CSIM: STATUS, SELECT of the master file or
// the active application, and AUTHENTICATE work, the rest are refused the
// way a card refuses an unknown instruction. AUTHENTICATE runs only while
// the USIM is selected, as on a real card (TS 31.102 7.1.1).
func (d *Device) csim(arg string) string {
	_, quoted, ok := strings.Cut(arg, ",")
	if !ok {
		return "ERROR"
	}
	apdu, err := hex.DecodeString(strings.Trim(quoted, `"`))
	if err != nil || len(apdu) < 4 {
		return "ERROR"
	}
	reply := "6D00"
	switch {
	case apdu[1] == 0xF2:
		reply = "9000"
	case apdu[1] == 0xA4 && len(apdu) >= 7 && apdu[2] == 0 && apdu[4] == 2:
		switch [2]byte(apdu[5:7]) {
		case [2]byte{0x7F, 0xFF}:
			d.usimOff.Store(false)
			reply = "9000"
		case [2]byte{0x3F, 0x00}:
			d.usimOff.Store(true)
			reply = "9000"
		default:
			reply = "6A82"
		}
	case apdu[1] == 0x88 && d.usimOff.Load():
		reply = "6985"
	case apdu[1] == 0x88 && d.failsUSIM() != 0:
		reply = fmt.Sprintf("%04X", d.failsUSIM())
	case apdu[1] == 0x88 && len(apdu) >= 39 && apdu[4] == 0x22 && apdu[5] == 16 && apdu[22] == 16:
		var rand, autn [16]byte
		copy(rand[:], apdu[6:22])
		copy(autn[:], apdu[23:39])
		d.mu.Lock()
		res, err := d.usim.Authenticate(rand, autn)
		d.mu.Unlock()
		switch {
		case errors.Is(err, aka.ErrMACFailure):
			reply = "9862"
		case err != nil:
			reply = "6F00"
		case res.AUTS != nil:
			reply = "DC0E" + hex.EncodeToString(res.AUTS) + "9000"
		default:
			reply = fmt.Sprintf("DB%02X%s10%s10%s9000", len(res.RES), hex.EncodeToString(res.RES),
				hex.EncodeToString(res.CK), hex.EncodeToString(res.IK))
		}
	}
	reply = strings.ToUpper(reply)
	return fmt.Sprintf(`+CSIM: %d,"%s"`, len(reply), reply) + "\r\nOK"
}
