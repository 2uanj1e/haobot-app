// Package media carries call audio for the host IMS line: AMR-NB, AMR-WB and,
// in builds that have it, EVS through cgo, their payloads (RFC 4867, TS 26.445),
// RTP with a jitter buffer, RFC 4733 key presses. Its PCM is 16 kHz, or 48 kHz
// for the super-wideband of EVS.
package media

import "errors"

// Codec encodes and decodes 20 ms frames. Frames are in the RFC 4867
// storage format: a header byte FT<<3|Q<<2, then the speech bits, padded to
// a whole byte. EVS has its own header byte and modes, see EVS. Encode and
// Decode may run at the same time on different goroutines, but neither on two
// at once.
type Codec interface {
	// Encode takes one frame of samples at Rate.
	Encode(pcm []int16) ([]byte, error)
	// Decode returns one frame of samples; nil means the frame was lost and
	// the decoder conceals it.
	Decode(frame []byte) ([]int16, error)
	// SetMode changes the encoder's bit rate (FT 0–7 for NB, 0–8 for WB).
	SetMode(mode int)
	// Rate is 8000 for NB, 16000 for WB, and for EVS what it was opened with.
	Rate() int
	Close()
}

// ErrNoCodec means this build has no AMR codec.
var ErrNoCodec = errors.New("这个版本没有编进 AMR 编解码（需要 cgo）")

// Frame type numbers with special meaning.
const (
	FTNoData = 15
	ftSIDNB  = 8
	ftSIDWB  = 9
)

var (
	bitsNB = [...]int{95, 103, 118, 134, 148, 159, 204, 244, 39}
	bitsWB = [...]int{132, 177, 253, 285, 317, 365, 397, 461, 477, 40}
)

// FrameBits returns the speech bits of a frame type: 0 for no data, -1 for
// a type that does not exist.
func FrameBits(wideband bool, ft int) int {
	if ft == FTNoData {
		return 0
	}
	table := bitsNB[:]
	if wideband {
		table = bitsWB[:]
	}
	if ft < 0 || ft >= len(table) {
		return -1
	}
	return table[ft]
}

// The codecs as Counts has them.
const (
	inAMR = iota
	inWB
	inEVS
	inIO // AMR-WB inside EVS
	codecs
)

var codecNames = [codecs]string{"AMR", "AMR-WB", "EVS", "EVS 里的 AMR-WB"}

// kbits names the bit rates of the speech frame types.
var kbits = [codecs][12]string{
	inAMR: {"4.75", "5.15", "5.90", "6.70", "7.40", "7.95", "10.2", "12.2"},
	inWB:  {"6.60", "8.85", "12.65", "14.25", "15.85", "18.25", "19.85", "23.05", "23.85"},
	inEVS: {"2.8", "7.2", "8", "9.6", "13.2", "16.4", "24.4", "32", "48", "64", "96", "128"},
	inIO:  {"6.60", "8.85", "12.65", "14.25", "15.85", "18.25", "19.85", "23.05", "23.85"},
}

// Samples returns the samples in one 20 ms frame.
func Samples(wideband bool) int {
	if wideband {
		return 320
	}
	return 160
}

// maxMode is the highest speech frame type.
func maxMode(wideband bool) int {
	if wideband {
		return 8
	}
	return 7
}

// frameType is a storage frame's.
func frameType(frame []byte) int { return int(frame[0]>>3) & 0x0F }

// noData is the storage frame the decoders conceal a lost frame from.
var noData = []byte{FTNoData<<3 | 1<<2}
