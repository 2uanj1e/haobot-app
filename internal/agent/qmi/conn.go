package qmi

import (
	"context"
	"encoding/binary"
	"errors"
	"net"
	"os"
	"sync"
	"time"
)

// linkConn turns a Link's control messages into the byte stream wwan-go's
// QMI transport reads frames from. Closing it stops reading but leaves the
// link open.
type linkConn struct {
	link   Link
	ctx    context.Context
	cancel context.CancelFunc

	reading  sync.Mutex // held through Read, so Close can wait for it
	mu       sync.Mutex
	deadline time.Time
	rest     []byte // unread part of the last control message
	starter  int    // WDS client id of the last Start Network request, or -1
}

func newLinkConn(l Link) *linkConn {
	ctx, cancel := context.WithCancel(context.Background())
	return &linkConn{link: l, ctx: ctx, cancel: cancel, starter: -1}
}

func (c *linkConn) Read(b []byte) (int, error) {
	c.reading.Lock()
	defer c.reading.Unlock()
	if c.ctx.Err() != nil {
		return 0, net.ErrClosed
	}
	if len(c.rest) == 0 {
		ctx := c.ctx
		c.mu.Lock()
		deadline := c.deadline
		c.mu.Unlock()
		if !deadline.IsZero() {
			var cancel context.CancelFunc
			ctx, cancel = context.WithDeadline(ctx, deadline)
			defer cancel()
		}
		frame, err := c.link.ReadControl(ctx)
		switch {
		case c.ctx.Err() != nil:
			return 0, net.ErrClosed
		case errors.Is(err, context.DeadlineExceeded):
			return 0, os.ErrDeadlineExceeded
		case err != nil:
			return 0, err
		}
		c.rest = frame
	}
	n := copy(b, c.rest)
	c.rest = c.rest[n:]
	return n, nil
}

// Write sends one QMUX frame; wwan-go writes each request in one call.
func (c *linkConn) Write(b []byte) (int, error) {
	if c.ctx.Err() != nil {
		return 0, net.ErrClosed
	}
	// QMUX header, then the service header: flags, transaction, message.
	if len(b) >= 11 && b[4] == svcWDS && binary.LittleEndian.Uint16(b[9:]) == msgStartNetwork {
		c.mu.Lock()
		c.starter = int(b[5])
		c.mu.Unlock()
	}
	if err := c.link.WriteControl(append([]byte(nil), b...)); err != nil {
		return 0, err
	}
	return len(b), nil
}

const (
	svcWDS          = 0x01
	msgStartNetwork = 0x0020
)

// startClient is the WDS client that sent the last Start Network request:
// the module reports a connection's settings only to it.
func (c *linkConn) startClient() (uint8, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return uint8(c.starter), c.starter >= 0
}

// Close returns once no Read is in ReadControl any more: wwan-go does not
// wait for its reader, and one still there would take the first answer
// meant for the link's next user.
func (c *linkConn) Close() error {
	c.cancel()
	c.reading.Lock()
	defer c.reading.Unlock()
	return nil
}

func (c *linkConn) SetReadDeadline(t time.Time) error {
	c.mu.Lock()
	c.deadline = t
	c.mu.Unlock()
	return nil
}

// SetWriteDeadline is a no-op: a control transfer has its own timeout.
func (c *linkConn) SetWriteDeadline(time.Time) error { return nil }
