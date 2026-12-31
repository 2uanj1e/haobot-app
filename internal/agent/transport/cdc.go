package transport

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"maps"
	"slices"
	"sync"
	"time"

	"github.com/f0rmatting/haobot/internal/agent/qmi"
)

// cdcDevice is one USB interface of a CDC-WDM style function, a module's
// QMI port: control requests on endpoint 0, notifications on its interrupt
// endpoint, data on its bulk pair.
type cdcDevice interface {
	Control(requestType, request uint8, value, index uint16, data []byte, timeout time.Duration) (int, error)
	Interrupt(buf []byte, timeout time.Duration) (int, error) // errUSBTimeout when nothing came
	BulkIn(buf []byte, timeout time.Duration) (int, error)    // errUSBTimeout when nothing came
	BulkOut(data []byte, timeout time.Duration) (int, error)
	MaxPacketOut() int // of the bulk OUT endpoint
	Close() error      // releases the interface
}

var errUSBTimeout = errors.New("usb timeout")

// CDC requests (USB CDC 1.2), the way Linux cdc-wdm drives a QMI port.
const (
	cdcHostToDevice      = 0x21 // class request to the interface
	cdcDeviceToHost      = 0xA1
	cdcSendEncapsulated  = 0x00
	cdcGetEncapsulated   = 0x01
	cdcSetLineState      = 0x22
	cdcDTR               = 0x0001
	cdcResponseAvailable = 0x01

	cdcResponseSize   = 4096
	cdcPacketSize     = 16384 // a multiple of the bulk packet size, above any MTU
	cdcControlTimeout = 2 * time.Second
	cdcWriteTimeout   = 2 * time.Second
	// cdcWait bounds each interrupt and bulk read, so Close never waits long.
	cdcWait = 250 * time.Millisecond
	// cdcAnswerWithin is the longest wwan-go waits for an answer
	// (qcom.DefaultRequestTimeout); after that nobody wants it.
	cdcAnswerWithin = 30 * time.Second
)

// cdcPollAfter is how long after a control message the link fetches the
// reply itself when the module has sent no notification.
var cdcPollAfter = time.Second

// cdcLink is a qmi.Link over a cdcDevice.
type cdcLink struct {
	dev   cdcDevice
	iface uint16

	frames chan []byte
	dead   chan struct{} // the notification reader failed
	err    error         // why; set before dead closes
	closed chan struct{}
	once   sync.Once
	wg     sync.WaitGroup

	ctlMu      sync.Mutex           // one control transfer at a time; it guards these three
	owed       bool                 // replies may still be waiting, or on their way
	last       time.Time            // when the last control message or fetch was
	unanswered map[qmiTxn]time.Time // requests without an answer yet, and when they went out

	readMu  sync.Mutex
	writeMu sync.Mutex
	buf     []byte
}

var _ qmi.Link = (*cdcLink)(nil)

// newCDCLink raises DTR on the interface (an EC20 sends no data without it,
// as Linux's qmi_wwan knows) and starts reading its notifications.
func newCDCLink(dev cdcDevice, iface uint16) (*cdcLink, error) {
	l := &cdcLink{
		dev: dev, iface: iface,
		frames: make(chan []byte, 64), dead: make(chan struct{}), closed: make(chan struct{}),
		unanswered: map[qmiTxn]time.Time{},
		buf:        make([]byte, cdcPacketSize),
	}
	if _, err := dev.Control(cdcHostToDevice, cdcSetLineState, cdcDTR, iface, nil, cdcControlTimeout); err != nil {
		dev.Close()
		return nil, fmt.Errorf("%d 号口设不上 DTR：%w", iface, err)
	}
	l.wg.Add(1)
	go l.notifications()
	return l, nil
}

// notifications waits for "response available" and fetches each reply.
// While a control message is owed a reply and no notification has come for
// cdcPollAfter, it fetches anyway, until every request has its answer and the
// module has nothing left: a missed notification then costs a second, not the
// transaction, however long the module takes. Only a failing interrupt
// endpoint ends the link; a failed fetch counts as nothing pending.
func (l *cdcLink) notifications() {
	defer l.wg.Done()
	note := make([]byte, 64) // notifications are 8–10 bytes; room for a full interrupt packet
	for {
		select {
		case <-l.closed:
			return
		default:
		}
		n, err := l.dev.Interrupt(note, cdcWait)
		switch {
		case errors.Is(err, errUSBTimeout):
			l.ctlMu.Lock()
			late := l.owed && time.Since(l.last) >= cdcPollAfter
			l.ctlMu.Unlock()
			if late {
				l.fetch()
			}
		case err != nil:
			select {
			case <-l.closed:
			default:
				l.err = fmt.Errorf("%d 号口的通知读不了：%w", l.iface, err)
				close(l.dead)
			}
			return
		case n >= 2 && note[0] == cdcDeviceToHost && note[1] == cdcResponseAvailable:
			l.fetch()
		}
	}
}

// fetch gets one encapsulated response and queues the QMUX frames in it.
func (l *cdcLink) fetch() {
	buf := make([]byte, cdcResponseSize)
	l.ctlMu.Lock()
	n, err := l.dev.Control(cdcDeviceToHost, cdcGetEncapsulated, 0, l.iface, buf, cdcControlTimeout)
	var frames [][]byte
	if err == nil {
		frames = splitQMUX(buf[:n])
	}
	for _, f := range frames {
		if txn, answer, ok := qmiTxnOf(f); ok && answer {
			delete(l.unanswered, txn)
		}
	}
	if len(frames) == 0 { // else look again later in case more is waiting
		maps.DeleteFunc(l.unanswered, func(_ qmiTxn, sent time.Time) bool { return time.Since(sent) >= cdcAnswerWithin })
		l.owed = len(l.unanswered) > 0
	}
	l.last = time.Now()
	l.ctlMu.Unlock()
	for _, f := range frames {
		select {
		case l.frames <- f:
		case <-l.closed:
			return
		}
	}
}

// splitQMUX cuts a response into QMUX frames: marker 0x01, a little-endian
// length that leaves out the marker, then the rest of the frame. An empty
// response gives none.
func splitQMUX(b []byte) [][]byte {
	var out [][]byte
	for len(b) >= 6 && b[0] == 0x01 {
		n := int(binary.LittleEndian.Uint16(b[1:])) + 1
		if n < 6 || n > len(b) {
			break
		}
		out = append(out, slices.Clone(b[:n]))
		b = b[n:]
	}
	return out
}

// qmiTxn tells one QMI request from another; its answer carries the same.
type qmiTxn struct {
	service, client uint8
	id, message     uint16
}

// qmiTxnOf reads the headers of a QMUX frame. answer is false for a request
// and for an indication.
func qmiTxnOf(f []byte) (txn qmiTxn, answer, ok bool) {
	if len(f) < 11 {
		return qmiTxn{}, false, false
	}
	txn = qmiTxn{service: f[4], client: f[5]}
	if txn.service == 0 { // the control service counts transactions in one byte
		txn.id, txn.message = uint16(f[7]), binary.LittleEndian.Uint16(f[8:])
		return txn, f[6] == 0x01, true
	}
	txn.id, txn.message = binary.LittleEndian.Uint16(f[7:]), binary.LittleEndian.Uint16(f[9:])
	return txn, f[6] == 0x02, true
}

func (l *cdcLink) WriteControl(frame []byte) error {
	l.ctlMu.Lock()
	defer l.ctlMu.Unlock()
	select {
	case <-l.closed: // checked under ctlMu: Close releases the interface under it
		return qmi.ErrClosed
	default:
	}
	if _, err := l.dev.Control(cdcHostToDevice, cdcSendEncapsulated, 0, l.iface, frame, cdcControlTimeout); err != nil {
		return fmt.Errorf("%d 号口发不出控制消息：%w", l.iface, err)
	}
	l.owed, l.last = true, time.Now()
	if txn, _, ok := qmiTxnOf(frame); ok {
		l.unanswered[txn] = l.last
	}
	return nil
}

func (l *cdcLink) ReadControl(ctx context.Context) ([]byte, error) {
	select {
	case f := <-l.frames:
		return f, nil
	case <-l.dead:
		return nil, l.err
	case <-l.closed:
		return nil, qmi.ErrClosed
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// ReadPacket returns one IP packet: with the raw-IP format a bulk transfer
// carries exactly one.
func (l *cdcLink) ReadPacket(b []byte) (int, error) {
	l.readMu.Lock()
	defer l.readMu.Unlock()
	for {
		select {
		case <-l.closed:
			return 0, qmi.ErrClosed
		default:
		}
		n, err := l.dev.BulkIn(l.buf, cdcWait)
		switch {
		case errors.Is(err, errUSBTimeout), err == nil && n == 0:
			continue
		case err != nil:
			return 0, err
		}
		return copy(b, l.buf[:n]), nil
	}
}

// WritePacket sends one IP packet. A packet filling whole bulk packets is
// followed by a zero-length one, or the module would wait for the rest.
func (l *cdcLink) WritePacket(p []byte) error {
	l.writeMu.Lock()
	defer l.writeMu.Unlock()
	select {
	case <-l.closed:
		return qmi.ErrClosed
	default:
	}
	n, err := l.dev.BulkOut(p, cdcWriteTimeout)
	if err == nil && n != len(p) {
		err = fmt.Errorf("只发出 %d/%d 字节", n, len(p))
	}
	if err == nil && len(p) > 0 {
		if size := l.dev.MaxPacketOut(); size > 0 && len(p)%size == 0 {
			_, err = l.dev.BulkOut(nil, cdcWriteTimeout)
		}
	}
	return err
}

// Close stops the reader, waits for transfers in flight, drops DTR and
// releases the interface. Every transfer has a timeout, so it returns
// within a few seconds; afterwards no method touches the device.
func (l *cdcLink) Close() error {
	l.once.Do(func() {
		close(l.closed)
		l.wg.Wait()
		l.readMu.Lock() // in-flight reads give up within cdcWait
		l.writeMu.Lock()
		l.ctlMu.Lock()
		l.dev.Control(cdcHostToDevice, cdcSetLineState, 0, l.iface, nil, cdcControlTimeout)
		l.dev.Close()
		l.ctlMu.Unlock()
		l.writeMu.Unlock()
		l.readMu.Unlock()
	})
	return nil
}
