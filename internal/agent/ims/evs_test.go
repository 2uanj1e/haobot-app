package ims

import (
	"errors"
	"log/slog"
	"net"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/emiago/sipgo/sip"

	"github.com/f0rmatting/haobot/internal/agent/media"
	"github.com/f0rmatting/haobot/internal/agent/pcm"
	"github.com/f0rmatting/haobot/internal/agent/simims"
)

// roughEVS stands in for the codec in a build without it: frames of the right
// size with as many samples as they have bytes, of eight bits.
type roughEVS struct {
	mode atomic.Int32
	rate int
}

var roughBytes = map[int32]int{3: 24, 4: 33, 5: 41, 6: 61}

func (c *roughEVS) Encode(pcm []int16) ([]byte, error) {
	mode := c.mode.Load()
	n := roughBytes[mode]
	if mode >= 0x20 { // AMR-WB inside EVS; the last byte does not get through whole
		n = (media.FrameBits(true, int(mode-0x20)) + 7) / 8
		mode |= 0x10
	}
	f := make([]byte, 1+n)
	f[0] = byte(mode)
	for i := range n {
		part := pcm[i*len(pcm)/n : (i+1)*len(pcm)/n]
		sum := 0
		for _, v := range part {
			sum += int(v)
		}
		f[1+i] = byte(sum / len(part) >> 8)
	}
	return f, nil
}

func (c *roughEVS) Decode(f []byte) ([]int16, error) {
	pcm := make([]int16, c.rate/50)
	for i := range pcm {
		if len(f) > 1 {
			pcm[i] = int16(int8(f[1+i*(len(f)-1)/len(pcm)])) << 8
		}
	}
	return pcm, nil
}
func (c *roughEVS) SetMode(m int) { c.mode.Store(int32(m &^ 0x40)) }
func (c *roughEVS) Rate() int     { return c.rate }
func (c *roughEVS) Close()        {}
func (c *roughEVS) Band() int     { return 2 }

// needEVS gives a build without EVS the stand-in.
func needEVS(t *testing.T) {
	_, err := media.EVSReady(pcm.Full)
	if err == nil {
		return
	}
	if !errors.Is(err, media.ErrNoEVS) {
		t.Fatal(err)
	}
	real := media.NewEVS
	media.NewEVS = func(mode, rate int) (media.Codec, error) { c := &roughEVS{rate: rate}; c.SetMode(mode); return c, nil }
	t.Cleanup(func() { media.NewEVS = real })
}

// With EVS switched on, a call uses it when the other phone has it, and not
// when only the network offers it; switched off, never. Both ends hear each
// other, a session refresh changes nothing, and keys get through.
func TestEVSCalls(t *testing.T) {
	needEVS(t)
	const evs, wb = "发出的码率 EVS 13.2×30、EVS 16.4×30、EVS 24.4×", "发出的码率 AMR-WB 12.65×30、"
	const inside = "发出的码率 EVS 里的 AMR-WB 12.65×30、EVS 里的 AMR-WB 14.25×30、"
	for _, c := range []struct {
		name string
		on   bool
		core simims.EVSUse
		cfg  simims.Config
		dial bool
		want string
	}{
		{"in, from a phone with it", true, simims.EVSByPhone, simims.Config{}, false, evs},
		{"in, offered by the network", true, simims.EVSByNetwork, simims.Config{}, false, wb},
		{"in, from a phone without it", true, simims.NoEVS, simims.Config{}, false, wb},
		{"in, switched off", false, simims.EVSByPhone, simims.Config{}, false, wb},
		{"in, with video and SDP in the ACK", true, simims.EVSByPhone, simims.Config{VideoCall: true, ACKOffer: true}, false, evs},
		{"out, to a phone with it", true, simims.EVSByPhone, simims.Config{}, true, evs},
		{"out, to a phone without it", true, simims.NoEVS, simims.Config{}, true, wb},
		{"out, switched off", false, simims.EVSByPhone, simims.Config{}, true, wb},
		{"out, to a phone without it through a gateway", true, simims.EVSByGateway, simims.Config{}, true, inside},
	} {
		t.Run(c.name, func(t *testing.T) {
			var logs lockedBuffer
			var tr traces
			c.cfg.AutoAnswer = 100 * time.Millisecond
			e := setup(t, options{core: c.cfg, config: func(cfg *Config) {
				cfg.EVS = c.on
				cfg.Log = slog.New(slog.NewTextHandler(&logs, nil))
				cfg.Trace = tr.add
			}})
			e.core.SetEVS(c.core)
			waitFor(t, 3*time.Second, "registration", func() bool { return e.ua.State().Registered })
			if c.dial {
				dialActive(t, e)
			} else if rang := incomingAnswered(t, e); rang.SuperWideband != (c.want == evs) {
				t.Errorf("it rang as %+v", rang)
			}
			audio(t, e)
			a, err := e.ua.Audio()
			if err != nil {
				t.Fatal(err)
			}
			frame := make([]byte, media.FrameBytes)
			for deadline := time.Now().Add(2 * time.Second); tone(frame, 440) < 0.5; {
				if _, err := readAll(a, frame); err != nil || time.Now().After(deadline) {
					t.Fatalf("no 440 Hz heard, %v", err)
				}
			}
			if !c.dial && !c.cfg.VideoCall {
				if res, err := e.core.Reoffer(testNumber, sip.UPDATE, ""); err != nil || res.StatusCode != 200 {
					t.Fatalf("refresh: %v, %v", res, err)
				}
			}
			for range 100 {
				if _, err := a.Write(make([]byte, media.FrameBytes)); err != nil {
					t.Fatal(err)
				}
			}
			if err := e.ua.SendDTMF(ctxT(t), "5#"); err != nil {
				t.Fatal(err)
			}
			waitFor(t, 2*time.Second, "the keys", func() bool { return string(e.core.DTMF(testNumber)) == "5#" })
			if err := e.ua.Hangup(ctxT(t)); err != nil {
				t.Fatal(err)
			}
			noCalls(t, e)
			waitFor(t, time.Second, "the count", func() bool { return strings.Contains(logs.String(), "msg=通话结束") })
			if s := logs.String(); !strings.Contains(s, c.want) || !strings.Contains(s, "丢掉 0 包") {
				t.Fatalf("want %q, log:\n%s", c.want, s)
			}
			for _, l := range tr.all() {
				if strings.HasPrefix(l, "→ INVITE") || strings.HasPrefix(l, "→ 183") {
					t.Log(l)
				}
			}
		})
	}
}

// A ringback in super-wideband says nothing about the voice after the answer.
func TestEVSRateFromTheAnswer(t *testing.T) {
	needEVS(t)
	listen := func() *net.UDPConn {
		conn, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
		if err != nil {
			t.Fatal(err)
		}
		return conn
	}
	far, conn := listen(), listen()
	defer far.Close()
	f := media.Format{Wideband: true, PT: 106, EVS: media.EVS{From: 9600, To: 24400, Band: "swb"}}
	stream, err := media.NewStream(conn, far.LocalAddr().(*net.UDPAddr).AddrPort(), f, pcm.Full)
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Close()
	back, err := media.NewStream(listen(), conn.LocalAddr().(*net.UDPAddr).AddrPort(), f, pcm.Full)
	if err != nil {
		t.Fatal(err)
	}
	c := newCall(1, false, Alerting, "")
	c.stream = stream
	u := &UA{calls: []*call{c}, log: slog.New(slog.DiscardHandler)}
	rate := func() int { return u.Calls()[0].Rate }
	waitFor(t, 3*time.Second, "the ringback", func() bool {
		back.Write(make([]byte, pcm.FrameBytes(pcm.Full)))
		return rate() == 32000
	})
	back.Close()
	time.Sleep(300 * time.Millisecond) // the last of it is played
	u.activate(c)
	if r := rate(); r != 0 || c.State != Active {
		t.Fatalf("answered at %d Hz, %v", r, c.State)
	}
}

// The other side of an EVS call becomes someone without EVS, as when it is
// passed on, and asks us for an offer: the call goes on in AMR-WB.
func TestEVSPassedOn(t *testing.T) {
	needEVS(t)
	for name, dial := range map[string]bool{"in": false, "out": true} {
		t.Run(name, func(t *testing.T) {
			e := setup(t, options{core: simims.Config{AutoAnswer: 100 * time.Millisecond}, config: func(cfg *Config) { cfg.EVS = true }})
			e.core.SetEVS(simims.EVSByPhone)
			waitFor(t, 3*time.Second, "registration", func() bool { return e.ua.State().Registered })
			if dial {
				dialActive(t, e)
			} else {
				incomingAnswered(t, e)
			}
			waitFor(t, 3*time.Second, "core active", func() bool { return e.core.CallState(testNumber) == "active" })
			audio(t, e)
			a, err := e.ua.Audio()
			if err != nil {
				t.Fatal(err)
			}
			format := func() media.Format {
				e.ua.mu.Lock()
				defer e.ua.mu.Unlock()
				return e.ua.calls[0].format
			}
			if f := format(); f.EVS.To == 0 {
				t.Fatalf("began with %+v", f)
			}
			if res, err := e.core.Reoffer(testNumber, sip.UPDATE, ""); err != nil || res.StatusCode != 200 {
				t.Fatalf("refresh: %v, %v", res, err)
			}
			e.core.SetEVS(simims.NoEVS)
			if res, err := e.core.Reoffer(testNumber, sip.INVITE, "ask"); err != nil || res.StatusCode != 200 {
				t.Fatalf("passed on: %v, %v", res, err)
			}
			waitFor(t, time.Second, "AMR-WB", func() bool { f := format(); return f.EVS.To == 0 && f.Wideband && f.PT == 104 })
			callIs(t, e, Active)
			for range 20 {
				if _, err := a.Write(make([]byte, media.FrameBytes)); err != nil {
					t.Fatal(err)
				}
			}
			if err := e.ua.SendDTMF(ctxT(t), "7"); err != nil {
				t.Fatal(err)
			}
			waitFor(t, 2*time.Second, "the key", func() bool { return string(e.core.DTMF(testNumber)) == "7" })
			if err := e.ua.Hangup(ctxT(t)); err != nil {
				t.Fatal(err)
			}
			noCalls(t, e)
		})
	}
}
