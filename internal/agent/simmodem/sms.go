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
	return d.receiveLocked(from, text)
}

func (d *Device) receiveLocked(from, text string) error {
	if text == "" {
		return errors.New("短信内容不能为空")
	}
	parts, err := d.encoder.Encode([]byte(text), sms.From(from))
	if err != nil {
		return err
	}
	if len(d.inbox)+len(parts) > storageCapacity {
		return errors.New("模拟模组短信存储空间不足")
	}

	// Prepare all PDUs before publishing any part of the message.
	added := make([]storedPDU, 0, len(parts))
	now := time.Now().In(smsZone)
	for _, part := range parts {
		part.SCTS.Time = now
		if !strings.HasPrefix(from, "+") {
			part.OA.SetTypeOfNumber(tpdu.TonUnknown)
		}
		raw, err := part.MarshalBinary()
		if err != nil {
			return err
		}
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
	part, err := sms.Unmarshal(frame.TPDU, sms.AsMO)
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

	d.mu.Lock()
	defer d.mu.Unlock()
	msg := SentSMS{To: part.DA.Number(), Text: string(text), At: time.Now()}
	if msg.To == d.Number() {
		if err := d.receiveLocked(msg.To, msg.Text); err != nil {
			return 0, err
		}
	}
	d.sent = append(d.sent, msg)
	return part.MR, nil
}
