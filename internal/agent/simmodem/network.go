package simmodem

import (
	"net/netip"
	"sync"

	"github.com/f0rmatting/haobot/internal/agent/imsnet"
	"github.com/f0rmatting/haobot/internal/agent/qmi/qmitest"
	"github.com/f0rmatting/haobot/internal/agent/simims"
)

// network is the operator side the devices' ims connections reach: the
// simulated IMS core and a router between it and the devices. Packets from
// a device go to the core; packets from the core go to the device that has
// their destination address, or are dropped.
type network struct {
	core *simims.Core
	end  *imsnet.PipeEnd // the router's end; the core's stack is on the other
	peer *imsnet.PipeEnd // the core's end, for tests that play the core

	mu    sync.Mutex
	ports map[netip.Addr]*qmitest.Port
}

func newNetwork(devices []*Device) (*network, error) {
	end, coreEnd := imsnet.Pipe()
	n := &network{end: end, peer: coreEnd, ports: map[netip.Addr]*qmitest.Port{}}
	core, err := simims.New(simims.Config{Submitted: func(number string, tpdu []byte) {
		for _, d := range devices {
			if d.Number() == number {
				d.submitByIMS(n.core, tpdu)
			}
		}
	}}, coreEnd)
	if err != nil {
		end.Close()
		return nil, err
	}
	for _, d := range devices {
		k, opc := d.SIMKeys()
		core.AddSubscriber(d.IMSI(), d.Number(), k, opc)
		d.mu.Lock()
		isim := d.isim
		d.mu.Unlock()
		if isim != nil {
			core.SetIdentities(d.IMSI(), isim.IMPI, isim.Domain, isim.IMPUs)
		}
	}
	n.core = core
	go n.down()
	return n, nil
}

// down carries the core's packets to the devices.
func (n *network) down() {
	buf := make([]byte, 65535)
	for {
		size, err := n.end.ReadPacket(buf)
		if err != nil {
			return
		}
		dst, ok := ipv6Addr(buf[:size], 24)
		if !ok {
			continue
		}
		n.mu.Lock()
		p := n.ports[dst]
		n.mu.Unlock()
		if p != nil {
			p.Deliver(buf[:size])
		}
	}
}

// uplink takes a packet from the device at addr to the core. A packet with
// another source address is dropped, as a gateway drops spoofed ones.
func (n *network) uplink(addr netip.Addr, pkt []byte) {
	if src, ok := ipv6Addr(pkt, 8); ok && src == addr {
		n.end.WritePacket(pkt)
	}
}

func (n *network) attach(addr netip.Addr, p *qmitest.Port) {
	n.mu.Lock()
	n.ports[addr] = p
	n.mu.Unlock()
}

func (n *network) detach(addr netip.Addr, p *qmitest.Port) {
	n.mu.Lock()
	if n.ports[addr] == p {
		delete(n.ports, addr)
	}
	n.mu.Unlock()
}

func (n *network) close() {
	n.core.Close()
	n.end.Close()
}

// ipv6Addr reads the 16-byte address at off of an IPv6 packet: 8 for the
// source, 24 for the destination.
func ipv6Addr(pkt []byte, off int) (netip.Addr, bool) {
	if len(pkt) < 40 || pkt[0]>>4 != 6 {
		return netip.Addr{}, false
	}
	return netip.AddrFrom16([16]byte(pkt[off : off+16])), true
}
