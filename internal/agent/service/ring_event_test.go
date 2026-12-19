package service

import (
	"testing"
	"time"

	"github.com/f0rmatting/haobot/internal/agent/modem"
)

// TestRingingEventAnswerAt: the ringing event says when the assistant will
// pick up, so the phone's call screen can stop ringing then.
func TestRingingEventAnswerAt(t *testing.T) {
	events := make(chan CallEvent, 4)
	svc, _, fake, _ := healthService(t, Options{
		Assistant: waitingAssistant{delay: 20 * time.Second},
		OnCall:    func(e CallEvent) { events <- e },
	})
	fake.ring(modem.Call{ID: 7, Incoming: true, State: modem.CallIncoming, Number: "13800001001"})
	select {
	case e := <-events:
		want := svc.Snapshot().Assistant.AnswerAt
		if e.Kind != CallEventRinging || want.IsZero() || !e.AnswerAt.Equal(want) {
			t.Fatalf("%s event: AnswerAt %v, want %v", e.Kind, e.AnswerAt, want)
		}
		if wait := time.Until(e.AnswerAt); wait < 15*time.Second || wait > 20*time.Second {
			t.Fatalf("assistant picks up in %v", wait)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no ringing event")
	}
}

func TestRingingEventWithoutAssistant(t *testing.T) {
	events := make(chan CallEvent, 4)
	_, _, fake, _ := healthService(t, Options{OnCall: func(e CallEvent) { events <- e }})
	fake.ring(modem.Call{ID: 7, Incoming: true, State: modem.CallIncoming, Number: "13800001001"})
	select {
	case e := <-events:
		if e.Kind != CallEventRinging || !e.AnswerAt.IsZero() {
			t.Fatalf("%s event: AnswerAt %v, want none", e.Kind, e.AnswerAt)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no ringing event")
	}
}
