package simmodem

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/f0rmatting/haobot/internal/agent/modem"
)

// ErrBusy reports that the device already has a call in progress.
var ErrBusy = errors.New("simmodem: call in progress")

// ErrNoCall reports that there is no call eligible for the requested action.
var ErrNoCall = errors.New("simmodem: no call")

type voiceCall struct {
	modem.Call
	answered time.Time
	timer    *time.Timer // next ring or automatic remote answer
}

// callStateLocked returns the control API's call state while d.mu is held.
func (d *Device) callStateLocked() string {
	switch {
	case d.call == nil:
		return ""
	case !d.call.answered.IsZero():
		return "active"
	case d.call.Incoming:
		return "ringing"
	default:
		return "dialing"
	}
}

func (c *voiceCall) stopTimer() {
	if c.timer != nil {
		c.timer.Stop()
		c.timer = nil
	}
}

// fields returns the voice row shared by CLCC and the ccinfo state report.
func (c *voiceCall) fields() string {
	dir := 0
	if c.Incoming {
		dir = 1
	}
	return fmt.Sprintf(`%d,%d,%d,0,0,"%s",129`, c.ID, dir, c.State, c.Number)
}

func (d *Device) listCalls() string {
	d.mu.Lock()
	defer d.mu.Unlock()
	const bearer = "+CLCC: 1,1,0,1,0,\"\",128\r\n"
	if d.call == nil {
		return bearer + "OK"
	}
	return bearer + "+CLCC: " + d.call.fields() + "\r\nOK"
}

// takeCallIDLocked cycles through voice indices 2–7. The data bearer owns index 1.
func (d *Device) takeCallIDLocked() int {
	switch d.callID {
	case 0:
		d.callID = 3
	case 7:
		d.callID = 2
	default:
		d.callID++
	}
	return d.callID
}

// IncomingCall starts ringing with the given caller ID, or returns ErrBusy during another call.
func (d *Device) IncomingCall(from string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.call != nil {
		return ErrBusy
	}
	if from != "" {
		number, err := modem.CleanNumber(from)
		if err != nil {
			return err
		}
		from = number
	}
	d.call = &voiceCall{Call: modem.Call{ID: d.takeCallIDLocked(), Incoming: true, State: modem.CallIncoming, Number: from}}
	d.ringLocked(d.call)
	return nil
}

func (d *Device) ringLocked(c *voiceCall) {
	p := d.port
	if p == nil {
		return
	}
	p.emit(fmt.Sprintf("\r\nRING\r\n\r\n+CLIP: \"%s\",129\r\n", c.Number))
	c.timer = time.AfterFunc(3*time.Second, func() {
		d.mu.Lock()
		defer d.mu.Unlock()
		if d.port == p && d.call == c && c.State == modem.CallIncoming {
			d.ringLocked(c)
		}
	})
}

func (d *Device) dial(number string) string {
	d.mu.Lock()
	defer d.mu.Unlock()
	number, err := modem.CleanNumber(number)
	if d.call != nil || err != nil {
		return "ERROR"
	}
	c := &voiceCall{Call: modem.Call{ID: d.takeCallIDLocked(), State: modem.CallAlerting, Number: number}}
	d.call = c
	if !strings.HasSuffix(number, "0000") {
		c.timer = time.AfterFunc(2*time.Second, func() {
			d.mu.Lock()
			defer d.mu.Unlock()
			if d.call == c && c.State == modem.CallAlerting {
				d.answerLocked()
			}
		})
	}
	return "OK"
}

func (d *Device) answerIncoming() string {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.call == nil || d.call.State != modem.CallIncoming {
		return "ERROR"
	}
	d.answerLocked()
	return "OK"
}

// RemoteAnswer connects a pending outgoing call, or returns ErrNoCall.
func (d *Device) RemoteAnswer() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.call == nil || d.call.State != modem.CallAlerting {
		return ErrNoCall
	}
	d.answerLocked()
	return nil
}

func (d *Device) answerLocked() {
	c := d.call
	c.stopTimer()
	c.State, c.answered = modem.CallActive, time.Now()
	d.updateAudioLocked()
	if d.port != nil {
		d.port.emit("\r\n+QIND: \"ccinfo\"," + c.fields() + "\r\n")
	}
}

// RemoteHangup ends the current call and reports NO CARRIER, or returns ErrNoCall when idle.
func (d *Device) RemoteHangup() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.call == nil {
		return ErrNoCall
	}
	d.endCallLocked()
	if d.port != nil {
		d.port.emit("\r\nNO CARRIER\r\n")
	}
	return nil
}

func (d *Device) endCallLocked() {
	if d.call != nil {
		d.call.stopTimer()
		d.call = nil
		d.updateAudioLocked()
	}
}

type forwarding struct {
	enabled bool
	number  string
	toa     int
}

func (d *Device) forwardingCommand(arg string) string {
	d.mu.Lock()
	defer d.mu.Unlock()
	fields := strings.Split(arg, ",")
	reason, err := strconv.Atoi(fields[0])
	if err != nil || reason < 0 || reason >= len(d.forwards) || len(fields) < 2 {
		return "ERROR"
	}
	f := &d.forwards[reason]
	switch {
	case len(fields) == 2 && fields[1] == "0":
		f.enabled = false
	case len(fields) == 2 && fields[1] == "2":
		if !f.enabled {
			return "+CCFC: 0,1\r\nOK"
		}
		return fmt.Sprintf("+CCFC: 1,1,\"%s\",%d\r\nOK", f.number, f.toa)
	case len(fields) == 4 && fields[1] == "3":
		raw, err := strconv.Unquote(fields[2])
		if err != nil {
			return "ERROR"
		}
		number, err := modem.CleanNumber(raw)
		toa, typeErr := strconv.Atoi(fields[3])
		if err != nil || typeErr != nil || (toa != 129 && toa != 145) {
			return "ERROR"
		}
		*f = forwarding{enabled: true, number: number, toa: toa}
	default:
		return "ERROR"
	}
	return "OK"
}
