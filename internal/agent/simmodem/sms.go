package simmodem

import (
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/warthog618/sms"
	"github.com/warthog618/sms/encoding/pdumode"
	"github.com/warthog618/sms/encoding/tpdu"

	"github.com/f0rmatting/haobot/internal/agent/simims"
)

const storageCapacity = 255

var smsZone = time.FixedZone("UTC+8", 8*60*60)

// SentSMS records one complete outgoing message after all its parts arrive.
type SentSMS struct {
	// To is the destination phone number.
	To string
	// Text is the decoded message body.
	Text string
	// At is the time the device recorded the completed send.
	At time.Time
}

type storedPDU struct {
	index int
	stat  int // 0 unread, 1 read
	hex   string
}

// Stored returns the number of received SMS segments still in device storage.
func (d *Device) Stored() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return len(d.inbox)
}

// Sent returns a copy of the completed outgoing messages in send order.
func (d *Device) Sent() []SentSMS {
	d.mu.Lock()
	defer d.mu.Unlock()
	return slices.Clone(d.sent)
}

// ReceiveSMS stores an incoming message and notifies the open AT port of each segment.
func (d *Device) ReceiveSMS(from, text string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.receiveLocked(from, text, false)
}

// ReceiveFlash is ReceiveSMS for a class 0 SMS (闪信).
func (d *Device) ReceiveFlash(from, text string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.receiveLocked(from, text, true)
}

// segments encodes a message to the device as SMS-DELIVER TPDUs, one per
// part, of class 0 when flash is set; d.mu is held.
func (d *Device) segments(from, text string, flash bool) ([][]byte, error) {
	if text == "" {
		return nil, errors.New("短信内容不能为空")
	}
	parts, err := d.encoder.Encode([]byte(text), sms.From(from))
	if err != nil {
		return nil, err
	}
	out := make([][]byte, 0, len(parts))
	now := time.Now().In(smsZone)
	for _, part := range parts {
		part.SCTS.Time = now
		if flash {
			if part.DCS, err = part.DCS.WithClass(tpdu.MClass0); err != nil {
				return nil, err
			}
		}
		if !strings.HasPrefix(from, "+") {
			part.OA.SetTypeOfNumber(tpdu.TonUnknown)
		}
		raw, err := part.MarshalBinary()
		if err != nil {
			return nil, err
		}
		out = append(out, raw)
	}
	return out, nil
}

// smsCentre is the service centre of messages that come over IMS.
var smsCentre = []byte{0x91, 0x68, 0x31, 0x08, 0x00, 0x00, 0x00, 0xf0}

// receiveByIMS has the core send a message to the host, as an operator does
// once the host has registered: the module sees nothing of it.
func (d *Device) receiveByIMS(core *simims.Core, from, text string, flash bool) error {
	d.mu.Lock()
	parts, err := d.segments(from, text, flash)
	d.mu.Unlock()
	if err != nil {
		return err
	}
	for _, part := range parts {
		cause, err := core.DeliverSMS(d.Number(), smsCentre, part)
		if err != nil {
			return err
		}
		if cause != 0 {
			return fmt.Errorf("主机退回了短信，原因 %d", cause)
		}
	}
	return nil
}

func (d *Device) receiveLocked(from, text string, flash bool) error {
	// Prepare all PDUs before publishing any part of the message.
	parts, err := d.segments(from, text, flash)
	if err != nil {
		return err
	}
	if len(d.inbox)+len(parts) > storageCapacity {
		return errors.New("模拟模组短信存储空间不足")
	}
	added := make([]storedPDU, 0, len(parts))
	for _, raw := range parts {
		added = append(added, storedPDU{
			index: d.nextIndex + len(added) + 1,
			hex:   "00" + strings.ToUpper(hex.EncodeToString(raw)),
		})
	}
	d.nextIndex += len(added)
	d.inbox = append(d.inbox, added...)
	if d.port != nil {
		for _, part := range added {
			d.port.emit(fmt.Sprintf("\r\n+CMTI: \"ME\",%d\r\n", part.index))
		}
	}
	return nil
}

func (d *Device) listSMS() string {
	d.mu.Lock()
	defer d.mu.Unlock()
	var lines strings.Builder
	for i, part := range d.inbox {
		fmt.Fprintf(&lines, "+CMGL: %d,%d,,%d\r\n%s\r\n", part.index, part.stat, len(part.hex)/2-1, part.hex)
		d.inbox[i].stat = 1
	}
	return lines.String()
}

func (d *Device) deleteSMS(index int) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	for i, part := range d.inbox {
		if part.index == index {
			d.inbox = slices.Delete(d.inbox, i, i+1)
			return true
		}
	}
	return false
}

func (d *Device) submitSMS(payload string, length int) (byte, error) {
	frame, err := pdumode.UnmarshalHexString(payload)
	if err != nil || len(frame.TPDU) != length {
		return 0, errors.New("短信 PDU 长度或格式有误")
	}
	return d.submit(frame.TPDU, d.ReceiveSMS)
}

// submit takes one part of an outgoing message. Once all are there it is
// sent, with toSelf when it is to the device's own number.
func (d *Device) submit(raw []byte, toSelf func(from, text string) error) (byte, error) {
	part, err := sms.Unmarshal(raw, sms.AsMO)
	if err != nil || part.SmsType() != tpdu.SmsSubmit {
		return 0, errors.New("短信 PDU 类型或格式有误")
	}
	parts, err := d.submits.Collect(*part)
	if err != nil || len(parts) == 0 {
		return part.MR, err
	}
	text, err := sms.Decode(parts)
	if err != nil {
		return 0, err
	}

	msg := SentSMS{To: part.DA.Number(), Text: string(text), At: time.Now()}
	if msg.To == d.Number() {
		if err := toSelf(msg.To, msg.Text); err != nil {
			return 0, err
		}
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	d.sent = append(d.sent, msg)
	return part.MR, nil
}

// submitByIMS takes a message the host sent through the core.
func (d *Device) submitByIMS(core *simims.Core, raw []byte) error {
	_, err := d.submit(raw, func(from, text string) error {
		go d.receiveByIMS(core, from, text, false)
		return nil
	})
	return err
}

// smsHang is how long a real EC20 (R08A03M4G) answered nothing after it was
// to send an SMS while its own VoLTE was off: it takes the PDU, does not send
// it, and comes back by itself. Resetting its USB port does not help.
const smsHang = 230 * time.Second

// hang starts such a hang when the module's own VoLTE is off, and reports
// whether it did.
func (d *Device) hang() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.imsHeldLocked() {
		return false
	}
	d.hungUntil = time.Now().Add(smsHang)
	return true
}

// Hung reports whether the module answers no AT command, see smsHang.
func (d *Device) Hung() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return time.Now().Before(d.hungUntil)
}
