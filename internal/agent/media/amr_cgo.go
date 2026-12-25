//go:build cgo

package media

/*
#cgo pkg-config: opencore-amrnb opencore-amrwb vo-amrwbenc
#include <opencore-amrnb/interf_enc.h>
#include <opencore-amrnb/interf_dec.h>
#include <opencore-amrwb/dec_if.h>
#include <vo-amrwbenc/enc_if.h>
*/
import "C"

import (
	"errors"
	"fmt"
	"sync"
	"unsafe"
)

type amr struct {
	wideband bool
	mode     int

	encMu, decMu sync.Mutex
	enc, dec     unsafe.Pointer
	faint        int // frames decoded in a row that were too weak to play; decMu guards it
}

// NewAMR opens an AMR-NB or AMR-WB encoder and decoder pair, encoding at
// the given frame type.
func NewAMR(wideband bool, mode int) (Codec, error) {
	if mode < 0 || mode > maxMode(wideband) {
		return nil, fmt.Errorf("AMR 模式 %d 不存在", mode)
	}
	c := &amr{wideband: wideband, mode: mode}
	if wideband {
		c.enc, c.dec = C.E_IF_init(), C.D_IF_init()
	} else {
		c.enc, c.dec = C.Encoder_Interface_init(0), C.Decoder_Interface_init()
	}
	if c.enc == nil || c.dec == nil {
		c.Close()
		return nil, errors.New("AMR 编解码初始化失败")
	}
	if wideband && !hush(c.dec) {
		c.Close()
		return nil, errors.New("AMR 编解码初始化失败")
	}
	return c, nil
}

// hush has a new AMR-WB decoder play eight frames of silence. It makes
// comfort noise from the last eight, and what it holds in their place when new
// is loud: a far end that goes quiet within its first frames comes with a burst
// of noise, and one that is quiet from the start with noise at half of full
// scale. The AMR-NB decoder starts out quiet.
func hush(dec unsafe.Pointer) bool {
	enc := C.E_IF_init()
	if enc == nil {
		return false
	}
	defer C.E_IF_exit(enc)
	var silence, out [320]C.short
	var frame [64]C.uchar
	for range 8 {
		if C.E_IF_encode(enc, 2, &silence[0], &frame[0], 0) <= 0 {
			return false
		}
		C.D_IF_decode(dec, &frame[0], &out[0], 0)
	}
	return true
}

func (c *amr) Rate() int {
	if c.wideband {
		return 16000
	}
	return 8000
}

func (c *amr) SetMode(mode int) {
	if mode < 0 || mode > maxMode(c.wideband) {
		return
	}
	c.encMu.Lock()
	c.mode = mode
	c.encMu.Unlock()
}

func (c *amr) Encode(pcm []int16) ([]byte, error) {
	if len(pcm) != Samples(c.wideband) {
		return nil, fmt.Errorf("一帧要 %d 个样本，给了 %d 个", Samples(c.wideband), len(pcm))
	}
	var out [64]C.uchar
	c.encMu.Lock()
	defer c.encMu.Unlock()
	if c.enc == nil {
		return nil, errors.New("AMR 编码器已关闭")
	}
	in := (*C.short)(unsafe.Pointer(&pcm[0]))
	var n C.int
	if c.wideband {
		n = C.E_IF_encode(c.enc, C.int(c.mode), in, &out[0], 0)
	} else {
		n = C.Encoder_Interface_Encode(c.enc, C.enum_Mode(c.mode), in, &out[0], 0)
	}
	if n <= 0 {
		return nil, errors.New("AMR 编码失败")
	}
	return C.GoBytes(unsafe.Pointer(&out[0]), n), nil
}

func (c *amr) Decode(frame []byte) ([]int16, error) {
	if len(frame) == 0 {
		frame = noData
	}
	ft := frameType(frame)
	bits := FrameBits(c.wideband, ft)
	if bits < 0 || len(frame) < 1+(bits+7)/8 {
		return nil, fmt.Errorf("AMR 帧格式不对（类型 %d，%d 字节）", ft, len(frame))
	}
	// The decoders read up to a full-rate frame; give them room.
	var in [64]C.uchar
	for i, b := range frame[:min(len(frame), len(in))] {
		in[i] = C.uchar(b)
	}
	out := make([]int16, Samples(c.wideband))
	c.decMu.Lock()
	defer c.decMu.Unlock()
	if c.dec == nil {
		return nil, errors.New("AMR 解码器已关闭")
	}
	if c.wideband {
		C.D_IF_decode(c.dec, &in[0], (*C.short)(unsafe.Pointer(&out[0])), 0)
	} else {
		C.Decoder_Interface_Decode(c.dec, &in[0], (*C.short)(unsafe.Pointer(&out[0])), 0)
	}
	if c.faint++; !faint(out, c.wideband, c.faint > faintFrames) {
		c.faint = 0
	}
	if c.faint >= faintFrames {
		clear(out)
	}
	return out, nil
}

// faintFrames in a row make a decoder silent.
const faintFrames = 3

// faint says whether a decoded frame is no more than the last bit going on and
// off. The decoders give 14 bits (AMR-WB) or 13 (AMR), cut off and not
// rounded, so comfort noise too weak for them still comes out: as a faint buzz
// at -84 dB all through the far end's pauses. Once silenced, sound has to be
// clearly stronger to be heard again, or noise around the limit would flutter.
func faint(voice []int16, wideband, silenced bool) bool {
	top := int16(8)
	if wideband {
		top = 4
	}
	if silenced {
		top *= 3
	}
	for _, v := range voice {
		if v > top || v < -top {
			return false
		}
	}
	return true
}

func (c *amr) Close() {
	c.encMu.Lock()
	if c.enc != nil {
		if c.wideband {
			C.E_IF_exit(c.enc)
		} else {
			C.Encoder_Interface_exit(c.enc)
		}
		c.enc = nil
	}
	c.encMu.Unlock()
	c.decMu.Lock()
	if c.dec != nil {
		if c.wideband {
			C.D_IF_exit(c.dec)
		} else {
			C.Decoder_Interface_exit(c.dec)
		}
		c.dec = nil
	}
	c.decMu.Unlock()
}
