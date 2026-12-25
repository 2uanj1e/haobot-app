// Package qmi brings up a module's data connection over its QMI port. The
// QMI messages themselves come from github.com/damonto/wwan-go; this
// package adapts a Link to it and keeps the session small.
package qmi

import (
	"context"
	"errors"
)

// Link is a module's QMI port: control messages go through the CDC
// encapsulated commands, data packets through the bulk endpoints. With the
// raw-IP data format a packet is one bare IP datagram.
//
// ReadControl must return once ctx is done: a session that stops leaves the
// link open for the next one, and a read still waiting would take the next
// session's replies.
type Link interface {
	WriteControl(frame []byte) error
	ReadControl(ctx context.Context) ([]byte, error)
	ReadPacket(b []byte) (int, error)
	WritePacket(p []byte) error
	Close() error
}

// ErrClosed is returned by a link that has been closed.
var ErrClosed = errors.New("QMI 口已关闭")
