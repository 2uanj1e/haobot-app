// Package simmodem provides in-memory EC20 devices with SMS storage and voice calls.
package simmodem

import (
	"fmt"
	"io"
	"slices"
	"sync"

	"github.com/warthog618/sms"
)

// Hub owns a fixed set of independent simulated modems.
type Hub struct {
	names   []string
	devices map[string]*Device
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
