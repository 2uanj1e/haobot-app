package media

const (
	// jitterStale is how many packets back one can be and still belong to
	// the stream; further back, the far end has begun to count anew.
	jitterStale = 50
	// jitterTrim is for how many ticks in a row (1 s) more than target
	// packets must be left waiting before one is dropped.
	jitterTrim = 50
)

// jitter orders received packets by sequence number and hands one packet
// per 20 ms tick. It starts playing once target packets are queued or the
// first has waited for as long as that takes. While the queue is empty it
// keeps its place: a far end that says nothing sends nothing, and the packet
// it sends next is the next in order, whenever that is. One that was merely
// late plays late, and what that adds to the delay goes again at the next
// pause or bit by bit. Not safe for concurrent use.
type jitter struct {
	target, max int

	pkts    map[uint16][][]byte
	next    uint16
	played  bool // next has a meaning
	started bool
	waited  int // ticks with packets queued, before it starts
	misses  int // ticks in a row without any packet
	deep    int // ticks in a row that left more than target queued
	spilled int // packets dropped because too many came at once; the user of it resets it
}

func newJitter(target, max int) *jitter {
	return &jitter{target: target, max: max, pkts: make(map[uint16][][]byte)}
}

// push takes in a packet, unless it comes too late to be played.
func (j *jitter) push(seq uint16, frames [][]byte) bool {
	if behind := int16(j.next - seq); j.played && behind > jitterStale {
		*j = *newJitter(j.target, j.max)
	} else if j.played && behind > 0 {
		return false
	}
	j.pkts[seq] = frames
	return true
}

// oldest returns the lowest queued sequence number.
func (j *jitter) oldest() uint16 {
	first, low := true, uint16(0)
	for s := range j.pkts {
		if first || seqBefore(s, low) {
			first, low = false, s
		}
	}
	return low
}

// pop returns the next packet's frames; ok is false when it is missing or
// playout has not started.
func (j *jitter) pop() (frames [][]byte, ok bool) {
	if len(j.pkts) == 0 {
		if j.misses++; j.misses > j.max {
			j.pause()
			j.played = false // after such a break any number will do
		}
		return nil, false
	}
	if !j.started {
		if j.waited++; len(j.pkts) < j.target && j.waited < j.target {
			return nil, false
		}
		j.started, j.played, j.misses, j.next = true, true, 0, j.oldest()
	}
	for len(j.pkts) > j.max {
		delete(j.pkts, j.oldest())
		j.next = j.oldest()
		j.spilled++
	}
	if hole := int(j.oldest() - j.next); hole > j.max {
		j.next = j.oldest() // too much to wait for
	} else {
		j.next += uint16(min(j.misses, hole)) // these have had their time already
	}
	j.misses = 0
	frames, ok = j.take()
	if len(j.pkts) <= j.target {
		j.deep = 0
	} else if j.deep++; j.deep >= jitterTrim {
		j.take()
		j.deep = 0
	}
	return frames, ok
}

func (j *jitter) take() (frames [][]byte, ok bool) {
	frames, ok = j.pkts[j.next]
	delete(j.pkts, j.next)
	j.next++
	return frames, ok
}

// pause says that the far end has stopped speaking: unless more is queued
// already, buffer up again when it resumes.
func (j *jitter) pause() {
	if len(j.pkts) == 0 {
		j.started, j.waited, j.deep = false, 0, 0
	}
}

// seqBefore reports whether a comes before b, allowing for wrap-around.
func seqBefore(a, b uint16) bool { return int16(a-b) < 0 }
