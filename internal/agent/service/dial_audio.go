package service

import "github.com/f0rmatting/haobot/internal/agent/modem"

// claimRecording links a recorder started at dial time to the answered call.
// The modem goroutine owns the tracked calls.
func (s *Service) claimRecording() {
	for _, t := range s.calls.tracked {
		if t.info.State == modem.CallActive {
			s.claimRecordingFor(t)
			return
		}
	}
}

func (s *Service) claimRecordingFor(t *trackedCall) {
	if t == nil {
		return
	}
	s.audioMu.Lock()
	defer s.audioMu.Unlock()
	b := s.audio
	if b == nil {
		return
	}
	if b.generation == "" {
		b.generation = t.info.Generation
	}
	if b.rec == nil || b.recordID != 0 {
		return
	}
	if t.info.State == modem.CallActive {
		if t.rec == nil {
			t.rec = b.rec
		}
		b.recordID, b.byAI = t.info.RecordID, t.hadAI
	}
}
