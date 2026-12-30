package service

import (
	"context"
	"encoding/hex"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/warthog618/sms"
	"github.com/warthog618/sms/encoding/tpdu"

	"github.com/f0rmatting/haobot/internal/agent/modem"
	"github.com/f0rmatting/haobot/internal/agent/store"
)

// smsPDUs is a message as a module lists it, one PDU per part.
func smsPDUs(t *testing.T, from, text string, sent time.Time, flash bool) (out []string) {
	t.Helper()
	parts, err := sms.Encode([]byte(text), sms.AsDeliver, sms.From(from))
	if err != nil {
		t.Fatal(err)
	}
	for _, part := range parts {
		part.SCTS = tpdu.Timestamp{Time: sent}
		if flash {
			if part.DCS, err = part.DCS.WithClass(tpdu.MClass0); err != nil {
				t.Fatal(err)
			}
		}
		raw, err := part.MarshalBinary()
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, "00"+strings.ToUpper(hex.EncodeToString(raw)))
	}
	return out
}

// flashRig is a card on the host line that gets SMS and calls.
type flashRig struct {
	*Service
	t    *testing.T
	line *holdLine
	mu   sync.Mutex
	rang []string // the texts of each ringing event, joined
}

func newFlashRig(t *testing.T, o Options) *flashRig {
	r := &flashRig{t: t, line: &holdLine{fakeLine: newFakeLine()}}
	o.OnCall = func(e CallEvent) {
		r.mu.Lock()
		defer r.mu.Unlock()
		if e.Kind == CallEventRinging {
			r.rang = append(r.rang, texts(e.Flash))
		}
	}
	r.Service, _ = voiceReadyService(t, r.line.options(o))
	return r
}

func texts(flash []FlashText) string {
	var out []string
	for _, f := range flash {
		out = append(out, f.Text)
	}
	return strings.Join(out, "|")
}

func (r *flashRig) flash(from, text string) {
	r.t.Helper()
	r.get(smsPDUs(r.t, from, text, time.Now(), true)...)
}

func (r *flashRig) get(pdus ...string) {
	r.t.Helper()
	for _, raw := range pdus {
		if err := r.hostSMS(r.t.Context(), r.t.Context(), raw); err != nil {
			r.t.Fatal(err)
		}
	}
	synctest.Wait()
}

func (r *flashRig) calls(calls ...modem.Call) {
	r.line.set(func(f *fakeLine) { f.calls = calls })
	synctest.Wait()
}

// shown checks the texts of the calls by number, and those of the last ringing event.
func (r *flashRig) shown(what, rang string, want map[string]string) {
	r.t.Helper()
	got := map[string]string{}
	for _, c := range r.Snapshot().Calls {
		got[c.Number] = texts(c.Flash)
	}
	for number, text := range want {
		if have, ok := got[number]; !ok || have != text {
			r.t.Errorf("%s: call from %s shows %q (there: %v), want %q", what, number, have, ok, text)
		}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.rang) == 0 || r.rang[len(r.rang)-1] != rang {
		r.t.Errorf("%s: ringing events said %q, want the last to say %q", what, r.rang, rang)
	}
}

const (
	courier = "13900000002"
	friend  = "13900000003"
	service = "10690000"
)

func ringingCall(id int, number string) modem.Call {
	return modem.Call{ID: id, Incoming: true, State: modem.CallIncoming, Number: number}
}

func activeCall(id int, number string) modem.Call {
	return modem.Call{ID: id, Incoming: true, State: modem.CallActive, Number: number}
}

// The usual ones: a text before the call is in its ringing event, one while it
// rings shows at once, and both stay for as long as the call does.
func TestFlashWithCall(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newFlashRig(t, Options{})
		r.flash(service, "快递到楼下了")
		time.Sleep(4 * time.Second)
		r.calls(ringingCall(1, courier))
		r.shown("before the call", "快递到楼下了", map[string]string{courier: "快递到楼下了"})

		before := time.Now()
		r.flash("+86"+courier, "请接一下")
		if waited := time.Since(before); waited != 0 {
			t.Errorf("took %v", waited)
		}
		r.shown("while ringing", "快递到楼下了", map[string]string{courier: "快递到楼下了|请接一下"})

		r.calls(activeCall(1, courier))
		time.Sleep(5 * time.Minute)
		r.shown("long after", "快递到楼下了", map[string]string{courier: "快递到楼下了|请接一下"})

		// It is kept and announced like any SMS.
		if _, n, err := r.store.ListMessages(t.Context(), store.Filter{}, 10, 0); err != nil || n != 2 {
			t.Errorf("%d messages, %v, want 2", n, err)
		}

		r.calls()
		time.Sleep(time.Second)
		r.calls(ringingCall(2, friend))
		r.shown("the next caller", "", map[string]string{friend: ""})
	})
}

func TestFlashNotShown(t *testing.T) {
	for _, tc := range []struct {
		name string
		do   func(*flashRig)
	}{
		{"an ordinary SMS", func(r *flashRig) { r.get(smsPDUs(r.t, service, "普通短信", time.Now(), false)...) }},
		{"a minute before", func(r *flashRig) { r.flash(service, "早就发了"); time.Sleep(flashWindow + time.Second) }},
		{"delivered late", func(r *flashRig) {
			r.get(smsPDUs(r.t, service, "昨天的", time.Now().Add(-flashLate-time.Minute), true)...)
		}},
		{"half of it", func(r *flashRig) {
			r.get(smsPDUs(r.t, service, strings.Repeat("长闪信。", 30), time.Now(), true)[1:]...)
		}},
		{"a missed call's", func(r *flashRig) {
			r.flash(service, "上一通的")
			r.calls(ringingCall(1, courier))
			r.calls()
		}},
		{"one of a call over before its number came", func(r *flashRig) {
			r.flash(service, "上一通的")
			r.calls(ringingCall(1, ""))
			r.calls()
		}},
		{"a rejected call's", func(r *flashRig) {
			r.flash(service, "推销")
			r.calls(ringingCall(1, "10086"))
			r.calls()
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				r := newFlashRig(t, Options{Screen: func(_ context.Context, _, number string) bool { return number == "10086" }})
				tc.do(r)
				time.Sleep(time.Second)
				r.calls(ringingCall(7, friend))
				r.shown(tc.name, "", map[string]string{friend: ""})
			})
		})
	}
}

// A long one is shown once all of it is there, in whatever order it came.
func TestFlashParts(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newFlashRig(t, Options{})
		long := strings.Repeat("长闪信。", 60)
		parts := smsPDUs(t, service, long, time.Now(), true)
		slices.Reverse(parts)
		r.calls(ringingCall(1, courier))
		r.get(parts[:len(parts)-1]...)
		r.shown("in part", "", map[string]string{courier: ""})
		r.get(parts[len(parts)-1])
		r.get(parts...) // the network sends one again when unsure
		r.shown("whole", "", map[string]string{courier: long})

		r.flash(service, strings.Repeat("字", flashLen+1))
		want := long + "|" + strings.Repeat("字", flashLen) + "…"
		r.shown("a very long one", "", map[string]string{courier: want})
		r.flash(service, "三")
		r.flash(service, "四")
		r.shown("the latest three", "", map[string]string{courier: strings.Repeat("字", flashLen) + "…|三|四"})
	})
}

// One that comes while talking may be about the call that rings next. From the
// one being talked to, it is not.
func TestFlashWhileTalking(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newFlashRig(t, Options{})
		first := activeCall(1, courier)
		r.calls(ringingCall(1, courier))
		r.calls(first)
		time.Sleep(time.Minute)
		r.flash("+86"+courier, "我的定位")
		r.flash(service, "银行来电")
		r.shown("while talking", "", map[string]string{courier: "我的定位|银行来电"})
		time.Sleep(3 * time.Second)
		waiting := ringingCall(2, friend)
		waiting.State = modem.CallWaiting
		r.calls(first, waiting)
		r.shown("another rings", "银行来电", map[string]string{courier: "我的定位", friend: "银行来电"})
		time.Sleep(3 * time.Second)
		r.flash(service, "请尽快接听")
		r.shown("still ringing", "银行来电", map[string]string{courier: "我的定位", friend: "银行来电|请尽快接听"})
	})
}

// One from a caller's own number is for their call, even if another came first.
func TestFlashFromCaller(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newFlashRig(t, Options{})
		r.flash("+86"+friend, "我马上打给你")
		r.calls(ringingCall(1, courier))
		r.shown("another call", "我马上打给你", map[string]string{courier: "我马上打给你"})
		r.calls()
		time.Sleep(10 * time.Second)
		r.calls(ringingCall(2, friend))
		r.shown("the sender", "我马上打给你", map[string]string{friend: "我马上打给你"})
	})
}

// The module's SMS are read between calls only: one sent before the last call
// ended is not about the next.
func TestFlashFromModule(t *testing.T) {
	var mu sync.Mutex
	var rang []string
	o := Options{PollInterval: 20 * time.Millisecond, OnCall: func(e CallEvent) {
		mu.Lock()
		defer mu.Unlock()
		if e.Kind == CallEventRinging {
			rang = append(rang, texts(e.Flash))
		}
	}}
	svc, st, fake, _ := healthService(t, o)
	stored := func(n int) {
		t.Helper()
		waitFor(t, "the SMS", func() bool {
			_, have, err := st.ListMessages(t.Context(), store.Filter{}, 10, 0)
			return err == nil && have == n
		})
	}
	box := func(text string, sent time.Time) {
		pdu := smsPDUs(t, service, text, sent, true)[0]
		fake.set(func(f *healthModem) { f.next++; f.box[f.next] = pdu })
	}
	ring := func(number string) {
		t.Helper()
		fake.ring(ringingCall(1, number))
		waitFor(t, "the call", func() bool { c := svc.Snapshot().Calls; return len(c) == 1 && c[0].Number == number })
	}
	box("快递到楼下了", time.Now())
	stored(1)
	ring(courier)
	box("上一通的", time.Now().Add(-time.Second))
	fake.set(func(f *healthModem) { f.calls = nil })
	waitFor(t, "the end", func() bool { return len(svc.Snapshot().Calls) == 0 })
	stored(2)
	ring(friend)
	mu.Lock()
	defer mu.Unlock()
	if !slices.Equal(rang, []string{"快递到楼下了", ""}) {
		t.Errorf("ringing events said %q", rang)
	}
}

// A text before the owner dials is not about that call.
func TestFlashOutgoing(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newFlashRig(t, Options{})
		r.flash(service, "拨号之前")
		time.Sleep(time.Second)
		r.calls(modem.Call{ID: 1, State: modem.CallAlerting, Number: courier})
		time.Sleep(time.Second)
		r.flash(service, "拨号之后")
		if c := r.Snapshot().Calls; len(c) != 1 || texts(c[0].Flash) != "拨号之后" {
			t.Errorf("calls %+v", c)
		}
	})
}
