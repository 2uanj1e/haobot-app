package store

import (
	"testing"
	"time"
)

func TestManualCallbacksOnly(t *testing.T) {
	s := openTest(t)
	ctx := t.Context()
	for _, n := range []string{"101", "102"} {
		c, err := s.StartCall(ctx, CallRecord{Direction: DirectionIn, Status: CallRejected, StartedAt: time.Now(), Number: n})
		if err != nil {
			t.Fatal(err)
		}
		if n == "101" {
			if err := s.SetCallHandler(ctx, c.ID, "rule"); err != nil {
				t.Fatal(err)
			}
		}
	}
	rows, err := s.CallbackCandidates(ctx, time.Time{})
	if err != nil || len(rows) != 1 || rows[0].Number != "102" {
		t.Fatal("automatic rejection in callbacks")
	}
}
