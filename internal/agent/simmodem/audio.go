package simmodem

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"io"
	"math"
	"sync"
	"time"
)

const (
	sampleRate      = 8000
	frameTime       = 20 * time.Millisecond
	framesPerSecond = int(time.Second / frameTime)
	frameBytes      = sampleRate * 2 / framesPerSecond
	echoDelay       = time.Second
	// Allow a second of queued uplink beyond the frames awaiting their echo.
	maxEchoFrames = int(echoDelay/frameTime) + framesPerSecond
)

type echoFrame struct {
	due time.Time
	pcm []byte
}

// pcmStream is replaced whenever routing stops or a call ends. No fragment
// from one stream can complete a frame or reach a listener in the next.
type pcmStream struct {
	started time.Time
	partial []byte
	echo    []echoFrame
	down    bytes.Buffer // at most one second of unread downlink
}

type audioPort struct {
	device  *Device
	clock   *time.Ticker
	stop    chan struct{}
	done    chan struct{}
	closing bool
	ready   *sync.Cond // a clock tick or teardown wakes readers and writers
	stream  *pcmStream // guarded by device.mu

	writeMu sync.Mutex // keep one write contiguous even when it waits for space
}

// OpenAudio opens the named device's exclusive 8 kHz mono PCM port.
func (h *Hub) OpenAudio(name string) (io.ReadWriteCloser, error) {
	d := h.Device(name)
	if d == nil {
		return nil, fmt.Errorf("找不到模拟模组 %q", name)
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.audio != nil {
		return nil, fmt.Errorf("模拟模组 %q 的语音口已打开", name)
	}
	d.audio = &audioPort{
		device: d, clock: time.NewTicker(frameTime), ready: sync.NewCond(&d.mu),
		stop: make(chan struct{}), done: make(chan struct{}),
	}
	d.updateAudioLocked()
	go d.audio.run()
	return d.audio, nil
}

// AudioOpen reports whether the audio port is in use.
func (d *Device) AudioOpen() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.audio != nil
}

func (d *Device) setVoiceUSB(on bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.voiceUSB != on {
		d.voiceUSB = on
		d.updateAudioLocked()
	}
}

func (d *Device) updateAudioLocked() {
	p := d.audio
	if p == nil || p.closing {
		return
	}
	if d.voiceUSB && d.call != nil && !d.call.answered.IsZero() {
		p.stream = &pcmStream{started: time.Now()}
		p.clock.Reset(frameTime)
	} else {
		p.clock.Stop()
		p.stream = nil
	}
	p.ready.Broadcast()
}

// run clocks the downlink independently of both reads and microphone writes.
func (p *audioPort) run() {
	defer close(p.done)
	d := p.device
	for {
		select {
		case <-p.stop:
			return
		case tick := <-p.clock.C:
			d.mu.Lock()
			if s := p.stream; s != nil && tick.After(s.started) && s.down.Len()+frameBytes <= framesPerSecond*frameBytes {
				s.down.Write(s.frame(tick, d.call.answered))
				p.ready.Broadcast()
			}
			d.mu.Unlock()
		}
	}
}

// Read returns PCM in chunks of up to one frame and blocks while the line is idle.
func (p *audioPort) Read(b []byte) (int, error) {
	d := p.device
	d.mu.Lock()
	defer d.mu.Unlock()
	for !p.closing {
		if len(b) == 0 {
			return 0, nil
		}
		if s := p.stream; s != nil && s.down.Len() != 0 {
			return s.down.Read(b[:min(len(b), frameBytes)])
		}
		p.ready.Wait()
	}
	return 0, io.EOF
}

func (s *pcmStream) frame(tick, answered time.Time) []byte {
	// Each tick delivers the preceding 20 ms of audio.
	elapsed := tick.Add(-frameTime).Sub(answered)
	var pcm [frameBytes]byte
	if elapsed < time.Second {
		first := int(max(0, elapsed)/frameTime) * (frameBytes / 2)
		for i := 0; i < frameBytes/2; i++ {
			sample := int16(8000 * math.Sin(2*math.Pi*440*float64(first+i)/sampleRate))
			binary.LittleEndian.PutUint16(pcm[2*i:], uint16(sample))
		}
	} else if len(s.echo) > 0 && !tick.Before(s.echo[0].due) {
		out := s.echo[0].pcm
		s.echo[0] = echoFrame{}
		s.echo = s.echo[1:]
		return out
	}
	return pcm[:]
}

// Write collects complete uplink frames even when a write splits a sample.
func (p *audioPort) Write(b []byte) (int, error) {
	p.writeMu.Lock()
	defer p.writeMu.Unlock()
	d := p.device
	d.mu.Lock()
	defer d.mu.Unlock()
	if p.closing {
		return 0, io.ErrClosedPipe
	}
	s := p.stream
	n := 0
	for s != nil && s == p.stream && n < len(b) {
		if len(s.echo) == maxEchoFrames {
			p.ready.Wait()
			if p.closing {
				return n, io.ErrClosedPipe
			}
			continue
		}
		take := min(len(b)-n, frameBytes-len(s.partial))
		s.partial = append(s.partial, b[n:n+take]...)
		n += take
		if len(s.partial) == frameBytes {
			s.echo = append(s.echo, echoFrame{due: time.Now().Add(echoDelay), pcm: s.partial})
			s.partial = nil
		}
	}
	// With routing off, the modem consumes uplink without returning it.
	return len(b), nil
}

// Close releases the port and wakes blocked readers and writers.
func (p *audioPort) Close() error {
	d := p.device
	d.mu.Lock()
	if !p.closing {
		p.closing = true
		p.clock.Stop()
		p.stream = nil
		close(p.stop)
		p.ready.Broadcast()
	}
	d.mu.Unlock()
	<-p.done
	d.mu.Lock()
	if d.audio == p {
		d.audio = nil
	}
	d.mu.Unlock()
	return nil
}
