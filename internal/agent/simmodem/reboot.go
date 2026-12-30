package simmodem

import (
	"fmt"
	"io"
	"time"
)

// defaultRebootTime is how long a simulated reboot keeps the ports away; a
// real EC20 is back on USB after about 25 s.
const defaultRebootTime = 2 * time.Second

func errRebooting(name string) error { return fmt.Errorf("模拟模组 %q 正在重启", name) }

// SetRebootTime sets how long AT+CFUN=1,1 keeps the device's ports away.
func (d *Device) SetRebootTime(t time.Duration) {
	d.mu.Lock()
	d.rebootTime = t
	d.mu.Unlock()
}

// SetDropDelay keeps the AT port answering for t after it took
// AT+CFUN=1,1 with OK; the reboot starts as the port then drops.
func (d *Device) SetDropDelay(t time.Duration) {
	d.mu.Lock()
	d.dropDelay = t
	d.mu.Unlock()
}

// RefuseReboot makes AT+CFUN=1,1 answer ERROR, with no reboot.
func (d *Device) RefuseReboot(refuse bool) {
	d.mu.Lock()
	d.refuseReboot = refuse
	d.mu.Unlock()
}

// dropAndReboot is the delayed drop of SetDropDelay: whatever AT port is
// open goes away and the reboot starts.
func (d *Device) dropAndReboot() {
	d.mu.Lock()
	port := d.port
	d.mu.Unlock()
	if port != nil {
		port.input.CloseWithError(io.ErrClosedPipe)
	}
	d.reboot()
}

// Reboots counts the finished reboots (AT+CFUN=1,1).
func (d *Device) Reboots() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.reboots
}

// Rebooting reports whether a reboot keeps the ports away right now.
func (d *Device) Rebooting() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.rebooting
}

// reboot runs once AT+CFUN=1,1 has been answered: the call ends and the
// QMI port closes the way a USB drop ends them (the AT port's command loop
// returns on its own). The ports cannot be opened again for rebootTime,
// after which the VoLTE setting takes effect.
func (d *Device) reboot() {
	d.mu.Lock()
	if d.rebooting {
		d.mu.Unlock()
		return
	}
	d.rebooting = true
	d.usimOff.Store(false)
	d.endCallLocked()
	q, wait := d.qmi, d.rebootTime
	d.mu.Unlock()
	if q != nil {
		q.Close()
	}
	time.AfterFunc(wait, func() {
		d.mu.Lock()
		d.imsOn = d.imsEffectLocked(d.imsMode)
		d.reboots++
		d.rebooting = false
		d.mu.Unlock()
	})
}

// SetWeakSignal has the module receive its cell badly, or well again. Its calls
// do not suffer by it: see simims.Core.SetLine for that.
func (d *Device) SetWeakSignal(weak bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.weakSignal = weak
}
