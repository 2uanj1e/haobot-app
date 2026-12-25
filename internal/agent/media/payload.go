package media

import (
	"errors"
	"fmt"
)

// bitWriter appends bits MSB first.
type bitWriter struct {
	b []byte
	n int // bits written
}

func (w *bitWriter) write(v uint, bits int) {
	for i := bits - 1; i >= 0; i-- {
		if w.n%8 == 0 {
			w.b = append(w.b, 0)
		}
		if v>>uint(i)&1 == 1 {
			w.b[len(w.b)-1] |= 0x80 >> uint(w.n%8)
		}
		w.n++
	}
}

// copyBits appends the first n bits of src.
func (w *bitWriter) copyBits(src []byte, n int) {
	for i := 0; i < n; i++ {
		w.write(uint(src[i/8]>>(7-uint(i%8))&1), 1)
	}
}

func (w *bitWriter) align() { w.n = (w.n + 7) / 8 * 8 }

type bitReader struct {
	b []byte
	n int
}

var errShort = errors.New("AMR 负载被截断")

func (r *bitReader) read(bits int) (uint, error) {
	if r.n+bits > len(r.b)*8 {
		return 0, errShort
	}
	var v uint
	for i := 0; i < bits; i++ {
		v = v<<1 | uint(r.b[r.n/8]>>(7-uint(r.n%8))&1)
		r.n++
	}
	return v, nil
}

func (r *bitReader) align() { r.n = (r.n + 7) / 8 * 8 }

// Pack builds an RFC 4867 payload from storage-format frames.
func Pack(frames [][]byte, wideband, octetAligned bool, cmr int) ([]byte, error) {
	if len(frames) == 0 {
		return nil, errors.New("没有要打包的 AMR 帧")
	}
	type toc struct {
		ft, q int
		data  []byte
		bits  int
	}
	tocs := make([]toc, len(frames))
	for i, f := range frames {
		if len(f) == 0 {
			return nil, errors.New("空的 AMR 帧")
		}
		ft, q := int(f[0]>>3)&0x0F, int(f[0]>>2)&1
		bits := FrameBits(wideband, ft)
		if bits < 0 || len(f)-1 != (bits+7)/8 {
			return nil, fmt.Errorf("AMR 帧格式不对（类型 %d，%d 字节）", ft, len(f))
		}
		tocs[i] = toc{ft, q, f[1:], bits}
	}
	var w bitWriter
	w.write(uint(cmr)&0x0F, 4)
	if octetAligned {
		w.write(0, 4)
	}
	for i, t := range tocs {
		f := uint(0)
		if i < len(tocs)-1 {
			f = 1
		}
		w.write(f, 1)
		w.write(uint(t.ft), 4)
		w.write(uint(t.q), 1)
		if octetAligned {
			w.write(0, 2)
		}
	}
	for _, t := range tocs {
		w.copyBits(t.data, t.bits)
		if octetAligned {
			w.align()
		}
	}
	return w.b, nil
}

// Unpack reads an RFC 4867 payload into storage-format frames.
func Unpack(p []byte, wideband, octetAligned bool) (cmr int, frames [][]byte, err error) {
	r := bitReader{b: p}
	v, err := r.read(4)
	if err != nil {
		return 0, nil, err
	}
	cmr = int(v)
	if octetAligned {
		r.read(4)
	}
	type toc struct{ ft, q int }
	var tocs []toc
	for {
		f, err1 := r.read(1)
		ft, err2 := r.read(4)
		q, err3 := r.read(1)
		if err := errors.Join(err1, err2, err3); err != nil {
			return 0, nil, err
		}
		if octetAligned {
			r.read(2)
		}
		if FrameBits(wideband, int(ft)) < 0 {
			return 0, nil, fmt.Errorf("AMR 负载里有不存在的帧类型 %d", ft)
		}
		tocs = append(tocs, toc{int(ft), int(q)})
		if f == 0 {
			break
		}
		if len(tocs) > 32 {
			return 0, nil, errors.New("AMR 负载帧数太多")
		}
	}
	for _, t := range tocs {
		bits := FrameBits(wideband, t.ft)
		var w bitWriter
		w.write(uint(t.ft<<3|t.q<<2), 8)
		for i := 0; i < bits; i++ {
			b, err := r.read(1)
			if err != nil {
				return 0, nil, err
			}
			w.write(b, 1)
		}
		frames = append(frames, w.b)
		if octetAligned {
			r.align()
		}
	}
	return cmr, frames, nil
}
