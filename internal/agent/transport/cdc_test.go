package transport

import (
	"bytes"
	"context"
	"errors"
	"net"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/f0rmatting/haobot/internal/agent/qmi"
	"github.com/f0rmatting/haobot/internal/agent/qmi/qmitest"
)

type ctlCall struct {
	requestType, request uint8
	value, index         uint16
}

// fakeCDC plays a module's QMI interface over a qmitest.Port: control
// messages go to the port, its replies wait until fetched, and each one
// raises a "response available" notification unless notifications are off.
type fakeCDC struct {
	port   *qmitest.Port
	notify bool
	glue   bool          // a fetch returns everything waiting, not one frame
	slow   time.Duration // each reply takes this long; set before the first request

	mu        sync.Mutex
	calls     []ctlCall
	waiting   [][]byte
	outs      [][]byte
	closed    bool
	lateCalls int  // control transfers after DTR went off or after Close
	dtrOff    bool // the link dropped DTR: it is closing

	notes   chan struct{}
	packets chan []byte
	done    chan struct{}
}

func newFakeCDC(port *qmitest.Port, notify bool) *fakeCDC {
	f := &fakeCDC{
		port: port, notify: notify,
		notes: make(chan struct{}, 64), packets: make(chan []byte, 64), done: make(chan struct{}),
	}
	go func() {
		for {
			frame, err := port.ReadControl(context.Background())
			if err != nil {
				return
			}
			select {
			case <-time.After(f.slow):
			case <-f.done:
				return
			}
			f.queue(frame)
		}
	}()
	go func() {
		buf := make([]byte, 2048)
		for {
			n, err := port.ReadPacket(buf)
			if err != nil {
				return
			}
			f.packets <- slices.Clone(buf[:n])
		}
	}()
	return f
}

// queue makes frame wait for a fetch, with one notification.
func (f *fakeCDC) queue(frame []byte) {
	f.mu.Lock()
	f.waiting = append(f.waiting, frame)
	f.mu.Unlock()
	if f.notify {
		f.notes <- struct{}{}
	}
}

func (f *fakeCDC) Control(requestType, request uint8, value, index uint16, data []byte, _ time.Duration) (int, error) {
	f.mu.Lock()
	if f.closed || f.dtrOff {
		f.lateCalls++
	}
	if f.closed {
		f.mu.Unlock()
		return 0, errors.New("released")
	}
	if requestType == cdcHostToDevice && request == cdcSetLineState && value == 0 {
		f.dtrOff = true
	}
	f.calls = append(f.calls, ctlCall{requestType, request, value, index})
	f.mu.Unlock()
	switch {
	case requestType == cdcHostToDevice && request == cdcSetLineState:
		return 0, nil
	case requestType == cdcHostToDevice && request == cdcSendEncapsulated:
		return len(data), f.port.WriteControl(slices.Clone(data))
	case requestType == cdcDeviceToHost && request == cdcGetEncapsulated:
		f.mu.Lock()
		defer f.mu.Unlock()
		n := 0
		for len(f.waiting) > 0 && n+len(f.waiting[0]) <= len(data) {
			n += copy(data[n:], f.waiting[0])
			f.waiting = f.waiting[1:]
			if !f.glue {
				break
			}
		}
		return n, nil
	}
	return 0, errors.New("stall")
}

func (f *fakeCDC) Interrupt(buf []byte, timeout time.Duration) (int, error) {
	select {
	case <-f.notes:
		return copy(buf, []byte{cdcDeviceToHost, cdcResponseAvailable, 0, 0, 4, 0, 0, 0}), nil
	case <-time.After(min(timeout, 20*time.Millisecond)):
		return 0, errUSBTimeout
	case <-f.done:
		return 0, errors.New("released")
	}
}

func (f *fakeCDC) BulkIn(buf []byte, timeout time.Duration) (int, error) {
	select {
	case p := <-f.packets:
		return copy(buf, p), nil
	case <-time.After(timeout):
		return 0, errUSBTimeout
	case <-f.done:
		return 0, errors.New("released")
	}
}

func (f *fakeCDC) BulkOut(data []byte, _ time.Duration) (int, error) {
	f.mu.Lock()
	f.outs = append(f.outs, slices.Clone(data))
	f.mu.Unlock()
	if len(data) == 0 {
		return 0, nil
	}
	return len(data), f.port.WritePacket(data)
}

func (f *fakeCDC) MaxPacketOut() int { return 512 }

func (f *fakeCDC) Close() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.closed {
		f.closed = true
		close(f.done)
	}
	return nil
}

func (f *fakeCDC) record() ([]ctlCall, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.calls), f.closed
}

var cdcSettings = qmitest.Settings{
	Addr:    netip.MustParsePrefix("fd8a:2::5/64"),
	Gateway: netip.MustParseAddr("fd8a:2::ffff"),
	MTU:     1400,
}

func acceptIMS(string) (qmitest.Settings, error) { return cdcSettings, nil }

func openFake(t *testing.T, notify bool) (*cdcLink, *fakeCDC, *qmitest.Port) {
	t.Helper()
	port := qmitest.NewPort(acceptIMS)
	t.Cleanup(func() { port.Close() })
	dev := newFakeCDC(port, notify)
	link, err := newCDCLink(dev, 4)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { link.Close() })
	return link, dev, port
}

func startIMS(t *testing.T, link qmi.Link, within time.Duration) *qmi.DataSession {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), within)
	defer cancel()
	s, err := qmi.StartData(ctx, link, "ims", 0)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestCDCSetsDTR(t *testing.T) {
	link, dev, _ := openFake(t, true)
	calls, _ := dev.record()
	if len(calls) == 0 || calls[0] != (ctlCall{0x21, 0x22, 1, 4}) {
		t.Fatalf("first control request = %+v, want DTR on interface 4", calls)
	}
	link.Close()
	calls, closed := dev.record()
	if last := calls[len(calls)-1]; last != (ctlCall{0x21, 0x22, 0, 4}) || !closed {
		t.Fatalf("after Close: last request %+v, released %v", last, closed)
	}
	if err := link.WriteControl([]byte{1}); !errors.Is(err, qmi.ErrClosed) {
		t.Fatalf("WriteControl after Close = %v", err)
	}
}

func TestCDCStartsData(t *testing.T) {
	link, dev, port := openFake(t, true)
	s := startIMS(t, link, 5*time.Second)
	if s.Addr != cdcSettings.Addr || s.MTU != 1400 {
		t.Fatalf("session = %+v", s)
	}
	for _, c := range func() []ctlCall { c, _ := dev.record(); return c }() {
		if c.index != 4 {
			t.Fatalf("control request to interface %d: %+v", c.index, c)
		}
	}

	// Every answer was taken for one, or the link would go on asking.
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		link.ctlMu.Lock()
		left := len(link.unanswered)
		link.ctlMu.Unlock()
		if left == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("%d requests still count as unanswered", left)
		}
	}

	up := make(chan []byte, 1)
	port.SetUplink(func(p []byte) { up <- p })
	pkt := bytes.Repeat([]byte{0x60, 1}, 50)
	if err := link.WritePacket(pkt); err != nil {
		t.Fatal(err)
	}
	select {
	case got := <-up:
		if !bytes.Equal(got, pkt) {
			t.Fatalf("uplink = %x", got)
		}
	case <-time.After(time.Second):
		t.Fatal("packet did not reach the module")
	}

	down := bytes.Repeat([]byte{0x60, 2}, 40)
	if !port.Deliver(down) {
		t.Fatal("Deliver refused")
	}
	buf := make([]byte, 2048)
	n, err := link.ReadPacket(buf)
	if err != nil || !bytes.Equal(buf[:n], down) {
		t.Fatalf("ReadPacket = %x, %v", buf[:n], err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := s.Stop(ctx); err != nil {
		t.Fatal(err)
	}
	if port.Connected() || port.OpenClients() != 0 {
		t.Fatalf("after stop: connected %v, %d client ids held", port.Connected(), port.OpenClients())
	}
}

// A packet that fills whole bulk packets is followed by a zero-length one.
func TestCDCZeroLengthPacket(t *testing.T) {
	link, dev, _ := openFake(t, true)
	for _, size := range []int{1024, 1000} {
		if err := link.WritePacket(make([]byte, size)); err != nil {
			t.Fatal(err)
		}
	}
	dev.mu.Lock()
	defer dev.mu.Unlock()
	var sizes []int
	for _, o := range dev.outs {
		sizes = append(sizes, len(o))
	}
	if !slices.Equal(sizes, []int{1024, 0, 1000}) {
		t.Fatalf("bulk OUT sizes = %v", sizes)
	}
}

func TestCDCPollsWithoutNotification(t *testing.T) {
	old := cdcPollAfter
	cdcPollAfter = 50 * time.Millisecond
	t.Cleanup(func() { cdcPollAfter = old })
	link, _, port := openFake(t, false)
	s := startIMS(t, link, 30*time.Second)
	if !port.Connected() || s.Addr != cdcSettings.Addr {
		t.Fatalf("not connected: %+v", s)
	}
}

// fetches is how many times the link has asked for a response so far.
func (f *fakeCDC) fetches() int {
	calls, _ := f.record()
	n := 0
	for _, c := range calls {
		if c.request == cdcGetEncapsulated {
			n++
		}
	}
	return n
}

// A reply that takes longer than cdcPollAfter and whose notification is
// missed is still fetched, whatever else comes before it.
func TestCDCFetchesSlowReply(t *testing.T) {
	indication := []byte{0x01, 0x0B, 0x00, 0x80, 0x00, 0x00, 0x02, 0xFE, 0x21, 0x00, 0x00, 0x00} // numbered like the request
	other := []byte{0x01, 0x0B, 0x00, 0x80, 0x00, 0x00, 0x01, 0x07, 0x21, 0x00, 0x00, 0x00}      // answers another transaction
	for _, c := range []struct {
		name   string
		before func(*fakeCDC) // 100 ms after the request
	}{
		{"nothing", func(*fakeCDC) {}},
		{"an indication", func(f *fakeCDC) { f.queue(indication) }},
		{"another answer", func(f *fakeCDC) { f.queue(other) }},
		{"an idle notification", func(f *fakeCDC) { f.notes <- struct{}{} }},
	} {
		t.Run(c.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				link, dev, _ := openFake(t, false)
				dev.slow = 3500 * time.Millisecond
				time.AfterFunc(100*time.Millisecond, func() { c.before(dev) })
				ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
				defer cancel()
				start := time.Now()
				if err := qmi.Ping(ctx, link); err != nil {
					t.Fatal(err)
				}
				if took := time.Since(start); took > dev.slow+cdcPollAfter+cdcWait {
					t.Errorf("took %v", took)
				}
			})
		})
	}
}

// The link asks by itself only while a reply may still come: not for long
// after the answer, and not for ever when there is none.
func TestCDCStopsAsking(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		link, dev, _ := openFake(t, true)
		if err := qmi.Ping(t.Context(), link); err != nil {
			t.Fatal(err)
		}
		time.Sleep(time.Minute)
		if n := dev.fetches(); n > 2 { // the reply, and one look for more
			t.Errorf("%d fetches for one reply", n)
		}
	})
	synctest.Test(t, func(t *testing.T) {
		link, dev, _ := openFake(t, false)
		dev.slow = time.Hour
		ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
		defer cancel()
		if err := qmi.Ping(ctx, link); err == nil {
			t.Fatal("an answer from nowhere")
		}
		n := dev.fetches()
		if n < 20 || n > 31 {
			t.Errorf("%d fetches in the 30 s a request may take", n)
		}
		time.Sleep(10 * time.Minute)
		if more := dev.fetches() - n; more != 0 {
			t.Errorf("%d more fetches later", more)
		}
	})
}

func TestCDCSplitsFrames(t *testing.T) {
	link, dev, _ := openFake(t, true)
	dev.glue = true
	a := []byte{0x01, 0x0B, 0x00, 0x80, 0x01, 0x02, 0x04, 0x01, 0x00, 0x22, 0x00, 0x00}
	b := []byte{0x01, 0x05, 0x00, 0x80, 0x00, 0x00}
	dev.queue(a)
	dev.queue(b) // two notifications; the first fetch takes both, the second comes back empty
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	for _, want := range [][]byte{a, b} {
		got, err := link.ReadControl(ctx)
		if err != nil || !bytes.Equal(got, want) {
			t.Fatalf("ReadControl = %x, %v; want %x", got, err, want)
		}
	}
	short, cancel2 := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel2()
	if got, err := link.ReadControl(short); err == nil {
		t.Fatalf("extra frame %x", got)
	}
}

func TestSplitQMUX(t *testing.T) {
	a := []byte{0x01, 0x05, 0x00, 0x80, 0x00, 0x00}
	if got := splitQMUX(nil); len(got) != 0 {
		t.Fatalf("empty = %x", got)
	}
	if got := splitQMUX(append(slices.Clone(a), 0x01, 0x40, 0x00)); len(got) != 1 || !bytes.Equal(got[0], a) {
		t.Fatalf("truncated tail = %x", got)
	}
	if got := splitQMUX([]byte{0x02, 0x05, 0x00, 0x80, 0x00, 0x00}); len(got) != 0 {
		t.Fatalf("bad marker = %x", got)
	}
}

func TestCDCReadControlHonoursCtx(t *testing.T) {
	link, _, _ := openFake(t, true)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		_, err := link.ReadControl(ctx)
		done <- err
	}()
	time.Sleep(20 * time.Millisecond)
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("ReadControl = %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("ReadControl ignored ctx")
	}
}

// A dead interrupt endpoint (module unplugged) fails ReadControl.
func TestCDCInterruptFailure(t *testing.T) {
	link, dev, _ := openFake(t, true)
	dev.Close()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if _, err := link.ReadControl(ctx); err == nil || errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("ReadControl = %v, want the endpoint error", err)
	}
}

func TestPickEndpoints(t *testing.T) {
	ec20 := []endpointInfo{{0x89, 3, 8}, {0x88, 2, 512}, {0x05, 2, 512}}
	got, err := pickEndpoints(ec20)
	if err != nil || got != (qmiEndpoints{Interrupt: 0x89, In: 0x88, Out: 0x05, MaxOut: 512}) {
		t.Fatalf("pickEndpoints = %+v, %v", got, err)
	}
	for _, eps := range [][]endpointInfo{ec20[1:], ec20[:2], {ec20[0], ec20[2]}, {{0x09, 3, 8}, ec20[1], ec20[2]}} {
		if got, err := pickEndpoints(eps); err == nil {
			t.Fatalf("pickEndpoints(%v) = %+v, want an error", eps, got)
		}
	}
}

func TestOpenQMINotUSB(t *testing.T) {
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()
	cfg := Config{Kind: KindUSB, VendorID: 0x2c7c, ProductID: 0x0125, Interface: 2}
	if link, err := OpenQMI(cfg, a); err == nil || !strings.Contains(err.Error(), "4 号") {
		t.Fatalf("OpenQMI = %v, %v", link, err)
	}
	cfg.ProductID = 0x0296
	if link, err := OpenQMI(cfg, a); err == nil || !strings.Contains(err.Error(), "EC20") {
		t.Fatalf("OpenQMI on BG96 = %v, %v", link, err)
	}
	cfg.Kind = KindSerial
	if _, err := OpenQMI(cfg, a); !errors.Is(err, ErrNoQMI) {
		t.Fatalf("OpenQMI serial = %v", err)
	}
}

type countCloser struct{ n atomic.Int32 }

func (c *countCloser) Close() error { c.n.Add(1); return nil }

func TestBorrowersClosedWithOwner(t *testing.T) {
	owner, other := new(int), new(int)
	a, b, gone, elsewhere := &countCloser{}, &countCloser{}, &countCloser{}, &countCloser{}
	lend(owner, a)
	lend(owner, b)
	lend(owner, gone)
	lend(other, elsewhere)
	unlend(owner, gone) // closed itself earlier
	closeBorrowers(owner)
	closeBorrowers(owner)
	if a.n.Load() != 1 || b.n.Load() != 1 || gone.n.Load() != 0 || elsewhere.n.Load() != 0 {
		t.Fatalf("closed: a %d, b %d, gone %d, elsewhere %d", a.n.Load(), b.n.Load(), gone.n.Load(), elsewhere.n.Load())
	}
	closeBorrowers(other)
	unlend(other, elsewhere)
	borrowers.Lock()
	defer borrowers.Unlock()
	if len(borrowers.m) != 0 {
		t.Fatalf("left over: %v", borrowers.m)
	}
}

// A WriteControl racing Close never reaches the device once Close has
// begun shutting it down.
func TestCDCWriteAfterCloseNeverTransfers(t *testing.T) {
	for range 50 {
		link, dev, _ := openFake(t, true)
		done := make(chan struct{})
		go func() {
			defer close(done)
			for link.WriteControl([]byte{0x01, 0x05, 0x00, 0x00, 0x00, 0x00}) == nil {
			}
		}()
		link.Close()
		<-done
		dev.mu.Lock()
		late := dev.lateCalls
		dev.mu.Unlock()
		if late != 0 {
			t.Fatalf("%d control transfers after release", late)
		}
	}
}
