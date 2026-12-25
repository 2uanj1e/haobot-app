package imsnet

import (
	"io"
	"sync"
)

// PipeEnd is one end of an in-memory packet link.
type PipeEnd struct {
	in   <-chan []byte
	out  chan<- []byte
	done chan struct{}
	once *sync.Once
}

// Pipe returns two connected packet links. Closing either end closes both:
// reads then return io.EOF.
func Pipe() (*PipeEnd, *PipeEnd) {
	ab, ba := make(chan []byte, 512), make(chan []byte, 512)
	done, once := make(chan struct{}), new(sync.Once)
	return &PipeEnd{in: ba, out: ab, done: done, once: once}, &PipeEnd{in: ab, out: ba, done: done, once: once}
}

// ReadPacket waits for the next packet.
func (p *PipeEnd) ReadPacket(b []byte) (int, error) {
	select {
	case pkt := <-p.in:
		return copy(b, pkt), nil
	case <-p.done:
		return 0, io.EOF
	}
}

// WritePacket sends a copy of pkt to the other end.
func (p *PipeEnd) WritePacket(pkt []byte) error {
	c := append([]byte(nil), pkt...)
	select {
	case p.out <- c:
		return nil
	case <-p.done:
		return io.ErrClosedPipe
	}
}

// Close closes both ends.
func (p *PipeEnd) Close() error {
	p.once.Do(func() { close(p.done) })
	return nil
}
