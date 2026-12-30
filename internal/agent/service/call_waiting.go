package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/f0rmatting/haobot/internal/agent/modem"
	"github.com/f0rmatting/haobot/internal/agent/pcm"
	"github.com/f0rmatting/haobot/internal/agent/quality"
	"github.com/f0rmatting/haobot/internal/agent/transport"
)

var (
	errNoCallHold = errors.New("当前线路不支持呼叫等待或保持")
	errNotRinging = errors.New("没有正在响铃的来电")
)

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
//
// A phone whose request or reply got lost on the way asks again. It then hears
// that the call is its own, not that nothing rings any more.
func (s *Service) AnswerCall(ctx context.Context, holdOthers bool) error {
	err := s.answerCall(ctx, holdOthers)
	if errors.Is(err, errNotRinging) && target(ctx).Generation != "" {
		_ = s.Do(ctx, func(ctx context.Context, _ *modem.Modem) error {
			a := target(ctx)
			for _, t := range s.calls.tracked {
				if t.pickup && !t.byAI && a.matches(t.info) && a.sameOwner(t.info.Owner) {
					err = nil
				}
			}
			return nil
		})
	}
	return err
}

func (s *Service) answerCall(ctx context.Context, holdOthers bool) error {
	return s.doPickup(ctx, func(ctx context.Context, m *modem.Modem) error {
		t := s.ringingTarget(ctx)
		if t == nil {
			return errNotRinging
		}
		t.aiAt = time.Time{}
		s.enableVoice(ctx, m)
		ctx, cancel := lineOperation(ctx, 20*time.Second)
		defer cancel()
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
				if other != t && other.byAI {
					other.next = target(ctx)
				}
			}
			if err := hl.AnswerCall(ctx, t.info.ID, holdOthers); err != nil {
				s.log.Warn("接听等待来电失败", "error", err)
				return lineError(err) // the assistant goes on, unless checkAssistant finds its call on hold
			}
			// Only now: had it failed, the assistant would have to go on.
			for _, other := range s.calls.tracked {
				if other != t && other.byAI {
					s.releaseAssistant(ctx, other, other.next)
				}
			}
		}
		t.pickup = true
		t.info.Owner = target(ctx)
		return s.updateCalls(ctx, m)
	})
}

// releaseAssistant takes call t from the assistant and gives it to owner; with
// the zero one, a browser can have it. hadAI stays, for the recording. Session
// goroutine.
func (s *Service) releaseAssistant(ctx context.Context, t *trackedCall, owner CallTarget) {
	s.audioMu.Lock()
	ai := s.ai
	s.audioMu.Unlock()
	if ai != nil && ai.generation == t.info.Generation {
		s.endAssistant(ai)
	}
	if unheard(t) {
		more := ""
		if owner.Phone == 0 && owner.Stream == "" {
			more = "。电话没有挂断，可以在网页上接着通话或挂断"
		}
		s.noteUnheard(ctx, t, more)
	}
	t.byAI, t.info.Owner = false, owner
}

// checkAssistant releases a call that the assistant has left, or that is on
// hold, which ends it: the line may agree to a hold only after the answer that
// wanted it was given up. Still marked as the assistant's, the call could be
// neither taken nor ended by anyone. Session goroutine.
func (s *Service) checkAssistant(ctx context.Context, t *trackedCall) {
	if !t.byAI {
		return
	}
	s.audioMu.Lock()
	left := t.aiStarted && (s.ai == nil || s.ai.generation != t.info.Generation)
	s.audioMu.Unlock()
	switch {
	case t.info.State == modem.CallHeld:
		s.releaseAssistant(ctx, t, t.next) // the hold was for its answer
	case left:
		s.releaseAssistant(ctx, t, CallTarget{}) // whoever once tried to answer over it knows nothing of this
	}
}

// assistantAudioWait is how long the assistant's call may be up without its
// audio before the assistant loses it. A module's voice needs up to
// voiceRecovery to work again, so a call that only starts slowly is kept.
const assistantAudioWait = voiceRecovery + 3*time.Second

// unheard reports whether the assistant answered call t and never got its audio.
func unheard(t *trackedCall) bool {
	return t.byAI && !t.aiStarted && !t.info.AnsweredAt.IsZero()
}

// noteUnheard tells the owner of such a call. The assistant itself knows nothing
// of it, and the log has it as answered.
func (s *Service) noteUnheard(ctx context.Context, t *trackedCall, more string) {
	const what = "通话声音打不开，没能和对方说话"
	ctx = context.WithoutCancel(ctx)
	s.note(ctx, "warn", "AI 助手接了 "+displayNumber(t.info.Number)+" 的来电，但"+what+more)
	summary, _ := json.Marshal(map[string]string{"brief": "AI 助手接了电话，但" + what, "error": s.Snapshot().Audio.Error})
	if err := s.saveNote(ctx, t.info.RecordID, "[]", string(summary)); err != nil {
		s.log.Warn("save call note", "error", err)
	}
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
		ctx, cancel := lineOperation(ctx, 10*time.Second)
		defer cancel()
		if err := hl.HoldCall(ctx, t.info.ID, held); err != nil {
			return lineError(err)
		}
		return s.updateCalls(ctx, m)
	})
}

// lineOperation is the context of something the line has begun and cannot take
// back: it goes on when whoever asked for it hangs up the connection, so that
// what the service knows of the calls stays what the network knows. Everything
// else waits for it, so it has a limit.
func lineOperation(ctx context.Context, limit time.Duration) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(ctx), limit)
}

func lineError(err error) error {
	if errors.Is(err, context.DeadlineExceeded) {
		return errors.New("网络没有及时回应，请稍后看通话状态")
	}
	return friendly(err)
}

// mediaTarget picks which tracked call owns the audio bridge and media target.
// Session goroutine.
func (s *Service) mediaTarget() *trackedCall {
	for _, t := range s.calls.tracked {
		if t.info.State == modem.CallActive {
			return t
		}
	}
	// A call that rings here must not take the sound of the one ringing there.
	for _, t := range s.calls.tracked {
		if t.info.State == modem.CallDialing || t.info.State == modem.CallAlerting {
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
	nb.phone.Limits = quality.AMR // handoff: see call_quality.go
	if t != nil {
		nb.generation = t.info.Generation
	}
	if s.opts.RecordingDir != "" && s.opts.KeepRecording != nil {
		if t != nil {
			if t.rec == nil {
				t.rec = newRecorder(rate)
			}
			nb.rec = t.rec
			nb.recordID, nb.byAI = t.info.RecordID, t.hadAI
		} else {
			nb.rec = newRecorder(rate)
			for _, v := range s.calls.tracked {
				if v.info.State == modem.CallActive {
					if v.rec == nil {
						v.rec = nb.rec
					}
					nb.generation = v.info.Generation
					nb.rec = v.rec
					nb.recordID, nb.byAI = v.info.RecordID, v.hadAI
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
