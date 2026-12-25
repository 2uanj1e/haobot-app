//go:build cgo

package transport

/*
#cgo pkg-config: libusb-1.0
#include <libusb.h>
*/
import "C"

import (
	"fmt"
	"io"
	"sync"
	"time"
	"unsafe"

	"github.com/f0rmatting/haobot/internal/agent/qmi"
)

// usbCDC is a module's QMI interface claimed through libusb on the AT
// port's handle (macOS lets a process open a device only once). It must be
// closed before the AT port.
type usbCDC struct {
	handle *C.libusb_device_handle
	iface  C.int
	eps    qmiEndpoints
	once   sync.Once
	owner  *usbPort // whose handle this is
	link   *cdcLink // the link on top, registered with owner
}

var _ cdcDevice = (*usbCDC)(nil)

func openUSBQMI(main io.ReadWriteCloser, iface int) (qmi.Link, error) {
	p, ok := main.(*usbPort)
	if !ok {
		return nil, fmt.Errorf("%d 号口：AT 口不是用 libusb 打开的，借不到 USB 设备", iface)
	}
	found, err := interfaceEndpoints(p.handle, iface)
	if err != nil {
		return nil, fmt.Errorf("%d 号口：%w", iface, err)
	}
	eps, err := pickEndpoints(found)
	if err != nil {
		return nil, fmt.Errorf("%d 号口：%w", iface, err)
	}
	if rc := C.libusb_claim_interface(p.handle, C.int(iface)); rc != 0 {
		return nil, usbError(fmt.Sprintf("%d 号口认领不了", iface), rc)
	}
	dev := &usbCDC{handle: p.handle, iface: C.int(iface), eps: eps, owner: p}
	link, err := newCDCLink(dev, uint16(iface))
	if err != nil {
		return nil, err
	}
	dev.link = link
	lend(p, link)
	return link, nil
}

// interfaceEndpoints lists the endpoints of iface's first setting.
func interfaceEndpoints(handle *C.libusb_device_handle, iface int) ([]endpointInfo, error) {
	var config *C.struct_libusb_config_descriptor
	if rc := C.libusb_get_active_config_descriptor(C.libusb_get_device(handle), &config); rc != 0 {
		return nil, usbError("read config descriptor", rc)
	}
	defer C.libusb_free_config_descriptor(config)
	if iface < 0 || iface >= int(config.bNumInterfaces) {
		return nil, fmt.Errorf("usb interface %d does not exist (device has %d)", iface, config.bNumInterfaces)
	}
	interfaces := unsafe.Slice(config._interface, config.bNumInterfaces)
	if interfaces[iface].num_altsetting < 1 {
		return nil, fmt.Errorf("usb interface %d has no settings", iface)
	}
	setting := interfaces[iface].altsetting
	var out []endpointInfo
	for _, ep := range unsafe.Slice(setting.endpoint, setting.bNumEndpoints) {
		out = append(out, endpointInfo{Address: uint8(ep.bEndpointAddress), Attributes: uint8(ep.bmAttributes), MaxPacket: uint16(ep.wMaxPacketSize)})
	}
	return out, nil
}

func cBuf(b []byte) *C.uchar {
	if len(b) == 0 {
		return nil
	}
	return (*C.uchar)(unsafe.Pointer(&b[0]))
}

func cTimeout(d time.Duration) C.uint { return C.uint(d / time.Millisecond) }

func (d *usbCDC) Control(requestType, request uint8, value, index uint16, data []byte, timeout time.Duration) (int, error) {
	rc := C.libusb_control_transfer(d.handle, C.uint8_t(requestType), C.uint8_t(request), C.uint16_t(value), C.uint16_t(index),
		cBuf(data), C.uint16_t(len(data)), cTimeout(timeout))
	if rc < 0 {
		return 0, usbError("control", rc)
	}
	return int(rc), nil
}

// transfer runs one interrupt or bulk transfer. timedOut is set when the
// timeout ended it, with or without data moved.
func (d *usbCDC) transfer(interrupt bool, ep uint8, b []byte, timeout time.Duration) (n int, timedOut bool, err error) {
	var cn C.int
	var rc C.int
	if interrupt {
		rc = C.libusb_interrupt_transfer(d.handle, C.uchar(ep), cBuf(b), C.int(len(b)), &cn, cTimeout(timeout))
	} else {
		rc = C.libusb_bulk_transfer(d.handle, C.uchar(ep), cBuf(b), C.int(len(b)), &cn, cTimeout(timeout))
	}
	switch rc {
	case 0:
		return int(cn), false, nil
	case C.LIBUSB_ERROR_TIMEOUT:
		return int(cn), true, nil
	}
	return int(cn), false, usbError(fmt.Sprintf("endpoint %#02x", ep), rc)
}

// single is a transfer where a timeout with nothing moved is errUSBTimeout.
func (d *usbCDC) single(interrupt bool, ep uint8, b []byte, timeout time.Duration) (int, error) {
	n, timedOut, err := d.transfer(interrupt, ep, b, timeout)
	if timedOut && n == 0 {
		return 0, errUSBTimeout
	}
	return n, err
}

func (d *usbCDC) Interrupt(buf []byte, timeout time.Duration) (int, error) {
	return d.single(true, d.eps.Interrupt, buf, timeout)
}

// BulkIn reads one IP packet. A timeout that lands in the middle of a
// packet spanning several USB packets keeps reading, so the packet is not
// cut in two.
func (d *usbCDC) BulkIn(buf []byte, timeout time.Duration) (int, error) {
	total := 0
	for {
		n, timedOut, err := d.transfer(false, d.eps.In, buf[total:], timeout)
		total += n
		switch {
		case err != nil:
			return total, err
		case timedOut && total == 0:
			return 0, errUSBTimeout
		case timedOut && n > 0 && total < len(buf):
			continue // part of a packet came; the rest follows
		}
		// Done, or nothing more came after a part: hand over what there is.
		return total, nil
	}
}

func (d *usbCDC) BulkOut(data []byte, timeout time.Duration) (int, error) {
	return d.single(false, d.eps.Out, data, timeout)
}

func (d *usbCDC) MaxPacketOut() int { return d.eps.MaxOut }

func (d *usbCDC) Close() error {
	d.once.Do(func() {
		C.libusb_release_interface(d.handle, d.iface)
		if d.link != nil {
			unlend(d.owner, d.link)
		}
	})
	return nil
}
