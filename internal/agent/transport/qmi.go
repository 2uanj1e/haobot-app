package transport

import (
	"errors"
	"fmt"
	"io"
	"slices"
	"sync"

	"github.com/f0rmatting/haobot/internal/agent/qmi"
	"github.com/f0rmatting/haobot/internal/agent/simmodem"
)

// ErrNoQMI: this transport has no QMI data port for host voice.
var ErrNoQMI = errors.New("串口方式没有主机通话的数据口（要用 usb 方式）")

// OpenQMI opens the QMI port of the modem whose AT port main is, for the
// host's own IMS connection. Over USB it claims the QMI interface on
// main's device handle, so close the link before main.
func OpenQMI(cfg Config, main io.ReadWriteCloser) (qmi.Link, error) {
	switch cfg.Kind {
	case KindSim:
		return simmodem.Default.OpenQMI(cfg.Device)
	case KindUSB:
		iface := cfg.qmiInterface()
		if iface < 0 {
			return nil, fmt.Errorf("%04x:%04x 的 QMI 口是几号不清楚，主机通话目前只认 EC20（4 号口）", cfg.VendorID, cfg.ProductID)
		}
		return openUSBQMI(main, iface)
	case KindSerial:
		return nil, ErrNoQMI
	default:
		return nil, fmt.Errorf("unknown transport %q", cfg.Kind)
	}
}

// qmiInterface is the USB interface of the modem's QMI port, or -1 when
// not known. Only the EC20 has been checked (2c7c:0125, interface 4, the
// one Linux's qmi_wwan binds).
func (cfg Config) qmiInterface() int {
	if cfg.VendorID == 0x2c7c && cfg.ProductID == 0x0125 {
		return 4
	}
	return -1
}

// endpointInfo is one endpoint descriptor of an interface.
type endpointInfo struct {
	Address, Attributes uint8
	MaxPacket           uint16
}

// qmiEndpoints are the endpoints a QMI port uses: notifications on an
// interrupt IN, raw IP on a bulk pair.
type qmiEndpoints struct {
	Interrupt, In, Out uint8
	MaxOut             int // packet size of Out
}

func pickEndpoints(eps []endpointInfo) (qmiEndpoints, error) {
	var got qmiEndpoints
	for _, ep := range eps {
		in := ep.Address&0x80 != 0
		switch ep.Attributes & 3 {
		case 3: // interrupt
			if in && got.Interrupt == 0 {
				got.Interrupt = ep.Address
			}
		case 2: // bulk
			switch {
			case in && got.In == 0:
				got.In = ep.Address
			case !in && got.Out == 0:
				got.Out, got.MaxOut = ep.Address, int(ep.MaxPacket&0x7FF)
			}
		}
	}
	if got.Interrupt == 0 || got.In == 0 || got.Out == 0 {
		return qmiEndpoints{}, fmt.Errorf("没有中断 IN 和 bulk IN/OUT 三个端点（找到 %d 个端点）", len(eps))
	}
	return got, nil
}

// borrowers are the ports that use another port's USB handle: the QMI
// link on the AT port's. The AT port closes them before its handle, so a
// link still in use (a host voice line slow to stop) never transfers on a
// closed handle.
var borrowers = struct {
	sync.Mutex
	m map[any][]io.Closer
}{m: map[any][]io.Closer{}}

// lend records that c uses owner's handle.
func lend(owner any, c io.Closer) {
	borrowers.Lock()
	borrowers.m[owner] = append(borrowers.m[owner], c)
	borrowers.Unlock()
}

// unlend forgets c, once it has closed itself.
func unlend(owner any, c io.Closer) {
	borrowers.Lock()
	defer borrowers.Unlock()
	list := slices.DeleteFunc(borrowers.m[owner], func(x io.Closer) bool { return x == c })
	if len(list) == 0 {
		delete(borrowers.m, owner)
	} else {
		borrowers.m[owner] = list
	}
}

// closeBorrowers closes everything using owner's handle.
func closeBorrowers(owner any) {
	borrowers.Lock()
	list := borrowers.m[owner]
	delete(borrowers.m, owner)
	borrowers.Unlock()
	for _, c := range list {
		c.Close()
	}
}
