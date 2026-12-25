package media

import (
	"bytes"
	"fmt"
	"testing"
)

// storage builds a storage-format frame whose speech bits are all set to
// fill (0 or 1).
func storage(wideband bool, ft, q int, fill byte) []byte {
	bits := FrameBits(wideband, ft)
	f := make([]byte, 1+(bits+7)/8)
	f[0] = byte(ft<<3 | q<<2)
	for i := 0; i < bits; i++ {
		if fill == 1 {
			f[1+i/8] |= 0x80 >> uint(i%8)
		} else if i%3 == 0 { // a pattern, so bit order matters
			f[1+i/8] |= 0x80 >> uint(i%8)
		}
	}
	return f
}

func TestPackBEKnown(t *testing.T) {
	p, err := Pack([][]byte{storage(true, 2, 1, 1)}, true, false, 15)
	if err != nil {
		t.Fatal(err)
	}
	if len(p) != 33 || p[0] != 0xF1 || p[1] != 0x7F {
		t.Fatalf("payload %d bytes, starts %x", len(p), p[:2])
	}
}

func TestPackUnpackRoundTrip(t *testing.T) {
	for _, wb := range []bool{false, true} {
		types := []int{0, 1, 2, 3, 4, 5, 6, 7, 8, 15}
		if wb {
			types = append(types, 9)
		}
		for _, oa := range []bool{false, true} {
			for _, ft := range types {
				for _, count := range []int{1, 3} {
					name := fmt.Sprintf("wb=%v oa=%v ft=%d n=%d", wb, oa, ft, count)
					var frames [][]byte
					for i := 0; i < count; i++ {
						frames = append(frames, storage(wb, ft, i%2, 0))
					}
					p, err := Pack(frames, wb, oa, 7)
					if err != nil {
						t.Fatalf("%s: %v", name, err)
					}
					cmr, got, err := Unpack(p, wb, oa)
					if err != nil || cmr != 7 || len(got) != count {
						t.Fatalf("%s: cmr %d, %d frames, %v", name, cmr, len(got), err)
					}
					for i := range got {
						if !bytes.Equal(got[i], frames[i]) {
							t.Fatalf("%s frame %d: %x != %x", name, i, got[i], frames[i])
						}
					}
				}
			}
		}
	}
}

func TestUnpackRejectsTruncated(t *testing.T) {
	p, _ := Pack([][]byte{storage(true, 8, 1, 1)}, true, false, 15)
	for _, cut := range []int{0, 1, 2, len(p) - 1} {
		if _, _, err := Unpack(p[:cut], true, false); err == nil {
			t.Errorf("accepted %d of %d bytes", cut, len(p))
		}
	}
	if _, _, err := Unpack([]byte{0xF0, 0x58}, false, false); err == nil { // FT 11 does not exist
		t.Error("reserved frame type accepted")
	}
}

func FuzzUnpack(f *testing.F) {
	p, _ := Pack([][]byte{storage(true, 2, 1, 1)}, true, false, 15)
	f.Add(p, true, false)
	f.Fuzz(func(t *testing.T, b []byte, wb, oa bool) {
		cmr, frames, err := Unpack(b, wb, oa)
		if err != nil {
			return
		}
		if _, err := Pack(frames, wb, oa, cmr); err != nil {
			t.Fatalf("frames from Unpack do not pack: %v", err)
		}
	})
}
