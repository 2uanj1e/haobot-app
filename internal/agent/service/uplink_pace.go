package service

import (
	"io"
	"sync"
	"time"
)

// pacedPort is a call audio port whose uplink keeps pace with its downlink:
// it takes one frame for each frame the modem delivers. Uplink left unplayed
// at hangup makes the modem refuse the next call's uplink for about ten
// seconds (see voice_ready.go). Saving at most two allowances limits both
// the burst after a large read and the uplink sent after downlink stops.
type pacedPort struct {
	port   io.ReadWriteCloser
	frame  int // bytes
	opened time.Time

	mu          sync.Mutex
	ready       *sync.Cond
	sawDownlink bool
	partial     int // bytes toward the next frame
	allowance   int // complete frames available to Write
	closed      bool

	fallback  *time.Timer
	closeOnce sync.Once
	closeErr  error
}

const (
	maxUplinkAllowance   = 2
	leftoverDownlinkTime = 100 * time.Millisecond
	noDownlinkWait       = time.Second
)

func newPacedPort(port io.ReadWriteCloser, frame int) *pacedPort {
	p := &pacedPort{port: port, frame: frame, opened: time.Now()}
	p.ready = sync.NewCond(&p.mu)
	// The first write may already be asleep when the no-downlink wait expires.
	p.fallback = time.AfterFunc(time.Until(p.opened.Add(noDownlinkWait)), func() {
		p.mu.Lock()
		p.ready.Broadcast()
		p.mu.Unlock()
	})
	return p
}

func (p *pacedPort) Read(b []byte) (int, error) {
	n, err := p.port.Read(b)
	// The first reads may contain downlink left over from the previous call.
	if n > 0 && time.Since(p.opened) >= leftoverDownlinkTime {
		p.mu.Lock()
		if !p.sawDownlink {
			p.sawDownlink = true
			p.fallback.Stop()
		}
		total := p.partial + n
		p.partial = total % p.frame
		if frames := total / p.frame; frames > 0 {
			p.allowance = min(maxUplinkAllowance, p.allowance+frames)
			p.ready.Signal()
		}
		p.mu.Unlock()
	}
	return n, err
}

func (p *pacedPort) Write(b []byte) (int, error) {
	if !p.waitToWrite() {
		return 0, io.ErrClosedPipe
	}
	return p.port.Write(b)
}

// Wait before picking a microphone or assistant frame: a downlink stall
// must not release pre-mute speech or a cancelled greeting on recovery.
func (p *pacedPort) waitToWrite() bool {
	p.mu.Lock()
	for !p.closed && p.allowance == 0 {
		if !p.sawDownlink && time.Since(p.opened) >= noDownlinkWait {
			break
		}
		p.ready.Wait()
	}
	if p.closed {
		p.mu.Unlock()
		return false
	}
	if p.allowance > 0 {
		p.allowance--
	}
	p.mu.Unlock()
	return true
}

func (p *pacedPort) Close() error {
	p.closeOnce.Do(func() {
		p.mu.Lock()
		p.closed = true
		p.fallback.Stop()
		p.ready.Broadcast()
		p.mu.Unlock()
		p.closeErr = p.port.Close()
	})
	return p.closeErr
}
