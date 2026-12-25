package qmi_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/damonto/wwan-go/qcom"

	"github.com/f0rmatting/haobot/internal/agent/qmi"
	"github.com/f0rmatting/haobot/internal/agent/qmi/qmitest"
)

var testISIM = qmi.ISIM{
	IMPI:   "8613800001001@gd.ims.example.org",
	Domain: "gd.ims.example.org",
	IMPUs:  []string{"sip:+8613800001001@gd.ims.example.org", "tel:+8613800001001"},
}

func readISIM(t *testing.T, port *qmitest.Port) (qmi.ISIM, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	id, err := qmi.ReadISIM(ctx, port)
	if n := port.OpenClients(); n != 0 {
		t.Fatalf("%d client ids still held", n)
	}
	return id, err
}

func TestReadISIM(t *testing.T) {
	port := qmitest.NewPort(accept)
	defer port.Close()
	port.SetCard(qmitest.Card{ISIM: &testISIM})
	id, err := readISIM(t, port)
	if err != nil {
		t.Fatal(err)
	}
	if id.IMPI != testISIM.IMPI || id.Domain != testISIM.Domain || !slices.Equal(id.IMPUs, testISIM.IMPUs) {
		t.Fatalf("ISIM = %+v", id)
	}
	// Reads only: file attributes, transparent and record reads.
	for _, r := range port.Requests() {
		if r.Service == 0x0B && r.ID != 0x0020 && r.ID != 0x0021 && r.ID != 0x0024 {
			t.Fatalf("UIM message %#x", r.ID)
		}
	}
	// The port goes on to carry data.
	s := start(t, port)
	stop(t, s)
}

func TestReadISIMBlankFiles(t *testing.T) {
	port := qmitest.NewPort(accept)
	defer port.Close()
	port.SetCard(qmitest.Card{ISIM: &qmi.ISIM{}})
	id, err := readISIM(t, port)
	if err != nil || id.IMPI != "" || id.Domain != "" || len(id.IMPUs) != 0 {
		t.Fatalf("ISIM = %+v, %v", id, err)
	}
}

func TestReadISIMAbsent(t *testing.T) {
	port := qmitest.NewPort(accept)
	defer port.Close()
	port.SetCard(qmitest.Card{})
	if _, err := readISIM(t, port); !errors.Is(err, qmi.ErrNoISIM) {
		t.Fatalf("err = %v", err)
	}
}

// A module that cannot open the ISIM is not a card without one.
func TestReadISIMRefused(t *testing.T) {
	for _, code := range []qcom.QMIError{qcom.QMIErrorAccessDenied, qcom.QMIErrorSessionInvalid, qcom.QMIErrorInvalidArgument} {
		port := qmitest.NewPort(accept)
		port.SetCard(qmitest.Card{ISIM: &testISIM, Refuse: code})
		_, err := readISIM(t, port)
		port.Close()
		if err == nil || errors.Is(err, qmi.ErrNoISIM) || !strings.Contains(err.Error(), "私有身份") {
			t.Fatalf("%v: err = %v", code, err)
		}
		if strings.Contains(err.Error(), "13800001001") {
			t.Fatalf("error names the subscriber: %v", err)
		}
		if !strings.Contains(err.Error(), code.Error()) {
			t.Fatalf("error hides the module's answer %q: %v", code, err)
		}
		// One try, in the ISIM's own session: no other session could name
		// the ISIM's file.
		tries := 0
		for _, r := range port.Requests() {
			if session, _ := r.TLV(0x01); r.Service == 0x0B && len(session) > 0 && session[0] != 0 {
				if tries++; session[0] != 4 {
					t.Fatalf("session %d", session[0])
				}
			}
		}
		if tries != 1 {
			t.Fatalf("%d tries", tries)
		}
	}
	port := qmitest.NewPort(accept) // no UIM service at all
	defer port.Close()
	if _, err := readISIM(t, port); err == nil || errors.Is(err, qmi.ErrNoISIM) {
		t.Fatalf("no UIM: err = %v", err)
	}
}

// One record the card's issuer wrote in its own way hides neither the ISIM
// nor its absence, and a spare public identity spoils no other.
func TestReadISIMOddRecords(t *testing.T) {
	dir := [][]byte{
		{0x61, 0xFF, 0xFF},
		append([]byte{0x61, 0x10, 0x4F, 0x07, 0xA0, 0x00, 0x00, 0x00, 0x87, 0x10, 0x02}, 0x5F, 0x50, 0x02, 'x', 'y'),
	}
	port := qmitest.NewPort(accept)
	defer port.Close()
	port.SetCard(qmitest.Card{ISIM: &testISIM, Dir: dir, IMPU: [][]byte{{0x80}}})
	id, err := readISIM(t, port)
	if err != nil || id.IMPI != testISIM.IMPI || !slices.Equal(id.IMPUs, testISIM.IMPUs) || id.Skipped != 1 {
		t.Fatalf("ISIM = %+v, %v", id, err)
	}
	port.SetCard(qmitest.Card{Dir: dir})
	if _, err := readISIM(t, port); !errors.Is(err, qmi.ErrNoISIM) || !strings.Contains(err.Error(), "3 个别的应用") {
		t.Fatalf("err = %v", err)
	}
	// Only unreadable public identities, or an ISIM's record cut short: not
	// a card without an ISIM.
	port.SetCard(qmitest.Card{ISIM: &qmi.ISIM{IMPI: testISIM.IMPI}, IMPU: [][]byte{{0x80}}})
	if _, err := readISIM(t, port); err == nil || !strings.Contains(err.Error(), "公有身份看不懂") {
		t.Fatalf("err = %v", err)
	}
	port.SetCard(qmitest.Card{Dir: [][]byte{{0x61, 0x09, 0x4F, 0x30, 0xA0, 0x00, 0x00, 0x00, 0x87, 0x10, 0x04}}})
	if _, err := readISIM(t, port); err == nil || errors.Is(err, qmi.ErrNoISIM) {
		t.Fatalf("err = %v", err)
	}
}

// slowLink lets each ReadControl linger after it is over and counts the
// ones still running.
type slowLink struct {
	*qmitest.Port
	reading atomic.Int32
	drop    bool // CTL Release Client ID gets no answer
	mute    bool // CTL Get Client ID gets none, and goes unseen by the test's module
}

func (l *slowLink) ReadControl(ctx context.Context) ([]byte, error) {
	l.reading.Add(1)
	defer l.reading.Add(-1)
	b, err := l.Port.ReadControl(ctx)
	if err != nil {
		time.Sleep(50 * time.Millisecond)
	}
	return b, err
}

func (l *slowLink) WriteControl(b []byte) error {
	if len(b) > 9 && b[4] == 0 && (l.drop && b[8] == 0x23 || l.mute && b[8] == 0x22) {
		return nil
	}
	return l.Port.WriteControl(b)
}

// Nothing of the ISIM's client may be left reading once ReadISIM returns:
// it would take StartData's first answer.
func TestReadISIMLeavesNoReader(t *testing.T) {
	l := &slowLink{Port: qmitest.NewPort(accept)}
	defer l.Close()
	l.SetCard(qmitest.Card{ISIM: &testISIM})
	if _, err := qmi.ReadISIM(context.Background(), l); err != nil {
		t.Fatal(err)
	}
	if n := l.reading.Load(); n != 0 {
		t.Fatalf("%d reads still running", n)
	}
}

// A client id the module kept is reported next to what was read. It takes
// wwan-go's 5 s to give up on the release.
func TestReadISIMClientNotReleased(t *testing.T) {
	l := &slowLink{Port: qmitest.NewPort(accept), drop: true}
	defer l.Close()
	l.SetCard(qmitest.Card{ISIM: &testISIM})
	id, err := qmi.ReadISIM(context.Background(), l)
	if err != nil || id.IMPI != testISIM.IMPI {
		t.Fatalf("ISIM = %+v, %v", id, err)
	}
	if id.Unreleased == nil || l.OpenClients() != 1 {
		t.Fatalf("unreleased %v, %d clients", id.Unreleased, l.OpenClients())
	}
}

// Without an answer to Get Client ID nobody knows whether the module gave
// one out: say so. It takes wwan-go's 10 s to give up on it.
func TestReadISIMClientUncertain(t *testing.T) {
	t.Parallel()
	l := &slowLink{Port: qmitest.NewPort(accept), mute: true}
	defer l.Close()
	l.SetCard(qmitest.Card{ISIM: &testISIM})
	if id, err := qmi.ReadISIM(context.Background(), l); err == nil || id.Unreleased == nil {
		t.Fatalf("%+v, %v", id, err)
	}
}

func TestReadISIMSilentPort(t *testing.T) {
	port := qmitest.NewPort(accept)
	defer port.Close()
	port.SetCard(qmitest.Card{ISIM: &testISIM})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := qmi.ReadISIM(ctx, port); err == nil {
		t.Fatal("read with a finished context")
	}
}
