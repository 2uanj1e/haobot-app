package service

import (
	"math"
	"slices"
)

// handoff: a phone hands over its microphone in lumps: 100 ms at a time, with a
// headset up to 400, and not always in time. The pacer needs a frame every 20 ms.
// Nothing is held back for that at first. When a lump is late, the silence sent
// instead puts off all that follows by as much, and the next one that late is in
// time. After a break of the network that would leave a long delay for the rest
// of the call, so what nobody has needed for a while is taken out again, where it
// is quietest.

const (
	// 400 ms, the largest lump, 150 ms that one may be late, and 90 ms to spare.
	micMost = 32
	// What may stay although it was not needed: 160 ms for 3 s, as lumps can be
	// that late, and 60 ms for 10 s.
	micLate, micLateFor   = 8, 3
	micSpare, micSpareFor = 3, 10
	micCut                = 5 // one frame in 100 ms at most is taken out
	// Of a queue that ran over, more goes later. That belongs to the same break, so
	// each of the first frames to go counts twice: one alone is no bad signal.
	micExcess = 20
)

// micQueue is what the owner said and the pacer has not sent yet. audioMu guards
// it; the zero value is ready.
type micQueue struct {
	waiting [][]byte
	asked   int                  // how often next was called, 50 times a second
	left    [micSpareFor + 1]int // the fewest that were left in each second, the newest first
	excess  int                  // frames counted twice since it was last empty

	// For the log.
	came             int // since the pacer last asked
	lumps, most, cut int
}

// clear forgets all that waits, and how late it used to come.
func (q *micQueue) clear() { *q = micQueue{lumps: q.lumps, most: q.most, cut: q.cut} }

// add puts a frame last, and says whether the oldest had to go for it, and how
// many that makes missing.
func (q *micQueue) add(frame []byte) (full bool, missing int) {
	if q.came++; q.came == 1 {
		q.lumps++
	}
	q.most = max(q.most, q.came)
	if full = len(q.waiting) >= micMost; full {
		q.waiting = slices.Delete(q.waiting, 0, 1)
		if missing = 1; q.excess < micExcess {
			q.excess++
			missing++
		}
	}
	q.waiting = append(q.waiting, frame)
	return full, missing
}

// next is the frame to send now, nil if there is none, and how many frames later
// that is than it had to be.
func (q *micQueue) next() (frame []byte, late int) {
	q.came = 0
	if len(q.waiting) > 0 {
		frame = q.waiting[0]
		q.waiting = slices.Delete(q.waiting, 0, 1)
	} else {
		q.excess = 0
	}
	left := len(q.waiting)
	if q.asked++; q.asked%50 == 0 {
		copy(q.left[1:], q.left[:])
		q.left[0] = left
	}
	q.left[0] = min(q.left[0], left)
	if q.asked%micCut == 0 && (slices.Min(q.left[:micLateFor+1]) > micLate || slices.Min(q.left[:]) > micSpare) {
		q.takeQuietest()
	}
	return frame, min(q.left[0], q.left[1])
}

func (q *micQueue) takeQuietest() {
	at, quiet := 0, math.Inf(1)
	for i, f := range q.waiting {
		if l := loudness(f); l < quiet {
			at, quiet = i, l
		}
	}
	q.waiting = slices.Delete(q.waiting, at, at+1)
	for i := range q.left {
		q.left[i] = max(0, q.left[i]-1)
	}
	q.cut++
}
