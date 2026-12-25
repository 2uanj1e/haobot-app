package service

import (
	"io"
	"net"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

// Each test delivers downlink by reading exactly as many bytes as have arrived.
type countingAudioPort struct {
	writes atomic.Int32
	closes int
}

func (p *countingAudioPort) Read(b []byte) (int, error) { return len(b), nil }
func (p *countingAudioPort) Write(b []byte) (int, error) {
	p.writes.Add(1)
	return len(b), nil
}
func (p *countingAudioPort) Close() error { p.closes++; return nil }

func readDownlink(t *testing.T, p *pacedPort, size int) {
	t.Helper()
	if n, err := p.Read(make([]byte, size)); n != size || err != nil {
		t.Fatalf("downlink read = %d, %v, want %d, nil", n, err, size)
	}
}

func startTestUplink(t *testing.T, p *pacedPort) {
	t.Helper()
	done := make(chan struct{})
	go func() {
		defer close(done)
		ticker := time.NewTicker(frameTime)
		defer ticker.Stop()
		frame := make([]byte, audioFrame)
		for {
			select {
			case <-t.Context().Done():
				return
			case <-ticker.C:
				if _, err := p.Write(frame); err != nil {
					return
				}
			}
		}
	}()
	t.Cleanup(func() {
		p.Close()
		<-done
	})
}

// startDownlink sends the caller's PCM until the fake modem's audio port closes.
func startDownlink(t *testing.T, peer net.Conn, frame []byte) {
	t.Helper()
	done := make(chan struct{})
	go func() {
		defer close(done)
		ticker := time.NewTicker(frameTime)
		defer ticker.Stop()
		for range ticker.C {
			if _, err := peer.Write(frame); err != nil {
				return
			}
		}
	}()
	t.Cleanup(func() {
		peer.Close()
		<-done
	})
}

func TestUplinkFollowsDownlink(t *testing.T) {
	for _, tc := range []struct {
		name        string
		size, reads int
	}{{"whole_frames", 320, 50}, {"half_frames", 160, 100}} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				raw := &countingAudioPort{}
				port := newPacedPort(raw, audioFrame)
				startTestUplink(t, port)
				time.Sleep(200 * time.Millisecond)
				for range tc.reads {
					readDownlink(t, port, tc.size)
					time.Sleep(frameTime)
				}
				time.Sleep(5 * time.Second)
				synctest.Wait()
				if got := raw.writes.Load(); got != 50 {
					t.Fatalf("uplink after %d reads of %d bytes = %d frames, want 50", tc.reads, tc.size, got)
				}
			})
		})
	}
}

func TestUplinkIgnoresLeftoverDownlink(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		raw := &countingAudioPort{}
		port := newPacedPort(raw, audioFrame)
		startTestUplink(t, port)
		for range 6 {
			readDownlink(t, port, audioFrame)
		}
		time.Sleep(900 * time.Millisecond)
		synctest.Wait()
		if got := raw.writes.Load(); got != 0 {
			t.Fatalf("uplink after leftover downlink = %d frames at 900 ms, want 0", got)
		}
	})
}

func TestUplinkAllowanceIsCapped(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		raw := &countingAudioPort{}
		port := newPacedPort(raw, audioFrame)
		time.Sleep(200 * time.Millisecond)
		for range 50 {
			readDownlink(t, port, audioFrame)
			time.Sleep(frameTime)
		}
		startTestUplink(t, port)
		time.Sleep(5 * time.Second)
		synctest.Wait()
		if got := raw.writes.Load(); got != 2 {
			t.Fatalf("uplink from saved allowance = %d frames, want 2", got)
		}
	})
}

func TestUplinkWithoutDownlink(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		raw := &countingAudioPort{}
		port := newPacedPort(raw, audioFrame)
		startTestUplink(t, port)
		time.Sleep(900 * time.Millisecond)
		synctest.Wait()
		if got := raw.writes.Load(); got != 0 {
			t.Errorf("uplink without downlink at 900 ms = %d frames, want 0", got)
		}
		time.Sleep(100 * time.Millisecond)
		synctest.Wait()
		atOne := raw.writes.Load()
		if atOne == 0 {
			t.Error("waiting write did not go through at one second")
		}
		time.Sleep(time.Second)
		synctest.Wait()
		if got := raw.writes.Load() - atOne; got < 49 || got > 51 {
			t.Errorf("uplink between 1 and 2 s = %d frames, want 50 (±1)", got)
		}
		time.Sleep(10 * time.Millisecond)
		before := raw.writes.Load()
		readDownlink(t, port, audioFrame)
		time.Sleep(5 * time.Second)
		synctest.Wait()
		if got := raw.writes.Load() - before; got != 1 {
			t.Errorf("additional uplink after first downlink frame = %d frames, want 1", got)
		}
	})
}

func TestUplinkPartialDownlinkEndsFallback(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		raw := &countingAudioPort{}
		port := newPacedPort(raw, audioFrame)
		startTestUplink(t, port)
		time.Sleep(200 * time.Millisecond)
		readDownlink(t, port, 1)
		time.Sleep(time.Second)
		synctest.Wait()
		if got := raw.writes.Load(); got != 0 {
			t.Errorf("one downlink byte permitted %d writes, want 0", got)
		}
		readDownlink(t, port, audioFrame-1)
		synctest.Wait()
		if got := raw.writes.Load(); got != 1 {
			t.Errorf("completing the frame permitted %d writes, want 1", got)
		}
	})
}

func TestPacedPortClose(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		raw := &countingAudioPort{}
		port := newPacedPort(raw, audioFrame)
		type result struct {
			n   int
			err error
		}
		done := make(chan result, 1)
		go func() {
			n, err := port.Write(make([]byte, audioFrame))
			done <- result{n, err}
		}()
		synctest.Wait()
		if len(done) != 0 || raw.writes.Load() != 0 {
			t.Error("write did not wait for allowance or Close")
		}
		port.Close()
		select {
		case got := <-done:
			if got.n != 0 || got.err != io.ErrClosedPipe {
				t.Errorf("waiting write = %d, %v, want 0, io.ErrClosedPipe", got.n, got.err)
			}
		case <-time.After(100 * time.Millisecond):
			t.Error("Close did not release the waiting write")
		}
		port.Close()
		if raw.closes != 1 {
			t.Errorf("underlying close count = %d, want 1", raw.closes)
		}
	})
}

func TestCallUplinkFollowsDownlink(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		peer, port := net.Pipe()
		dialAudioTestCall(t, Options{OpenAudio: func() (io.ReadWriteCloser, error) { return port, nil }})
		var frames atomic.Int32
		done := make(chan struct{})
		go func() {
			defer close(done)
			var frame [audioFrame]byte
			for {
				if _, err := io.ReadFull(peer, frame[:]); err != nil {
					return
				}
				frames.Add(1)
			}
		}()
		t.Cleanup(func() {
			peer.Close()
			<-done
		})
		var downlink [audioFrame]byte
		for range 100 {
			time.Sleep(frameTime)
			if _, err := peer.Write(downlink[:]); err != nil {
				t.Fatal(err)
			}
		}
		time.Sleep(2 * time.Second)
		synctest.Wait()
		if got := frames.Load(); got < 90 || got > 100 {
			t.Fatalf("dialed call sent %d uplink frames for 100 downlink frames, want 90 to 100", got)
		}
	})
}
