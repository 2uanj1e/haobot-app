package qmi

import (
	"context"
	"encoding/binary"
	"errors"
)

// Ping asks the port for its QMI service versions (CTL Get Version Info)
// and returns once any answer comes: the port is alive and speaks QMI. It
// takes over ReadControl, so call it before StartData.
func Ping(ctx context.Context, l Link) error {
	const txn, msg = 0xFE, 0x0021
	// QMUX header (control service, client 0), CTL header (request), no TLVs.
	req := []byte{0x01, 0x0B, 0x00, 0x00, 0x00, 0x00, 0x00, txn, msg, 0x00, 0x00, 0x00}
	if err := l.WriteControl(req); err != nil {
		return err
	}
	for {
		f, err := l.ReadControl(ctx)
		if err != nil {
			if ctx.Err() != nil {
				return errors.New("QMI 口没有回应")
			}
			return err
		}
		if len(f) >= 10 && f[4] == 0x00 && f[6] == 0x01 && f[7] == txn && binary.LittleEndian.Uint16(f[8:]) == msg {
			return nil
		}
	}
}
