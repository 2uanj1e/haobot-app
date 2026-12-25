package simmodem

import (
	"fmt"
	"net/netip"
	"sync"

	"github.com/f0rmatting/haobot/internal/agent/qmi"
	"github.com/f0rmatting/haobot/internal/agent/qmi/qmitest"
	"github.com/f0rmatting/haobot/internal/agent/simims"
)

// Call end reasons (QMI WDS call end reason, TLV 0x10) of a refused ims
// connection.
const (
	endWrongAPN   = 1 // generic unspecified: only the ims APN is simulated
	endModuleIMS  = 3 // generic no service: the module's own IMS holds it
	ueMTU         = 1400
	uePrefixBits  = 64
	ueGatewayAddr = "fe80::1"
)

// OpenQMI opens the named device's QMI port, one caller at a time. Its
// ims connection reaches the simulated IMS core, which the first OpenQMI
// of the hub starts with every device as a subscriber. A connection comes
// up only on APN ims while the module's own VoLTE is off (imsMode 2), as
// the module's own IMS stack would otherwise hold that connection.
func (h *Hub) OpenQMI(name string) (qmi.Link, error) {
	d := h.Device(name)
	if d == nil {
		return nil, fmt.Errorf("找不到模拟模组 %q", name)
	}
	n, err := h.network()
	if err != nil {
		return nil, err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.rebooting {
		return nil, errRebooting(name)
	}
	if d.qmi != nil {
		return nil, fmt.Errorf("模拟模组 %q 的 QMI 口已打开", name)
	}
	addr := d.UEAddr()
	port := qmitest.NewPort(func(apn string) (qmitest.Settings, error) {
		switch {
		case apn != "ims":
			return qmitest.Settings{}, &qmitest.Refused{Reason: endWrongAPN}
		case d.imsAdmission() != 0:
			return qmitest.Settings{}, &qmitest.Refused{Reason: d.imsAdmission()}
		}
		return qmitest.Settings{
			Addr: netip.PrefixFrom(addr, uePrefixBits), Gateway: netip.MustParseAddr(ueGatewayAddr), MTU: ueMTU,
			PCSCF: []netip.Addr{PCSCFAddr},
		}, nil
	})
	port.SetUplink(func(pkt []byte) { n.uplink(addr, pkt) })
	port.SetCard(d.card())
	port.IgnoreStop(d.imsHang) // d.mu is held
	n.attach(addr, port)
	link := &qmiLink{Port: port}
	link.release = func() {
		n.detach(addr, port)
		d.mu.Lock()
		if d.qmi == link {
			d.qmi = nil
		}
		d.mu.Unlock()
	}
	d.qmi = link
	return link, nil
}

// DetachIMS ends the device's ims data connection the way a network
// detach does: the host gets a disconnected indication. It reports whether
// a connection was up.
func (d *Device) DetachIMS() bool {
	d.mu.Lock()
	l := d.qmi
	d.mu.Unlock()
	if l == nil || !l.Connected() {
		return false
	}
	l.Disconnect()
	return true
}

// IMSProfile is the profile number the host asked for in its latest Start
// Network on the open QMI port, 0 when it gave none or the port is closed.
func (d *Device) IMSProfile() uint8 {
	d.mu.Lock()
	l := d.qmi
	d.mu.Unlock()
	if l == nil {
		return 0
	}
	return l.StartProfile()
}

// Core returns the simulated IMS core, or nil before the first OpenQMI.
func (h *Hub) Core() *simims.Core {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.net == nil {
		return nil
	}
	return h.net.core
}

// Close stops the simulated IMS core, if started. The devices stay.
func (h *Hub) Close() error {
	h.mu.Lock()
	n := h.net
	h.net = nil
	h.mu.Unlock()
	if n != nil {
		n.close()
	}
	return nil
}

func (h *Hub) network() (*network, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.net != nil {
		return h.net, nil
	}
	devices := make([]*Device, 0, len(h.names))
	for _, name := range h.names {
		devices = append(devices, h.devices[name])
	}
	n, err := newNetwork(devices)
	if err != nil {
		return nil, fmt.Errorf("模拟核心网起不来：%w", err)
	}
	h.net = n
	return n, nil
}

// hostRegistered reports whether d is registered with the simulated core
// through its QMI port, so calls go through the core and not the module.
func (h *Hub) hostRegistered(d *Device) (*simims.Core, bool) {
	core := h.Core()
	if core == nil || !core.Registered(d.Number()) {
		return nil, false
	}
	return core, true
}

// qmiLink is an open QMI port; closing it frees the device's port.
type qmiLink struct {
	*qmitest.Port
	once    sync.Once
	release func()
}

func (l *qmiLink) Close() error {
	l.once.Do(func() {
		l.Port.Close()
		l.release()
	})
	return nil
}
