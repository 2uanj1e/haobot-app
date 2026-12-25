package media

import (
	"slices"
	"testing"
)

func TestJitterReorders(t *testing.T) {
	j := newJitter(3, 10)
	for _, seq := range []uint16{3, 1, 2} {
		j.push(seq, [][]byte{{byte(seq)}})
	}
	for _, want := range []byte{1, 2, 3} {
		f, ok := j.pop()
		if !ok || f[0][0] != want {
			t.Fatalf("pop = %v %v, want %d", f, ok, want)
		}
	}
	j.push(2, [][]byte{{2}}) // already played
	if _, ok := j.pop(); ok {
		t.Fatal("late packet played")
	}
	// Wrap-around keeps order.
	k := newJitter(2, 10)
	k.push(0, [][]byte{{0}})
	k.push(65535, [][]byte{{255}})
	if f, _ := k.pop(); f[0][0] != 255 {
		t.Fatalf("wrap: first %v", f)
	}
}

func TestJitterDropsWhenTooDeep(t *testing.T) {
	j := newJitter(3, 10)
	for seq := uint16(100); seq < 115; seq++ {
		j.push(seq, [][]byte{{byte(seq)}})
	}
	f, ok := j.pop()
	if !ok || f[0][0] != 105 {
		t.Fatalf("pop after overflow = %v", f)
	}
}

// play pushes the packets that arrive before each tick and returns what the
// ticks play, 0 where that is nothing.
func play(j *jitter, ticks ...[]uint16) []int {
	var out []int
	for _, seqs := range ticks {
		for _, s := range seqs {
			j.push(s, [][]byte{{1}})
		}
		before := len(j.pkts)
		next := 0
		if _, ok := j.pop(); ok {
			next = int(j.next - 1)
			if before == 0 {
				panic("played from an empty queue")
			}
		}
		out = append(out, next)
	}
	return out
}

func TestJitterPlaces(t *testing.T) {
	for _, tc := range []struct {
		name  string
		ticks [][]uint16
		want  []int
	}{
		{"starts with the third packet", [][]uint16{{1}, {2}, {3}, {4}, {5}}, []int{0, 0, 1, 2, 3}},
		{"or when the first has waited", [][]uint16{{1}, {}, {}, {}, {}}, []int{0, 0, 1, 0, 0}},
		{"a lost packet costs its own tick", [][]uint16{{1, 2, 3}, {5}, {6}, {7}, {8}, {9}}, []int{1, 2, 3, 0, 5, 6}},
		{"late packets play late", [][]uint16{{1, 2, 3}, {}, {}, {}, {}, {4, 5}, {6}, {7}}, []int{1, 2, 3, 0, 0, 4, 5, 6}},
		{"what was lost before a break is not waited for again", [][]uint16{{1, 2, 3}, {}, {}, {}, {5}, {6}}, []int{1, 2, 3, 0, 5, 6}},
		{"packets lost together cost their own ticks", [][]uint16{{1, 2, 3}, {}, {}, {}, {}, {8}, {9}, {10}, {11}}, []int{1, 2, 3, 0, 0, 0, 0, 8, 9}},
		{"nothing plays twice", [][]uint16{{1, 2, 3}, {}, {}, {2}, {1, 4}, {4}, {5}}, []int{1, 2, 3, 0, 4, 0, 5}},
		{"a long hole is jumped", [][]uint16{{1, 2, 3}, {}, {40}, {41}, {42}, {43}}, []int{1, 2, 3, 40, 41, 42}},
		{"or a little back, after a break", append(append([][]uint16{{31, 32, 33}}, make([][]uint16, 13)...), []uint16{7}, []uint16{8}, []uint16{9}), []int{31, 32, 33, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 7}},
		{"the far end counts anew", [][]uint16{{1001, 1002, 1003}, {}, {}, {7}, {8}, {9}, {10}}, []int{1001, 1002, 1003, 0, 0, 7, 8}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := play(newJitter(3, 10), tc.ticks...); !slices.Equal(got, tc.want) {
				t.Errorf("played %v, want %v", got, tc.want)
			}
		})
	}
}

// A delay that a stall has added, or a far end whose clock is fast, does not
// stay: it goes one packet a second.
func TestJitterDelayGoesBack(t *testing.T) {
	j := newJitter(3, 10)
	seq, dropped, last := uint16(0), 0, -1
	send := func(n int) {
		for range n {
			j.push(seq, [][]byte{{1}})
			seq++
		}
	}
	tick := func() {
		if _, ok := j.pop(); ok {
			if at := int(j.next) - 1; last >= 0 && at > last+1 {
				dropped += at - last - 1
			}
			last = int(j.next) - 1
		}
	}
	for range 20 {
		send(1)
		tick()
	}
	for range 8 {
		tick() // nothing arrives
	}
	send(8)
	if n := len(j.pkts); n < 8 {
		t.Fatalf("only %d packets kept", n)
	}
	for i := range 1000 { // 20 s, 1 % fast
		send(1)
		if i%100 == 99 {
			send(1)
		}
		tick()
	}
	if n := len(j.pkts); n > jitterTarget+2 {
		t.Errorf("%d packets are still waiting", n)
	}
	if dropped < 10 || dropped > 20 {
		t.Errorf("%d packets dropped in 20 s", dropped)
	}
}
