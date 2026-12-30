// Package simmodem provides in-memory EC20 devices with SMS storage and voice calls.
package simmodem

import (
	"fmt"
	"io"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/damonto/wwan-go/qcom"
	"github.com/warthog618/sms"

	"github.com/f0rmatting/haobot/internal/agent/aka"
	"github.com/f0rmatting/haobot/internal/agent/qmi"
)

// Hub owns a fixed set of independent simulated modems.
type Hub struct {
	names   []string
	devices map[string]*Device

	mu  sync.Mutex
	net *network // the simulated IMS core, from the first OpenQMI
}

// NewHub creates n devices named sim0, sim1 and so on.
func NewHub(n int) *Hub {
	h := &Hub{devices: make(map[string]*Device)}
	for i := 0; i < n; i++ {
		name := fmt.Sprintf("sim%d", i)
		h.names = append(h.names, name)
		h.devices[name] = &Device{
			name: name, suffix: fmt.Sprintf("%02d", i+1),
			encoder: sms.NewEncoder(sms.AsDeliver), submits: sms.NewCollector(),
			usim:  &aka.SoftSIM{K: simK, OPc: simOPc},
			imsOn: true, rebootTime: defaultRebootTime,
		}
	}
	return h
}

// Default is the hub used by the sim transport. Replace it before starting
// a manager on that transport, never while one is running.
var Default = NewHub(1)

// Names returns a copy of the device names in creation order.
func (h *Hub) Names() []string { return slices.Clone(h.names) }

// Device returns the named modem, or nil if the name is unknown.
func (h *Hub) Device(name string) *Device { return h.devices[name] }

// Open opens the named device's AT port for one caller at a time.
// Device state survives closing and reopening the port.
func (h *Hub) Open(name string) (io.ReadWriteCloser, error) {
	d := h.Device(name)
	if d == nil {
		return nil, fmt.Errorf("找不到模拟模组 %q", name)
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.rebooting {
		return nil, errRebooting(name)
	}
	if d.port != nil {
		return nil, fmt.Errorf("模拟模组 %q 的 AT 口已打开", name)
	}
	d.port = newATPort(d)
	if d.call != nil && d.call.Incoming && d.call.answered.IsZero() {
		d.ringLocked(d.call)
	}
	return d.port, nil
}

// Device represents one modem with its own identity, SMS storage and call state.
type Device struct {
	name, suffix string

	mu        sync.Mutex
	port      *atPort
	call      *voiceCall
	callID    int // last CLCC voice index assigned on this device
	audio     *audioPort
	voiceUSB  bool
	forwards  [4]forwarding
	encoder   *sms.Encoder
	submits   *sms.Collector
	nextIndex int
	inbox     []storedPDU
	sent      []SentSMS

	usim    *aka.SoftSIM  // AT+CSIM, see usim.go
	usimOff atomic.Bool   // the card's selected directory is not the USIM; under qmitest's lock too, so no mu
	usimSW  uint16        // nonzero: AUTHENTICATE fails with this status word
	isim    *qmi.ISIM     // the SIM's ISIM, read over QMI; nil: none
	isimErr qcom.QMIError // nonzero: reading the ISIM fails with this
	imsMode int           // AT+QCFG="ims": 0 by MBN, 1 on, 2 off
	imsOn   bool          // the module's own IMS runs, as imsMode last took effect
	// imsAtReboot applies imsMode only at the next reboot, like real
	// EC20 firmware; otherwise it applies at once. zeroKeepsOff is the
	// firmware quirk where 0 (by MBN) does not turn an IMS that was off back
	// on. forceIMSOn keeps the module's own IMS ready whatever the setting.
	imsAtReboot  bool
	zeroKeepsOff bool
	forceIMSOn   bool
	rebooting    bool          // after AT+CFUN=1,1, see reboot.go
	rebootTime   time.Duration // how long a reboot keeps the ports away
	dropDelay    time.Duration // how long the AT port still answers after OK to a reboot
	refuseReboot bool          // AT+CFUN=1,1 answers ERROR
	weakSignal   bool          // AT+QENG tells of a cell barely received
	reboots      int
	hungUntil    time.Time // the AT port answers nothing until then, see hang
	imsRefuse    uint16    // nonzero: the ims connection is refused with this end reason
	imsSet       func()    // runs after AT+QCFG="ims",n takes effect, before its OK
	imsHang      bool      // the QMI port leaves Stop Network unanswered
	qmi          *qmiLink  // the open QMI port, see qmi.go
}

// Name returns the device name used to open its AT port.
func (d *Device) Name() string { return d.name }

// IMEI returns the identifier reported by AT+CGSN.
func (d *Device) IMEI() string { return "8660000000010" + d.suffix }

// Number returns the device's own phone number, as reported by AT+CNUM.
func (d *Device) Number() string { return "138000010" + d.suffix }

// ATOpen reports whether the AT port is in use so tests can wait for its release.
func (d *Device) ATOpen() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.port != nil
}
