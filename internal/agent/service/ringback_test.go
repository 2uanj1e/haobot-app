package service

import (
	"bytes"
	"testing"

	"github.com/f0rmatting/haobot/internal/agent/pcm"
)

func TestRingbackCadenceAndAnnouncementPriority(t *testing.T) {
	for _, rate := range []int{pcm.Narrow, pcm.Wide, pcm.Full} {
		var tone ringback
		silence := make([]byte, pcm.FrameBytes(rate))
		other := bytes.Repeat([]byte{12, 1}, len(silence)/2)
		for range 100 {
			if f := tone.frame(rate, nil, false); f != nil {
				t.Fatal("generated media without a ringing signal")
			}
		}
		for i := 0; i < 270; i++ {
			f := tone.frame(rate, silence, true)
			on := i >= 9 && (i-9)%250 < 50
			if len(f) != len(silence) || on == bytes.Equal(f, silence) {
				t.Fatalf("unexpected tone at %d Hz frame %d", rate, i)
			}
		}
		if !bytes.Equal(tone.frame(rate, other, false), other) {
			t.Fatal("replaced network announcement")
		}
		if !bytes.Equal(tone.frame(rate, silence, false), silence) {
			t.Fatal("continued ringing after the network stopped alerting")
		}
	}
}
