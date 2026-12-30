package quality

import (
	"testing"
	"time"
)

// flow feeds a meter second by second and notes the level after each.
type flow struct {
	m   Meter
	now time.Time
}

func newFlow(l Limits) *flow { return &flow{m: Meter{Limits: l}, now: time.Unix(1e9, 0)} }

// run has per packets due in each of n seconds, of which missing do not come.
func (f *flow) run(n, per, missing int) (levels []Level) {
	for range n {
		for i := range per {
			gone := 0
			if i < missing {
				gone = 1
			}
			f.m.Add(f.now, 1, gone)
			f.now = f.now.Add(time.Second / time.Duration(per))
		}
		levels = append(levels, f.m.Level(f.now))
	}
	return levels
}

func after(levels []Level, want Level) int {
	for i, l := range levels {
		if l == want {
			return i + 1
		}
	}
	return -1
}

func TestLevelsComeAndGo(t *testing.T) {
	f := newFlow(AMR)
	if n := after(f.run(3, 50, 0), Good); n != 2 {
		t.Fatalf("good after %d s, want 2", n)
	}
	if n := after(f.run(10, 50, 8), Poor); n < 2 || n > 5 {
		t.Fatalf("poor after %d s of losing 16%%", n)
	}
	levels := f.run(20, 50, 0)
	if n := after(levels, Good); n < 10 || n > 16 {
		t.Fatalf("good again after %d s: %v", n, levels)
	}
	if w := f.m.Worst(); w < 0.15 || w > 0.17 {
		t.Fatalf("worst %v", w)
	}
}

func TestFairLiesBetween(t *testing.T) {
	f := newFlow(AMR)
	f.run(5, 50, 0)
	if l := f.run(10, 50, 2); l[9] != Fair {
		t.Fatalf("losing 4%%: %v", l)
	}
	f = newFlow(EVS) // which bears it
	if l := f.run(10, 50, 2); l[9] != Good {
		t.Fatalf("losing 4%% with EVS: %v", l)
	}
}

// A loss about as large as a limit does not have the level go up and down.
func TestLevelDoesNotFlicker(t *testing.T) {
	f := newFlow(AMR)
	f.run(5, 50, 0)
	changes, was := 0, Good
	for i := range 60 {
		l := f.run(1, 50, 1+i%3)[0] // 2%, 4% and 6%
		if l != was {
			changes++
		}
		was = l
	}
	if changes > 1 {
		t.Fatalf("%d changes", changes)
	}
}

// One bad moment does not show, as when a phone changes to another cell; not
// even right after the answer. Several do.
func TestOneBadMoment(t *testing.T) {
	for _, before := range []int{0, 1, 2, 10} {
		f := newFlow(AMR)
		levels := append(f.run(before, 50, 0), f.run(1, 50, 40)...)
		levels = append(levels, f.run(15, 50, 0)...)
		if after(levels, Fair) > 0 || after(levels, Poor) > 0 || after(levels, Good) > 4 {
			t.Errorf("after %d s: %v", before, levels)
		}
		if f.m.Worst() < 0.15 {
			t.Errorf("the worst is %v", f.m.Worst())
		}
	}
	f := newFlow(AMR)
	levels := f.run(5, 50, 0)
	for range 4 {
		levels = append(append(levels, f.run(1, 50, 25)...), f.run(1, 50, 0)...)
	}
	if after(levels, Poor) < 0 {
		t.Errorf("one every 2 s: %v", levels)
	}
	// Seconds without anything, now and then. Only the packet after them tells.
	for _, c := range []struct{ good, lost int }{{5, 2}, {5, 3}, {6, 5}} {
		f, levels := newFlow(AMR), []Level(nil)
		for range 4 {
			levels = append(levels, f.run(c.good, 50, 0)...)
			f.now = f.now.Add(time.Duration(c.lost) * time.Second)
			f.m.Add(f.now, 50*c.lost, 50*c.lost)
		}
		if after(levels, Poor) < 0 {
			t.Errorf("%d s of every %d: %v", c.lost, c.good+c.lost, levels)
		}
	}
	f = newFlow(AMR)
	if levels := f.run(6, 50, 10); after(levels, Poor) != 5 {
		t.Errorf("bad from the start: %v", levels)
	}
}

// Somebody who is silent sends a packet now and then. One of them lost says
// nothing yet, and none at all for long that nothing is known.
func TestSilence(t *testing.T) {
	f := newFlow(AMR)
	f.run(5, 50, 0)
	f.run(1, 6, 1)
	if l := f.run(30, 6, 0); after(l, Fair) > 0 || after(l, Poor) > 0 || l[29] != Good {
		t.Fatalf("one lost: %v", l)
	}
	f.now = f.now.Add(25 * time.Second)
	if l := f.m.Level(f.now); l != Unknown {
		t.Fatalf("after 25 s of nothing: %v", l)
	}
}

// A packet that comes after all takes its loss back.
func TestLatePacket(t *testing.T) {
	f := newFlow(AMR)
	f.run(5, 50, 0)
	for range 6 {
		f.run(1, 50, 5)
		f.m.Add(f.now, 0, -5)
	}
	if l := f.m.Level(f.now); l != Good {
		t.Fatal(l)
	}
}

func TestRestart(t *testing.T) {
	f := newFlow(AMR)
	f.run(6, 50, 20)
	f.m.Restart(f.now)
	if l := f.m.Level(f.now); l != Unknown {
		t.Fatal(l)
	}
	if n := after(f.run(3, 50, 0), Good); n != 2 {
		t.Fatalf("good %d s after it", n)
	}
	if f.m.Worst() == 0 {
		t.Fatal("the worst is forgotten")
	}
}

func TestWorse(t *testing.T) {
	for _, c := range [][3]Level{{Unknown, Unknown, Unknown}, {Unknown, Good, Good}, {Fair, Unknown, Fair}, {Good, Poor, Poor}, {Fair, Good, Fair}} {
		if got := Worse(c[0], c[1]); got != c[2] {
			t.Errorf("Worse(%v, %v) = %v", c[0], c[1], got)
		}
	}
}
