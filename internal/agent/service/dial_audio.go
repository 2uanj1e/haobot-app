package service

import "github.com/f0rmatting/haobot/internal/agent/modem"

// claimRecording links a recorder started at dial time to the answered call.
// The modem goroutine owns the tracked calls.
func (s *Service) claimRecording() {
	s.audioMu.Lock()
	defer s.audioMu.Unlock()
	b := s.audio
	if b == nil || b.rec == nil || b.recordID != 0 {
		return
	}
	for _, t := range s.calls.tracked {
		if t.info.State == modem.CallActive {
			b.recordID, b.byAI = t.info.RecordID, t.byAI
			return
		}
	}
}
