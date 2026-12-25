package media

import (
	"cmp"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"
)

// EVS is what a call's EVS payload is like (TS 26.445 annex A), narrowed to
// what we do; the zero value is that of another codec. An EVS call has
// AMR-WB's clock, key presses and frame length, so its Format is Wideband.
//
// A stored EVS frame is its ToC byte, without the bit that says more follow,
// and the speech bits. A mode is a ToC byte's too, without the quality bit:
// 0 to 11 for EVS Primary, evsIO and more for AMR-WB inside EVS.
type EVS struct {
	From, To   int    // the bit rates allowed, in bit/s
	Band       string // "wb" or "swb"
	HeaderFull bool   // hf-only=1: no payload goes without its ToC byte
	Requests   bool   // cmr=1: every packet has a mode request, if only an empty one
	InIO       bool   // evs-mode-switch=1: AMR-WB inside EVS from the start
	Repeat     string // the parameters an answer gives back as offered, as in ";cmr=0;dtx=0"
	// Unmet means the far end asked for something we do not do, such as other
	// rates or bands one way than the other or more than one channel. An
	// offer has other codecs to take instead. In an answer it is EVS or a
	// silent call, and an EVS decoder takes every rate and band.
	Unmet bool
}

func (e EVS) on() bool { return e.To != 0 }

// The rates we do: from the first that super-wideband has to the best that
// the profiles for phones have (GSMA IR.92 2.4.3.3).
const evsLeast, evsMost = 9600, 24400

const (
	evsIO    = 0x20
	evsGood  = 0x10 // the quality bit of an AMR-WB IO frame
	evsStart = 4    // 13.2 kbit/s
	evsTop   = 6    // 24.4 kbit/s
	evsSID   = 12
	evsNoCMR = 0xFF
	// evsPlain goes with a mode for an encoder, or one that the far end asks
	// for: no more than wideband.
	evsPlain = 0x40
)

// evsBits are the speech bits of the EVS Primary frame types.
var evsBits = [...]int{56, 144, 160, 192, 264, 328, 488, 640, 960, 1280, 1920, 2560, 48}

// evsCompactIO are the bits of a Compact payload by AMR-WB mode, with its
// three bits of mode request, whose values stand for the modes in evsAsksIO.
var (
	evsCompactIO = [...]int{136, 184, 256, 288, 320, 368, 400, 464, 480}
	evsAsksIO    = [...]int{0, 1, 2, 4, 5, 7, 8, -1}
)

// ErrNoEVS means this build has no EVS codec.
var ErrNoEVS = errors.New("这个版本没有编进 EVS 编解码")

// NewEVS opens an EVS encoder and decoder pair for PCM at rate, encoding in the
// given mode: super-wideband at 48 kHz, unless the mode comes with evsPlain, and
// wideband at 16 kHz. Tests replace it.
var NewEVS = openEVS

// evsSlow is what encoding and decoding a frame may take on average: a tenth of
// a processor for a call, and for super-wideband, which takes half as much
// again, 15 %.
func evsSlow(rate int) time.Duration {
	if rate > Rate {
		return 3 * time.Millisecond
	}
	return 2 * time.Millisecond
}

// EVSReady tries the EVS codec out at a rate. It returns how long one frame
// takes, and an error when calls had better do without.
func EVSReady(rate int) (time.Duration, error) {
	const frames = 50
	n, began := 0, time.Now()
	for mode := 0; mode <= evsTop; mode++ {
		if !(Format{Wideband: true, EVS: EVS{From: evsLeast, To: evsMost}}).allows(mode) {
			continue
		}
		c, err := NewEVS(mode, rate)
		if err != nil {
			return 0, err
		}
		in, out := 0.0, 0.0
		for i := range frames {
			voice := make([]int16, rate/50)
			for j := range voice {
				at := 2 * math.Pi * float64(i*len(voice)+j) / float64(rate)
				// Above 8 kHz too, as super-wideband takes the most time.
				voice[j] = int16(8000*math.Sin(440*at) + 2000*math.Sin(min(float64(rate)/4, 11000)*at))
			}
			frame, err := c.Encode(voice)
			var heard []int16
			if err == nil {
				heard, err = c.Decode(frame)
			}
			if err == nil && len(heard) != len(voice) {
				err = errEVS
			}
			if err != nil {
				c.Close()
				return 0, err
			}
			if n++; i >= frames/2 {
				for j := range voice {
					in += float64(voice[j]) * float64(voice[j])
					out += float64(heard[j]) * float64(heard[j])
				}
			}
		}
		c.Close()
		if out < in/2 || out > in*2 {
			return 0, fmt.Errorf("EVS %s 试编一段声音，解出来不对", kbits[inEVS][mode])
		}
	}
	each := time.Since(began) / time.Duration(n)
	if each > evsSlow(rate) {
		return each, fmt.Errorf("EVS 编解码太慢，一帧要 %v", each.Round(10*time.Microsecond))
	}
	return each, nil
}

// parseEVS reads the parameters of an EVS payload and narrows them to what we
// do. When they ask for something else, e is as near as we come, and Unmet.
func parseEVS(channels, fmtp string) (e EVS, modeSet string) {
	e = EVS{From: evsLeast, To: evsMost, Band: "swb"}
	said := map[string]string{"ch": cmp.Or(channels, "1")}
	for p := range strings.SplitSeq(fmtp, ";") {
		k, v, _ := strings.Cut(strings.TrimSpace(p), "=")
		k, v = strings.ToLower(strings.TrimSpace(k)), strings.ToLower(strings.ReplaceAll(v, " ", ""))
		said[k] = v
		switch k {
		case "mode-set":
			modeSet = v
		case "evs-mode-switch", "hf-only", "cmr", "dtx", "ch-aw-recv":
			n, err := strconv.Atoi(v)
			if err != nil || k == "evs-mode-switch" && n != 0 && n != 1 {
				e.Unmet = true
				continue
			}
			e.InIO = e.InIO || k == "evs-mode-switch" && n == 1
			e.HeaderFull = e.HeaderFull || k == "hf-only" && n == 1
			e.Requests = e.Requests || k == "cmr" && n == 1
			e.Repeat += ";" + k + "=" + v
		}
	}
	// Each may also be given one way at a time, which is all right as long as
	// it is the same (A.3.1).
	for _, k := range []string{"br", "bw", "ch"} {
		for _, way := range []string{"-send", "-recv"} {
			if v, ok := said[k+way]; ok && v != said[k] {
				e.Unmet = true
			}
		}
	}
	if said["ch"] != "1" {
		e.Unmet = true
	}
	if br := cmp.Or(said["br-recv"], said["br"]); br != "" { // what it receives is what we send
		if from, to, ok := evsRates(br); ok {
			e.From, e.To = from, to
		} else {
			e.Unmet = true
		}
	}
	switch said["bw"] {
	case "", "swb", "nb-swb", "nb-fb":
	case "wb", "nb-wb":
		e.Band = "wb"
	default:
		e.Unmet = true
	}
	return e, modeSet
}

// evsRates reads a bit rate or a range of them, as in "9.6-24.4", and narrows
// it to ours. ok is false when nothing is left.
func evsRates(br string) (from, to int, ok bool) {
	low, high, ranged := strings.Cut(br, "-")
	if !ranged {
		high = low
	}
	least, err1 := strconv.ParseFloat(low, 64)
	most, err2 := strconv.ParseFloat(high, 64)
	if errors.Join(err1, err2) != nil || !(least > 0 && least < 1000 && most > 0 && most < 1000) {
		return 0, 0, false
	}
	e := EVS{From: max(evsLeast, int(math.Round(least*1000))), To: min(evsMost, int(math.Round(most*1000)))}
	for mode := range evsTop + 1 {
		ok = ok || (Format{Wideband: true, EVS: e}).allows(mode)
	}
	return e.From, e.To, ok
}

// fmtp writes the parameters, but for those every codec here has.
func (e EVS) fmtp() string {
	kbit := func(rate int) string { return strconv.FormatFloat(float64(rate)/1000, 'f', -1, 64) }
	br := kbit(e.From)
	if e.To != e.From {
		br += "-" + kbit(e.To)
	}
	return "br=" + br + ";bw=" + e.Band + e.Repeat
}

// evsProtected says whether a payload this long is a Compact one, whatever is
// in it (TS 26.445 table A.1).
func evsProtected(bytes int) bool {
	_, _, ok := evsCompact(bytes)
	return ok || bytes*8 == evsBits[0]
}

// evsCompact is the mode of a Compact payload, and whether it is AMR-WB. That
// of 56 bits needs a look inside.
func evsCompact(bytes int) (mode int, io, ok bool) {
	for ft, bits := range evsBits {
		if bits == bytes*8 && ft > 0 {
			return ft, false, true
		}
	}
	for m, bits := range evsCompactIO {
		if bits == bytes*8 {
			return evsIO + m, true, true
		}
	}
	return 0, false, false
}

// pack makes the payload of one speech frame.
func (e EVS) pack(frame []byte) []byte {
	toc, data := frame[0], frame[1:]
	io := toc&evsIO != 0
	if !e.HeaderFull && !e.Requests {
		if !io {
			return data
		}
		// The first speech bit goes last.
		bits := FrameBits(true, int(toc&0x0F))
		var w bitWriter
		w.write(7, 3) // no request
		r := bitReader{b: data}
		first, _ := r.read(1)
		for range bits - 1 {
			b, _ := r.read(1)
			w.write(b, 1)
		}
		w.write(first, 1)
		return w.b
	}
	var out []byte
	if e.Requests || io { // AMR-WB always has one (A.2.2.1.1)
		out = append(out, evsNoCMR)
	}
	out = append(append(out, toc), data...)
	for !e.HeaderFull && evsProtected(len(out)) {
		out = append(out, 0)
	}
	return out
}

var errEVS = errors.New("EVS 负载的格式不对")

// unpackEVS reads a payload into frames. cmr is the mode the far end asks for,
// or -1.
func unpackEVS(p []byte, headerFull bool) (cmr int, frames [][]byte, err error) {
	if len(p) == 0 {
		return -1, nil, errEVS
	}
	if !headerFull {
		mode, io, ok := evsCompact(len(p))
		if len(p)*8 == evsBits[0] && p[0]&0x80 == 0 { // or else a header and AMR-WB's description of silence
			mode, ok = 0, true
		}
		switch {
		case ok && io:
			r := bitReader{b: p}
			ask, _ := r.read(3)
			if cmr = evsAsksIO[ask]; cmr >= 0 {
				cmr += evsIO
			}
			bits := FrameBits(true, mode-evsIO)
			var rest, w bitWriter
			for range bits - 1 {
				b, _ := r.read(1)
				rest.write(b, 1)
			}
			first, _ := r.read(1)
			w.write(uint(mode|evsGood), 8)
			w.write(first, 1)
			w.copyBits(rest.b, bits-1)
			return cmr, [][]byte{w.b}, nil
		case ok:
			return -1, [][]byte{append([]byte{byte(mode)}, p...)}, nil
		}
	}
	cmr = -1
	if p[0]&0x80 != 0 {
		cmr, p = evsAsks(p[0]), p[1:]
	}
	var tocs []byte
	for more := true; more; {
		if len(p) == 0 || p[0]&0x80 != 0 || len(tocs) > 32 {
			return -1, nil, errEVS
		}
		more = p[0]&0x40 != 0
		tocs, p = append(tocs, p[0]&^0x40), p[1:]
	}
	for _, toc := range tocs {
		bits := evsFrameBits(toc)
		n := (bits + 7) / 8
		if bits < 0 || n > len(p) {
			return -1, nil, errEVS
		}
		frames = append(frames, append([]byte{toc}, p[:n]...))
		p = p[n:]
	}
	return cmr, frames, nil
}

// evsAsks is the mode that a mode request byte asks for, or -1 (table A.3): with
// evsPlain when the band it names is not above wideband.
func evsAsks(b byte) int {
	mode := int(b & 0x0F)
	switch b >> 4 & 7 {
	case 1:
		if mode < len(evsCompactIO) {
			return evsIO + mode
		}
	case 0, 2:
		if mode < evsSID {
			return mode | evsPlain
		}
	case 3, 4:
		if mode < evsSID {
			return mode
		}
	case 5, 6: // with a copy of earlier frames, which only 13.2 kbit/s has
		return evsStart
	}
	return -1
}

// evsTooMuch says whether a frame has a rate above the best we agree to. Such
// a frame must never get to the decoder: from 48 kbit/s on it works in longer
// frames, and AMR-WB's first description of silence, when it comes next, then
// makes it write past the end of a buffer.
func evsTooMuch(frame []byte) bool {
	ft := frame[0] & 0x0F
	return frame[0]&evsIO == 0 && ft > evsTop && ft < evsSID
}

// evsFrameBits are the speech bits of a frame with this ToC byte: 0 for one
// that is lost or not sent, -1 for a type that does not exist.
func evsFrameBits(toc byte) int {
	ft := int(toc & 0x0F)
	switch {
	case ft >= 14:
		return 0
	case toc&evsIO != 0:
		return FrameBits(true, ft)
	case ft < len(evsBits):
		return evsBits[ft]
	}
	return -1
}
