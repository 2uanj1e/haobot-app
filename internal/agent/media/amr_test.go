package media

import (
	"testing"
)

func TestFrameBits(t *testing.T) {
	nb := []int{95, 103, 118, 134, 148, 159, 204, 244, 39}
	wb := []int{132, 177, 253, 285, 317, 365, 397, 461, 477, 40}
	for ft, want := range nb {
		if got := FrameBits(false, ft); got != want {
			t.Errorf("NB FT%d = %d, want %d", ft, got, want)
		}
	}
	for ft, want := range wb {
		if got := FrameBits(true, ft); got != want {
			t.Errorf("WB FT%d = %d, want %d", ft, got, want)
		}
	}
	if FrameBits(true, 15) != 0 || FrameBits(false, 15) != 0 {
		t.Error("FT15 should carry no bits")
	}
	if FrameBits(false, 9) != -1 || FrameBits(true, 10) != -1 || FrameBits(true, 14) != -1 {
		t.Error("reserved types should be -1")
	}
}

func roundTrip(t *testing.T, wideband bool, mode int) {
	c := needCodec(t, wideband, mode)
	rate, n := c.Rate(), Samples(wideband)
	in := tone(440, rate, rate, 8000) // one second
	var out []int16
	for i := 0; i+n <= len(in); i += n {
		frame, err := c.Encode(in[i : i+n])
		if err != nil {
			t.Fatal(err)
		}
		if ft := int(frame[0]>>3) & 0x0F; ft != mode || len(frame) != 1+(FrameBits(wideband, ft)+7)/8 {
			t.Fatalf("frame type %d, %d bytes", ft, len(frame))
		}
		pcm, err := c.Decode(frame)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, pcm...)
	}
	skip := rate / 10 // codec delay and start-up
	if f := dominant(out[skip:], rate, 300, 600); f < 430 || f > 450 {
		t.Fatalf("decoded tone at %.0f Hz", f)
	}
	if d := db(rms(out[skip:]), rms(in[skip:])); d < -6 || d > 6 {
		t.Fatalf("level changed by %.1f dB", d)
	}
}

func TestAMRTone(t *testing.T) {
	t.Run("WB mode 2", func(t *testing.T) { roundTrip(t, true, 2) })
	t.Run("NB mode 7", func(t *testing.T) { roundTrip(t, false, 7) })
}

// Going up in mode during a call changes neither the level nor the pitch,
// and leaves no gap or click.
func TestAMRClimbs(t *testing.T) {
	c := needCodec(t, true, 2)
	n := Samples(true)
	in := tone(440, c.Rate(), 10*30*n, 8000)
	var out []int16
	for i := range len(in) / n {
		if mode := 2 + i/30; i%30 == 0 && mode <= 8 {
			c.SetMode(mode)
		}
		frame, err := c.Encode(in[i*n : (i+1)*n])
		if err != nil {
			t.Fatal(err)
		}
		if ft := frameType(frame); ft != min(2+i/30, 8) {
			t.Fatalf("frame %d in mode %d", i, ft)
		}
		pcm, err := c.Decode(frame)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, pcm...)
	}
	for i := 5; i < len(out)/n; i++ {
		if d := db(rms(out[i*n:(i+1)*n]), rms(in)); d < -3 || d > 3 {
			t.Errorf("frame %d is %.1f dB off", i, d)
		}
	}
	if f := dominant(out[5*n:], c.Rate(), 300, 600); f < 435 || f > 445 {
		t.Errorf("decoded tone at %.0f Hz", f)
	}
}

func TestDecodeLost(t *testing.T) {
	for _, wb := range []bool{true, false} {
		c := needCodec(t, wb, 0)
		c.Encode(make([]int16, Samples(wb)))
		pcm, err := c.Decode(nil)
		if err != nil || len(pcm) != Samples(wb) {
			t.Fatalf("wideband %v: %d samples, %v", wb, len(pcm), err)
		}
	}
}

func TestCodecRejects(t *testing.T) {
	c := needCodec(t, true, 2)
	if _, err := c.Encode(make([]int16, 160)); err == nil {
		t.Fatal("short frame accepted")
	}
	if _, err := c.Decode([]byte{2<<3 | 4, 1, 2}); err == nil {
		t.Fatal("truncated frame accepted")
	}
	if _, err := NewAMR(false, 8); err == nil {
		t.Fatal("NB mode 8 accepted")
	}
}
