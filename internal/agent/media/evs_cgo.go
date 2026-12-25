//go:build evs && cgo

package media

/*
#cgo CFLAGS: -I${SRCDIR}/evsshim
#cgo LDFLAGS: -levsshim
#include "evsshim.h"
*/
import "C"

import (
	"errors"
	"fmt"
	"sync"
	"unsafe"

	"github.com/f0rmatting/haobot/internal/agent/pcm"
)

// evs is the 3GPP codec, from a shared library that evsshim/build.sh makes.
type evs struct {
	rate         int
	encMu, decMu sync.Mutex
	mode         int // without evsPlain; encMu guards it and what follows
	plain        bool
	enc          *C.evsshim_enc
	io           Codec // makes the AMR-WB frames, once the far end has asked for some
	down         *pcm.Resampler
	dec          *C.evsshim_dec
}

func (c *evs) openEnc() {
	c.enc = C.evsshim_enc_open(C.int(c.rate), C.int(evsBits[c.mode]*50), evsWide(c.plain))
}

func evsWide(plain bool) C.int {
	if plain {
		return 0
	}
	return 1
}

func openEVS(mode, rate int) (Codec, error) {
	want := mode &^ evsPlain
	first := want
	if want >= evsIO { // the AMR-WB encoder is SetMode's to open
		first = evsStart
	}
	if first < 1 || first >= evsSID {
		return nil, fmt.Errorf("EVS 模式 %d 不存在", mode)
	}
	c := &evs{rate: rate, mode: first, plain: mode&evsPlain != 0, dec: C.evsshim_dec_open(C.int(rate))}
	c.openEnc()
	if c.SetMode(mode); c.enc == nil || c.dec == nil || c.mode != want {
		c.Close()
		return nil, fmt.Errorf("EVS 编解码（模式 %d，%d Hz）初始化失败", mode, rate)
	}
	return c, nil
}

func (c *evs) Rate() int { return c.rate }

func (c *evs) SetMode(mode int) {
	c.encMu.Lock()
	defer c.encMu.Unlock()
	if c.enc == nil || mode < 0 {
		return
	}
	plain := mode&evsPlain != 0
	mode &^= evsPlain
	if mode >= evsIO {
		if c.io == nil {
			io, err := NewAMR(true, mode-evsIO)
			if err != nil {
				return
			}
			c.io, c.down = io, pcm.NewResampler(c.rate, io.Rate())
		}
		c.io.SetMode(mode - evsIO)
	} else if mode >= evsSID || C.evsshim_enc_rate(c.enc, C.int(evsBits[mode]*50), evsWide(plain)) != 0 {
		return
	}
	c.mode, c.plain = mode, plain
}

func (c *evs) Encode(voice []int16) ([]byte, error) {
	if len(voice) != c.rate/50 {
		return nil, fmt.Errorf("一帧要 %d 个样本，给了 %d 个", c.rate/50, len(voice))
	}
	c.encMu.Lock()
	defer c.encMu.Unlock()
	if c.enc == nil {
		return nil, errors.New("EVS 编码器已关闭")
	}
	if c.mode >= evsIO {
		frame, err := c.io.Encode(c.down.Samples(voice))
		if err != nil {
			return nil, err
		}
		frame[0] = byte(evsIO | evsGood | frameType(frame))
		return frame, nil
	}
	var out [C.EVSSHIM_MAX_BYTES]C.uchar
	bits := C.evsshim_enc_frame(c.enc, (*C.short)(unsafe.Pointer(&voice[0])), &out[0])
	if int(bits) != evsBits[c.mode] {
		// It is not to be used after an error.
		C.evsshim_enc_close(c.enc)
		c.openEnc()
		return nil, errors.New("EVS 编码失败")
	}
	return append([]byte{byte(c.mode)}, C.GoBytes(unsafe.Pointer(&out[0]), (bits+7)/8)...), nil
}

func (c *evs) Decode(frame []byte) ([]int16, error) {
	var in [C.EVSSHIM_MAX_BYTES]C.uchar
	bits, io := 0, -1
	if len(frame) > 1 {
		toc := frame[0]
		if bits = evsFrameBits(toc); bits < 0 || len(frame)-1 != (bits+7)/8 || evsTooMuch(frame) {
			return nil, errEVS
		}
		for i, b := range frame[1:] {
			in[i] = C.uchar(b)
		}
		if toc&evsIO != 0 {
			io = int(toc & 0x0F)
			if io == ftSIDWB {
				bits = 35 // and what the decoder reads after them
			}
			if toc&evsGood == 0 {
				bits, io = 0, -1 // damaged on its way
			}
		}
	}
	out := make([]int16, c.rate/50)
	c.decMu.Lock()
	defer c.decMu.Unlock()
	if c.dec == nil {
		return nil, errors.New("EVS 解码器已关闭")
	}
	if C.evsshim_dec_frame(c.dec, &in[0], C.int(bits), C.int(io), (*C.short)(unsafe.Pointer(&out[0]))) != 0 {
		C.evsshim_dec_close(c.dec)
		c.dec = C.evsshim_dec_open(C.int(c.rate))
		return nil, errors.New("EVS 解码失败")
	}
	return out, nil
}

// Band is that of the voice in the last frame decoded, as its encoder had it.
func (c *evs) Band() int {
	c.decMu.Lock()
	defer c.decMu.Unlock()
	if c.dec == nil {
		return -1
	}
	return int(C.evsshim_dec_band(c.dec))
}

func (c *evs) Close() {
	c.encMu.Lock()
	if c.enc != nil {
		C.evsshim_enc_close(c.enc)
		c.enc = nil
	}
	if c.io != nil {
		c.io.Close()
		c.io = nil
	}
	c.encMu.Unlock()
	c.decMu.Lock()
	if c.dec != nil {
		C.evsshim_dec_close(c.dec)
		c.dec = nil
	}
	c.decMu.Unlock()
}
