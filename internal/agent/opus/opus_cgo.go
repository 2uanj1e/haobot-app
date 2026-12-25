//go:build cgo

package opus

/*
#cgo pkg-config: opus
#include <opus.h>

// cgo cannot call opus_encoder_ctl, which takes any arguments.
static int set_up(OpusEncoder *e, opus_int32 bitrate, opus_int32 complexity) {
	int err = opus_encoder_ctl(e, OPUS_SET_BITRATE(bitrate));
	if (err == OPUS_OK) err = opus_encoder_ctl(e, OPUS_SET_COMPLEXITY(complexity));
	return err;
}
*/
import "C"

import (
	"errors"
	"fmt"
	"unsafe"

	"github.com/f0rmatting/haobot/internal/agent/pcm"
)

// Available says whether this build has the codec.
const Available = true

func failure(code C.int) error { return errors.New("Opus：" + C.GoString(C.opus_strerror(code))) }

// Encoder packs one stream. It is for one goroutine at a time, as is Decoder.
type Encoder struct {
	rate int
	c    *C.OpusEncoder
	out  [maxPacket]C.uchar
}

// NewEncoder opens an encoder for PCM of 8, 16 or 48 kHz. It holds back 2.5 ms.
func NewEncoder(rate int) (*Encoder, error) {
	var code C.int
	// Of libopus's kinds this is the one without its speech codec: that would
	// not be used at this bit rate, and it costs 4 ms.
	c := C.opus_encoder_create(C.opus_int32(rate), 1, C.OPUS_APPLICATION_RESTRICTED_LOWDELAY, &code)
	if code != C.OPUS_OK {
		return nil, failure(code)
	}
	if code = C.set_up(c, bitrate, complexity); code != C.OPUS_OK {
		C.opus_encoder_destroy(c)
		return nil, failure(code)
	}
	return &Encoder{rate: rate, c: c}, nil
}

// Rate is that of the PCM it takes.
func (e *Encoder) Rate() int { return e.rate }

// Encode packs a 20 ms frame of 16-bit little-endian mono PCM.
func (e *Encoder) Encode(frame []byte) ([]byte, error) {
	if e.c == nil || len(frame) != pcm.FrameBytes(e.rate) {
		return nil, fmt.Errorf("Opus：%d 字节不是 %d Hz 的一帧", len(frame), e.rate)
	}
	voice := pcm.Decode(frame)
	n := C.opus_encode(e.c, (*C.opus_int16)(&voice[0]), C.int(len(voice)), &e.out[0], maxPacket)
	if n < 0 {
		return nil, failure(C.int(n))
	}
	return C.GoBytes(unsafe.Pointer(&e.out[0]), C.int(n)), nil
}

func (e *Encoder) Close() {
	if e.c != nil {
		C.opus_encoder_destroy(e.c)
		e.c = nil
	}
}

// Decoder unpacks one stream, to 48 kHz whatever the encoder was given.
type Decoder struct {
	c   *C.OpusDecoder
	out [samples]int16
}

func NewDecoder() (*Decoder, error) {
	var code C.int
	c := C.opus_decoder_create(pcm.Full, 1, &code)
	if code != C.OPUS_OK {
		return nil, failure(code)
	}
	return &Decoder{c: c}, nil
}

// Decode unpacks one packet into a 20 ms frame of 16-bit little-endian mono
// PCM at 48 kHz. A packet of any other length is an error, and leaves the
// decoder as it was.
func (d *Decoder) Decode(packet []byte) ([]byte, error) {
	if d.c == nil || len(packet) == 0 || len(packet) > maxPacket {
		return nil, errPacket // libopus takes an empty one for a lost one
	}
	p, size := (*C.uchar)(&packet[0]), C.opus_int32(len(packet))
	if C.opus_packet_get_nb_samples(p, size, pcm.Full) != samples {
		return nil, errPacket
	}
	n := C.opus_decode(d.c, p, size, (*C.opus_int16)(&d.out[0]), samples, 0)
	if n < 0 {
		return nil, failure(n)
	}
	if n != samples {
		return nil, errPacket
	}
	return pcm.Encode(d.out[:]), nil
}

func (d *Decoder) Close() {
	if d.c != nil {
		C.opus_decoder_destroy(d.c)
		d.c = nil
	}
}
