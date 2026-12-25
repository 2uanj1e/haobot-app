package media

import (
	"encoding/binary"
	"fmt"
	"strings"
)

const dtmfKeys = "0123456789*#ABCD"

// dtmfEvent maps a key to its RFC 4733 event number.
func dtmfEvent(key byte) (byte, error) {
	i := strings.IndexByte(dtmfKeys, key)
	if i < 0 {
		return 0, fmt.Errorf("按键 %q 不能发", key)
	}
	return byte(i), nil
}

// dtmfPayload builds an RFC 4733 telephone-event payload.
func dtmfPayload(event byte, end bool, volume byte, duration uint16) []byte {
	b := volume & 0x3F
	if end {
		b |= 0x80
	}
	return binary.BigEndian.AppendUint16([]byte{event, b}, duration)
}

// parseDTMF reads the event number of a telephone-event payload.
func parseDTMF(p []byte) (key byte, ok bool) {
	if len(p) < 4 || int(p[0]) >= len(dtmfKeys) {
		return 0, false
	}
	return dtmfKeys[p[0]], true
}
