package service

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/f0rmatting/haobot/internal/agent/modem"
	"github.com/f0rmatting/haobot/internal/agent/pcm"
	"github.com/f0rmatting/haobot/internal/agent/transport"
)

var errNoCallHold = errors.New("当前线路不支持呼叫等待或保持")

// holdLine returns the session's CallHoldLine, if supported. Session goroutine.
func (s *Service) holdLine(m *modem.Modem) (CallHoldLine, error) {
	if hl, ok := s.line(m).(CallHoldLine); ok {
		return hl, nil
	}
	return nil, errNoCallHold
}

// ringingTarget returns the ringing/waiting call targeted by ctx, or the lone
// ringing call when ctx carries no CallTarget. Session goroutine.
func (s *Service) ringingTarget(ctx context.Context) *trackedCall {
	if _, scoped := ctx.Value(targetKey{}).(CallTarget); scoped {
		for _, t := range s.calls.tracked {
			if t.identified && s.allowed(ctx, t, "ringing") {
				return t
			}
		}
		return nil
	}
	return s.ringingCall()
}

// AnswerCall picks up the targeted ringing/waiting call. When another call is
// present on the same line, holdOthers puts it on hold instead of hanging up.
func (s *Service) AnswerCall(ctx context.Context, holdOthers bool) error {
	return s.doPickup(ctx, func(ctx context.Context, m *modem.Modem) error {
		t := s.ringingTarget(ctx)
		if t == nil {
			return errors.New("没有正在响铃的来电")
		}
		t.aiAt = time.Time{}
		s.enableVoice(ctx, m)
		if len(s.calls.tracked) == 1 {
			if err := s.line(m).Answer(ctx); err != nil { // handoff: host voice, see host_voice.go
				s.log.Warn("接听失败", "error", err)
				return friendly(err)
			}
		} else {
			hl, err := s.holdLine(m)
			if err != nil {
				return err
			}
			for _, other := range s.calls.tracked {
				if other == t {
					continue
				}
				if other.byAI {
					s.audioMu.Lock()
					ai := s.ai
					if ai != nil && ai.generation == other.info.Generation {
						s.ai = nil
					}
					s.audioMu.Unlock()
					if ai != nil && ai.generation == other.info.Generation {
						s.endAssistant(ai)
					}
					other.byAI = false
					if holdOthers {
						other.info.Owner = target(ctx)
					}
				}
			}
			if err := hl.AnswerCall(ctx, t.info.ID, holdOthers); err != nil {
				s.log.Warn("接听等待来电失败", "error", err)
				return friendly(err)
			}
		}
		t.pickup = true
		t.info.Owner = target(ctx)
		return s.updateCalls(ctx, m)
	})
}

// Hold puts the targeted (or active/held) call on hold or resumes it.
func (s *Service) Hold(ctx context.Context, held bool) error {
	return s.Do(ctx, func(ctx context.Context, m *modem.Modem) error {
		if err := s.refreshTarget(ctx, m); err != nil {
			return err
		}
		_, scoped := ctx.Value(targetKey{}).(CallTarget)
		var t *trackedCall
		for _, v := range s.calls.tracked {
			if scoped {
				if s.allowed(ctx, v, "owned") {
					t = v
					break
				}
			} else if (held && v.info.State == modem.CallActive) || (!held && v.info.State == modem.CallHeld) {
				t = v
				break
			}
		}
		if t == nil {
			return errStaleCall
		}
		hl, err := s.holdLine(m)
		if err != nil {
			return err
		}
		if err := hl.HoldCall(ctx, t.info.ID, held); err != nil {
			return friendly(err)
		}
		return s.updateCalls(ctx, m)
	})
}

// mediaTarget picks which tracked call owns the audio bridge and media target.
// Session goroutine.
func (s *Service) mediaTarget() *trackedCall {
	for _, t := range s.calls.tracked {
		if t.info.State == modem.CallActive {
			return t
		}
	}
	if len(s.calls.tracked) == 1 {
		for _, t := range s.calls.tracked {
			if t.info.State != modem.CallHeld {
				return t
			}
		}
	}
	return nil
}

// openCallAudio opens the audio port for call t (or the line's default port).
func (s *Service) openCallAudio(t *trackedCall) (io.ReadWriteCloser, error) {
	if s.host != nil {
		if opener, ok := s.host.(CallAudioOpener); ok && t != nil {
			return opener.OpenCallAudio(t.info.ID)
		}
		return s.host.OpenAudio()
	}
	if s.opts.OpenAudio != nil {
		return s.opts.OpenAudio()
	}
	return transport.OpenAudio(s.opts.Transport, s.port)
}

// startAudioFor opens or switches the audio bridge to call t, reusing t.rec
// when resuming a held call.
func (s *Service) startAudioFor(ctx context.Context, m *modem.Modem, t *trackedCall) {
	if _, early := s.host.(progressLine); early && t == nil {
		// Even if SDP won the race with Dial, wait for an answered call
		// before opening a two-way bridge. Progress is receive-only.
		return
	}
	s.audioMu.Lock()
	b := s.audio
	s.audioMu.Unlock()
	if b != nil {
		if t != nil && b.generation != "" && b.generation != t.info.Generation {
			s.detachAudio(ctx)
		} else {
			if t != nil {
				s.claimRecordingFor(t)
			} else {
				s.claimRecording()
			}
			return
		}
	}
	s.enableVoice(ctx, m)
	port, err := s.openCallAudio(t)
	if err != nil && s.hostAudioLater() { // handoff: host voice, see host_voice.go
		return
	}
	if err != nil {
		s.update(func(snap *Snapshot) {
			snap.Audio = AudioState{Error: "无法打开通话音频口：" + err.Error(), Listeners: snap.Audio.Listeners}
		})
		s.note(ctx, "warn", "无法打开通话音频口："+err.Error())
		return
	}
	rate := s.audioRate() // handoff: see audio_rate.go
	frame := pcm.FrameBytes(rate)
	nb := &audioBridge{
		port: newPacedPort(port, frame), rate: rate, frame: frame,
		done: make(chan struct{}), up: make(chan []byte, uplinkQueue), monitor: make(chan []byte, uplinkQueue),
	}
	nb.stats.Started = time.Now()
	if t != nil {
		nb.generation = t.info.Generation
	}
	if s.opts.RecordingDir != "" && s.opts.KeepRecording != nil {
		if t != nil {
			if t.rec == nil {
				t.rec = newRecorder(rate)
			}
			nb.rec = t.rec
			nb.recordID, nb.byAI = t.info.RecordID, t.byAI
		} else {
			nb.rec = newRecorder(rate)
			for _, v := range s.calls.tracked {
				if v.info.State == modem.CallActive {
					if v.rec == nil {
						v.rec = nb.rec
					}
					nb.generation = v.info.Generation
					nb.rec = v.rec
					nb.recordID, nb.byAI = v.info.RecordID, v.byAI
					break
				}
			}
		}
	}
	if dir := s.opts.AudioDebugDir; dir != "" {
		stamp := time.Now().Format("20060102-150405")
		nb.rxFile, _ = os.Create(filepath.Join(dir, "call-"+stamp+"-rx.pcm"))
		nb.txFile, _ = os.Create(filepath.Join(dir, "call-"+stamp+"-tx.pcm"))
		s.note(ctx, "info", fmt.Sprintf("正在录制通话音频诊断文件（%d Hz）：%s", rate, filepath.Join(dir, "call-"+stamp+"-*.pcm")))
	}
	s.audioMu.Lock()
	s.audio = nb
	s.audioMu.Unlock()
	s.update(func(snap *Snapshot) { snap.Audio.Active, snap.Audio.Error, snap.Audio.Rate = true, "", rate })
	go s.pumpAudio(nb)
	go s.paceUplink(nb)
}

// detachAudio stops the running audio bridge without saving its recorder, so
// a held call can resume recording onto the same recorder later.
func (s *Service) detachAudio(ctx context.Context) {
	s.audioMu.Lock()
	b, ai := s.audio, s.ai
	s.audio = nil
	s.audioMu.Unlock()
	if ai != nil {
		s.endAssistant(ai)
	}
	if b != nil {
		close(b.done)
		b.port.Close()
		for _, f := range []*os.File{b.rxFile, b.txFile} {
			if f != nil {
				f.Close()
			}
		}
		s.noteAudioStats(ctx, b)
		s.update(func(snap *Snapshot) { snap.Audio.Active = false })
	}
}
