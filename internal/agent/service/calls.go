package service

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/f0rmatting/haobot/internal/agent/modem"
	"github.com/f0rmatting/haobot/internal/agent/pcm"
	"github.com/f0rmatting/haobot/internal/agent/quality"
	"github.com/f0rmatting/haobot/internal/agent/store"
)

// TopicCalls is published when the call log changes.
const TopicCalls = "calls"

const (
	// callPoll is how often AT+CLCC is read while a call is up.
	callPoll = time.Second
	// idleCallPoll reads the call list every that many callPolls while no
	// call is up.
	idleCallPoll = 3
	// audioFrame is 20 ms of 8 kHz 16-bit mono PCM, the AT+QPCMV format. The
	// frames of a host line are twice that, see audioBridge.
	audioFrame = 320
)

// Call events for notifications.
const (
	CallEventRinging = "ringing" // an incoming call started ringing
	CallEventMissed  = "missed"  // it ended unanswered
	CallEventNote    = "note"    // the assistant saved its note
)

// CallEvent is a call worth telling the owner about.
type CallEvent struct {
	Kind       string
	Record     store.CallRecord
	DeviceName string
	Quiet      bool // quiet mode when the ringing notification was screened
	// AnswerAt is when the assistant picks up a ringing call; zero when it
	// will not. Set on ringing events only.
	AnswerAt time.Time
	// Flash is the class 0 SMS that came just before a ringing call.
	Flash []FlashText
}

// callEvent passes the current record of a call to Options.OnCall.
func (s *Service) callEvent(ctx context.Context, kind string, id int64) {
	var answerAt time.Time
	if kind == CallEventRinging {
		answerAt = s.Snapshot().Assistant.AnswerAt
	}
	s.callEventAt(ctx, kind, id, answerAt, nil)
}

func (s *Service) callEventAt(ctx context.Context, kind string, id int64, answerAt time.Time, flash []FlashText) {
	if s.opts.OnCall == nil || id == 0 {
		return
	}
	rec, err := s.store.GetCall(ctx, id)
	if err != nil {
		return
	}
	snap := s.Snapshot()
	e := CallEvent{Kind: kind, Record: rec, DeviceName: snap.Device.Name}
	if kind == CallEventRinging {
		e.AnswerAt, e.Flash = answerAt, flash
	}
	s.opts.OnCall(e)
}

// ErrCallBusy is returned when a call is already in progress.
var ErrCallBusy = errors.New("已经有一通电话在进行中")

// CallInfo is a call in progress, as shown in the UI.
type CallInfo struct {
	QueueRevision         int // incremented when the owner takes over; fences delayed starts
	Queue                 *QueueInfo
	Redial                *RedialInfo
	PickingUp             bool
	Unowned               bool // up, but neither the assistant, a phone nor a page has it
	Generation, Operation string
	Owner                 CallTarget
	ID                    int
	Incoming              bool
	State                 modem.CallState
	Number                string
	StartedAt             time.Time
	AnsweredAt            time.Time
	RecordID              int64
	Codec                 string // handoff: see keepSound
	Rate                  int
	Flash                 []FlashText // handoff: class 0 SMS that came with it, see flash.go
	Quality               CallQuality // handoff: see call_quality.go
}

// AudioState tells the UI whether call audio reaches the browser.
type AudioState struct {
	Active    bool   // the audio port is open and flowing
	Listeners int    // browsers attached
	Error     string // why audio could not start

	Rate int // samples a second: 8000 from a module, 16000 or 48000 from the host line

	// Stream statistics, refreshed once a second during a call.
	RxPerSecond int // bytes from the modem in the last second; twice Rate is right
	MaxGapMs    int
	MicFrames   int64
	FillFrames  int64
}

// trackedCall follows one AT+CLCC call id between polls.
type trackedCall struct {
	handoff            *queueHandoff // private, transient, never included in a snapshot
	greeted            bool          // at most once per actual call, even after re-entering the queue
	queue              *queueSession
	cancelOnArrival    bool
	identified, pickup bool
	info               CallInfo
	superWideband      bool // handoff: what the line last said, see assistantRates
	rejected           bool // hung up here while ringing

	aiAt      time.Time  // when the assistant answers; zero: it will not
	byAI      bool       // the assistant answered and still has it
	hadAI     bool       // the assistant answered, whoever has it now; for the recording
	aiStarted bool       // the assistant was handed the call
	next      CallTarget // who gets the call when a hold ends the assistant, see answerCall
	rec       *recorder  // handoff: kept across hold/resume until the call ends
}

// callState is owned by the goroutine running serve.
type callState struct {
	progress *callProgress
	redial   *redialPlan
	pending  *pendingDial
	tracked  map[int]*trackedCall
	check    bool // poll AT+CLCC at the next chance
	voiceOn  bool // AT+QPCMV is enabled
	// handoff: no dialing or answering before this time, see voice_ready.go
	quietUntil time.Time
	reception  reception // handoff: see call_quality.go
}

// isCallURC reports result codes that mean a call changed.
func isCallURC(urc string) bool {
	for _, prefix := range []string{"RING", "+CRING:", "+CLIP:", "+CCWA:", "NO CARRIER", "BUSY", "NO ANSWER", "+CLCC:", `+QIND: "ccinfo"`} {
		if strings.HasPrefix(urc, prefix) {
			return true
		}
	}
	return false
}

// updateCalls reads AT+CLCC and turns changes into call log entries and
// audio starts and stops.
func (s *Service) updateCalls(ctx context.Context, m *modem.Modem) error {
	calls, err := s.line(m).Calls(ctx) // handoff: host voice, see host_voice.go
	if err != nil {
		return err
	}
	cs := &s.calls
	if cs.tracked == nil {
		cs.tracked = map[int]*trackedCall{}
	}
	cs.check = false
	now := time.Now()
	seen := make(map[int]modem.Call, len(calls))
	for _, c := range calls {
		seen[c.ID] = c
	}
	hadCall := len(cs.tracked) > 0
	for id, t := range cs.tracked {
		if c, ok := seen[id]; ok && sameSlot(t.info, c) {
			continue
		}
		status := store.CallCanceled
		switch {
		case !t.info.AnsweredAt.IsZero():
			status = store.CallCompleted
		case t.info.Incoming && t.rejected:
			status = store.CallRejected
		case t.info.Incoming:
			status = store.CallMissed
		}
		s.store.EndCall(ctx, t.info.RecordID, status, now)
		s.stopQueue(t)
		if !t.identified { // handoff: over before its number came; its SMS go with it, see flash.go
			t.identified = true
			s.matchFlashes(now)
		}
		delete(cs.tracked, id)
		s.audioMu.Lock()
		onThisCall := s.audio != nil && s.audio.generation == t.info.Generation
		wasAudio := s.audio != nil
		s.audioMu.Unlock()
		if wasAudio && (onThisCall || len(cs.tracked) == 0) && (!t.info.Incoming || !t.info.AnsweredAt.IsZero()) {
			s.markVoiceUsed(!t.info.AnsweredAt.IsZero()) // handoff: a call with audio ended, see voice_ready.go
		}
		if onThisCall {
			s.detachAudio(ctx)
		}
		if t.rec != nil && t.info.RecordID != 0 {
			go s.saveCallRecording(context.WithoutCancel(ctx), t.rec, t.info.RecordID, t.hadAI)
		}
		if !s.retryAfter(t.info, len(calls) == 0, now) {
			s.closeGeneration(t.info.Generation)
		}
		if status == store.CallMissed {
			s.callEvent(ctx, CallEventMissed, t.info.RecordID)
		}
		if status == store.CallCompleted && unheard(t) {
			s.noteUnheard(ctx, t, "")
		}
		text := map[string]string{store.CallCompleted: "通话结束", store.CallRejected: "已拒接", store.CallMissed: "未接来电", store.CallCanceled: "未接通"}[status]
		s.note(ctx, "info", text+"："+displayNumber(t.info.Number))
		s.hub.Publish(TopicCalls)
	}
	if hadCall && len(cs.tracked) == 0 {
		s.stopAudio(ctx, m)
		if s.host == nil {
			s.moduleCallsEnded(now) // handoff: see flash.go
		}
	}
	for _, c := range calls {
		t := cs.tracked[c.ID]
		if t == nil {
			t = &trackedCall{info: CallInfo{Generation: newGeneration(), ID: c.ID, Incoming: c.Incoming, Number: c.Number, StartedAt: now}}
			rec := store.CallRecord{DeviceID: s.DeviceID(), Number: c.Number, Direction: store.DirectionOut, Status: store.CallDialing, StartedAt: now}
			if c.Incoming {
				rec.Direction, rec.Status = store.DirectionIn, store.CallRinging
			}
			if saved, err := s.store.StartCall(ctx, rec); err == nil {
				t.info.RecordID = saved.ID
			}
			cs.tracked[c.ID] = t
			if !c.Incoming {
				s.bindDial(t)
				s.note(ctx, "info", "拨出电话："+displayNumber(c.Number))
				s.hub.Publish(TopicCalls)
			}
		}
		t.superWideband = c.SuperWideband
		if c.Incoming {
			if s.identifyCaller(ctx, m, t, c, now, len(calls) == 1) {
				return s.updateCalls(ctx, m)
			}
		} else if t.info.Number == "" {
			t.info.Number = c.Number
		}
		if t.cancelOnArrival && len(calls) == 1 {
			t.cancelOnArrival = false
			if err := s.line(m).Hangup(ctx); err != nil { // handoff: host voice, see host_voice.go
				return friendly(err)
			}
			return s.updateCalls(ctx, m)
		}
		t.info.State = c.State
		if c.State == modem.CallActive && t.info.AnsweredAt.IsZero() {
			t.info.AnsweredAt = now
			s.store.AnswerCall(ctx, t.info.RecordID, now)
			s.hub.Publish(TopicCalls)
		}
		if c.State == modem.CallActive {
			s.keepSound(ctx, t, c) // handoff: see audio_rate.go
		}
		s.judgeLine(ctx, m, t, c, now) // handoff: see call_quality.go
	}

	gap := s.redialGap(ctx, now)
	s.dropPending(now)
	s.matchFlashes(now) // handoff: see flash.go
	active := false
	var forAI *trackedCall
	infos := make([]CallInfo, 0, len(cs.tracked))
	for _, t := range cs.tracked {
		if t.info.Incoming && !t.identified {
			continue
		}
		s.checkQueue(t)
		s.checkAssistant(ctx, t)
		t.info.Flash = s.flashesOf(t.info.Generation)
		t.info.PickingUp = t.pickup && t.info.AnsweredAt.IsZero()
		t.info.Unowned = !t.byAI && !t.info.AnsweredAt.IsZero() && t.info.Owner.Phone == 0 && t.info.Owner.Stream == ""
		infos = append(infos, t.info)
		if t.info.State == modem.CallActive {
			active = true
			if t.byAI && !t.aiStarted {
				forAI = t
			}
		}
	}
	slices.SortFunc(infos, func(a, b CallInfo) int {
		if c := a.StartedAt.Compare(b.StartedAt); c != 0 {
			return c
		}
		return a.ID - b.ID
	})
	if gap != nil {
		infos = append(infos, *gap)
		s.audioMu.Lock()
		prev := s.media.Redial
		s.audioMu.Unlock()
		s.publishMedia(*gap)
		if prev != gap.Redial && gap.Redial.NextAt != nil {
			go s.redialSilence(gap.Generation, gap.Redial.NextAt, s.audioRate())
		}
	}
	mediaCall := s.mediaTarget()
	s.updateProgress(mediaCall)
	if mediaCall != nil && (!mediaCall.info.Incoming || mediaCall.identified) {
		s.publishMedia(mediaCall.info)
	}
	s.update(func(snap *Snapshot) {
		snap.Calls = infos
		if s.ringingCall() == nil {
			snap.Assistant.AnswerAt = time.Time{}
		}
	})
	if active && mediaCall != nil {
		s.startAudioFor(ctx, m, mediaCall)
		if forAI != nil && s.audioRunning() {
			s.startAssistant(ctx, forAI)
		} else if forAI != nil && now.Sub(forAI.info.AnsweredAt) >= assistantAudioWait {
			// Not before this last try to open it: the poll may be a late one.
			s.releaseAssistant(ctx, forAI, CallTarget{})
		}
	} else if gap != nil {
		if gap.Redial.NextAt != nil {
			s.stopAudio(ctx, m)
		}
	} else if len(infos) == 0 {
		s.stopAudio(ctx, m)
	} else if mediaCall == nil {
		s.detachAudio(ctx)
		s.disconnectMedia()
	} else if s.audioRunning() {
		s.claimRecordingFor(mediaCall)
	}
	s.autoAnswer(ctx, m)
	return nil
}

func (s *Service) audioRunning() bool {
	s.audioMu.Lock()
	defer s.audioMu.Unlock()
	return s.audio != nil
}

func displayNumber(n string) string {
	if n == "" {
		return "未知号码"
	}
	return n
}

// canCall checks the device can place or take calls now.
func (s *Service) canCall() error {
	snap := s.Snapshot()
	switch {
	case !snap.Connected:
		return ErrOffline
	case !snap.Device.Enabled:
		return errors.New("这张卡已停用，请先在“SIM 卡”页启用")
	case snap.Modem.SIM != modem.SIMReady:
		return ErrNotReady
	case !snap.Modem.Registered:
		return errors.New("无服务，现在打不了电话")
	}
	return nil
}

// Dial places a call.
func (s *Service) Dial(ctx context.Context, number string) error {
	return s.dial(ctx, number, false)
}

func (s *Service) dial(ctx context.Context, number string, repeat bool) error {
	number, err := modem.CleanNumber(number)
	if err != nil {
		return err
	}
	if repeat && len(strings.TrimPrefix(number, "+")) < 5 {
		return errors.New("短号码请使用普通拨号")
	}
	if err := s.canCall(); err != nil {
		return err
	}
	d, ctx, err := s.reserveDial(ctx, number)
	if err != nil {
		return err
	}
	defer s.finishDial(d)
	// handoff: the modem needs a pause after a call with audio, see voice_ready.go
	if err := s.waitVoiceReady(ctx); err != nil {
		return err
	}
	return s.Do(ctx, func(ctx context.Context, m *modem.Modem) error {
		if err := s.refreshTarget(ctx, m); err != nil {
			return err
		}
		if len(s.calls.tracked) > 0 {
			return ErrCallBusy
		}
		s.enableVoice(ctx, m)
		if ctx.Err() != nil || s.calls.pending != d {
			return context.Canceled
		}
		ctx = context.WithoutCancel(ctx)
		if err := s.line(m).Dial(ctx, number); err != nil { // handoff: host voice, see host_voice.go
			return friendly(err)
		}
		d.accepted, d.acceptedAt = true, time.Now()
		if repeat {
			s.calls.redial = newRedial(d)
		}
		s.startAudioFor(ctx, m, nil) // handoff: service the voice pipe from dial time, see dial_audio.go
		// After ATD succeeded the operation is live even if the immediate poll failed.
		if err := s.updateCalls(ctx, m); err != nil {
			s.calls.check = true
		}
		return nil
	})
}

// Answer picks up the ringing call, holding any other active call.
func (s *Service) Answer(ctx context.Context) error {
	return s.AnswerCall(ctx, true)
}

// Hangup ends the call, or rejects it while it rings.
func (s *Service) Hangup(ctx context.Context) error {
	return s.Do(ctx, s.endTarget)
}

// SendDTMF plays a key tone into the active call.
func (s *Service) SendDTMF(ctx context.Context, key string) error {
	return s.Do(ctx, func(ctx context.Context, m *modem.Modem) error {
		if _, scoped := ctx.Value(targetKey{}).(CallTarget); scoped {
			if err := s.refreshTarget(ctx, m); err != nil {
				return err
			}
			valid := false
			for _, t := range s.calls.tracked {
				if s.allowed(ctx, t, "owned") && t.info.State == modem.CallActive && !t.info.AnsweredAt.IsZero() {
					if t.info.Queue != nil {
						return errQueueBusy
					}
					valid = true
					break
				}
			}
			if !valid {
				return errStaleCall
			}
		}
		return friendly(s.line(m).SendDTMF(ctx, key)) // handoff: host voice, see host_voice.go
	})
}

// Forwarding reads every forwarding reason from the network.
func (s *Service) Forwarding(ctx context.Context) ([]modem.Forwarding, error) {
	var out []modem.Forwarding
	for _, reason := range []int{modem.ForwardAlways, modem.ForwardBusy, modem.ForwardNoReply, modem.ForwardUnreachable} {
		// handoff: one at a time, as the network can be slow and calls through
		// the host wait for each.
		var f modem.Forwarding
		err := s.Do(ctx, func(ctx context.Context, m *modem.Modem) (err error) {
			if f, err = m.QueryForwarding(ctx, reason); err != nil {
				return fmt.Errorf("查询%s失败：%w", modem.ForwardReasons[reason], friendly(err))
			}
			return nil
		})
		if err != nil {
			return out, err
		}
		out = append(out, f)
	}
	return out, nil
}

// SetForwarding changes one forwarding reason.
func (s *Service) SetForwarding(ctx context.Context, reason int, enabled bool, number string) error {
	return s.Do(ctx, func(ctx context.Context, m *modem.Modem) error {
		if err := m.SetForwarding(ctx, reason, enabled, number); err != nil {
			return friendly(err)
		}
		state := "已关闭"
		if enabled {
			state = "已设置为转到 " + number
		}
		s.note(ctx, "info", modem.ForwardReasons[reason]+state)
		return nil
	})
}

// ---- audio ----

const (
	// monitorQueue holds up to 200 ms of the assistant's speech for the owner.
	monitorQueue = 10
	frameTime    = 20 * time.Millisecond
)

// audioStats measure the audio stream, to tell a starved or misaligned
// stream from network trouble.
type audioStats struct {
	Started    time.Time
	RxBytes    int64
	Reads      int64
	OddReads   int64 // reads of odd length: the 16-bit alignment can slip
	MaxGap     time.Duration
	MicFrames  int64 // frames from the browser microphone
	AIFrames   int64 // frames of the assistant's speech
	FillFrames int64 // silence sent because no microphone frame was ready
	Dropped    int64 // microphone frames dropped because the queue was full
	WriteFails int64 // frames the modem did not take in time
	Realigned  int64 // times the 16-bit byte alignment was repaired
	lastRead   time.Time
}

// audioBridge copies call audio between the modem's audio port and the
// browsers listening to it. A pacer writes exactly one frame every 20 ms to
// the modem, microphone audio when there is some and silence otherwise:
// AT+QPCMV expects a steady uplink and its downlink falters without one.
type audioBridge struct {
	greeting   *queueGreeting // guarded by audioMu, separate from microphone frames
	queue      *queueSession  // guarded by audioMu
	port       *pacedPort
	generation string // handoff: call owning this bridge ("" while dialing before CLCC)
	// rate is that of everything here, 8 kHz from a module and 16 or 48 kHz
	// from the host line; a frame is 20 ms of it. It never changes during a
	// call. handoff: whoever is at another rate is converted, see audio_rate.go
	rate, frame int
	toAI        rateChange // used by pumpAudio
	fromAI      rateChange // used by paceUplink
	done        chan struct{}
	up          micQueue // guarded by audioMu, handoff: see mic_queue.go
	// monitor carries the assistant's speech to the browsers, mixed into
	// the caller's audio so the owner hears both sides.
	monitor chan []byte

	echo echoGate // handoff: see echo_gate.go

	// handoff: see call_quality.go
	warning [][]byte      // guarded by audioMu: what the listeners are to hear besides the call
	phone   quality.Meter // guarded by mu
	paced   time.Time     // guarded by mu: when the modem last took a frame

	mu    sync.Mutex
	stats audioStats

	rxFile, txFile *os.File // raw PCM copies when Options.AudioDebugDir is set

	// rec records the call for the call log; recordID and byAI say which
	// call it is and whether the assistant took it (guarded by audioMu).
	rec      *recorder
	recordID int64
	byAI     bool
}

// AudioStream is one browser's end of the call audio.
type AudioStream struct {
	target CallTarget
	done   chan struct{}
	svc    *Service
	frames chan []byte
	rates  streamRates // handoff: see audio_rate.go
}

// Frames delivers 20 ms PCM frames, 16-bit little-endian mono, at the call's
// own rate or the best the client was attached with, whichever is lower.
func (a *AudioStream) Frames() <-chan []byte { return a.frames }

// Write queues a frame of microphone PCM for the call, at 8 kHz or any rate up
// to the client's best.
func (a *AudioStream) Write(voice []byte) error {
	a.svc.audioMu.Lock()
	defer a.svc.audioMu.Unlock()
	b := a.svc.audio
	speaker := a.svc.speaker == a && a.svc.ai == nil
	if b == nil || !speaker || b.queue != nil || a.svc.media.Queue != nil {
		return nil // no call audio yet, another browser holds the mic, or the assistant talks
	}
	b.echo.from(a) // handoff: see echo_gate.go
	full, missing := b.up.add(a.rates.toCall(b.rate, voice))
	now := time.Now()
	b.mu.Lock()
	defer b.mu.Unlock()
	if full {
		b.stats.Dropped++
	}
	// The way here was blocked, and now all comes at once; unless it is the
	// modem that takes nothing.
	if now.Sub(b.paced) > 5*frameTime {
		missing = 0
	}
	b.phone.Add(now, 1, missing)
	return nil
}

// Close detaches the browser.
func (a *AudioStream) Close() {
	s := a.svc
	s.audioMu.Lock()
	defer s.audioMu.Unlock()
	if s.listeners[a] {
		s.dropLocked(a)
		s.publishListeners()
	}
}

// AttachAudio is the in-process, unpaired test/monitor interface.
func (s *Service) AttachAudio() *AudioStream {
	s.audioMu.Lock()
	defer s.audioMu.Unlock()
	var a CallTarget
	if s.ai != nil {
		a.Generation = s.media.Generation
	}
	return s.attachLocked(a, s.ai == nil && s.media.Owner.Phone == 0, pcm.Narrow)
}

func (s *Service) enableVoice(ctx context.Context, m *modem.Modem) {
	if s.calls.voiceOn || s.host != nil { // handoff: host voice, see host_voice.go
		return
	}
	if err := m.SetVoiceOverUSB(ctx, true); err != nil {
		s.update(func(snap *Snapshot) {
			snap.Audio.Error = "模组不支持通过 USB 传输通话声音：" + err.Error()
		})
		return
	}
	s.calls.voiceOn = true
}

func (s *Service) startAudio(ctx context.Context, m *modem.Modem) {
	s.startAudioFor(ctx, m, s.mediaTarget())
}

// pumpAudio reads the audio port and hands whole frames to every listener;
// a slow browser drops frames rather than delaying the others.
func (s *Service) pumpAudio(b *audioBridge) {
	buf := make([]byte, 4096)
	silence := make([]byte, b.frame)
	var pending []byte
	var align aligner
	for {
		n, err := b.port.Read(buf)
		if n > 0 {
			now := time.Now()
			b.mu.Lock()
			st := &b.stats
			if !st.lastRead.IsZero() {
				st.MaxGap = max(st.MaxGap, now.Sub(st.lastRead))
			}
			st.lastRead = now
			st.RxBytes += int64(n)
			st.Reads++
			if n%2 == 1 {
				st.OddReads++
			}
			b.mu.Unlock()
			if b.rxFile != nil {
				b.rxFile.Write(buf[:n])
			}

			pending = append(pending, buf[:n]...)
			for len(pending) >= b.frame {
				// The check looks one byte ahead when that byte is here. Only a
				// module loses bytes.
				if b.frame == audioFrame && len(pending) > audioFrame && align.check(pending) {
					pending = pending[1:]
					b.mu.Lock()
					b.stats.Realigned++
					b.mu.Unlock()
					continue
				}
				frame := make([]byte, b.frame)
				copy(frame, pending)
				pending = pending[b.frame:]
				b.echo.heard(frame) // handoff: see echo_gate.go
				if b.rec != nil {
					b.rec.add(trackDown, frame)
				}
				s.audioMu.Lock()
				if s.audio != b {
					s.audioMu.Unlock()
					return
				}
				if s.ai != nil {
					select {
					case s.ai.in <- b.toAI.convert(b.rate, s.ai.Rates().Hears, frame):
					default:
					}
				}
				if q := b.queue; q != nil {
					// Preserve the live downlink until the recognizer is ready.
					// Never replay minutes of an old queue over the call itself.
					if q.hear(b.toAI.convert(b.rate, plainRate(b.rate), frame), now) {
						frame = silence
					}
				}
				if len(s.listeners) > 0 && !(s.simAudioChoked && now.UnixMilli()%1000 < 500) {
					heard := frame
					select {
					case speech := <-b.monitor:
						heard = append([]byte(nil), frame...)
						mix(heard, speech)
					default:
					}
					if len(b.warning) > 0 { // handoff: see call_quality.go
						heard = append([]byte(nil), heard...)
						mix(heard, b.warning[0])
						b.warning = b.warning[1:]
					}
					for l := range s.listeners {
						select {
						case l.frames <- l.rates.fromCall(b.rate, heard):
						default:
						}
					}
				}
				s.audioMu.Unlock()
			}
		}
		if err != nil {
			select {
			case <-b.done:
			default:
				s.log.Warn("call audio read", "error", err)
			}
			return
		}
	}
}

// aligner repairs the 16-bit sample alignment of the downlink. EC20 now and
// then delivers an odd number of bytes (seen on a real module: once in a
// 15 s call), after which every sample has its bytes split across two and
// speech turns into loud noise. Speech is smooth, so when the next frame is
// clearly smoother read one byte later, for three frames in a row, a byte is
// dropped. Quiet frames carry no evidence and are skipped.
type aligner struct{ misses int }

const (
	alignMinRMS  = 1000 // below this a frame is too quiet to judge
	alignBadAt   = 0.7  // roughness of byte-split audio is about 1
	alignGoodAt  = 0.45 // speech is about 0.1-0.4
	alignConfirm = 3
)

// check reports whether one byte should be dropped before the next frame.
// p holds at least one frame and one byte.
func (a *aligner) check(p []byte) bool {
	now, rms := roughness(p[:audioFrame])
	later, _ := roughness(p[1 : audioFrame+1])
	if rms < alignMinRMS || now <= alignBadAt || later >= alignGoodAt {
		a.misses = 0
		return false
	}
	a.misses++
	if a.misses < alignConfirm {
		return false
	}
	a.misses = 0
	return true
}

// roughness is the mean step between samples relative to the RMS level.
func roughness(frame []byte) (ratio, rms float64) {
	n := len(frame) / 2
	var sum, steps float64
	prev := 0.0
	for i := 0; i < n; i++ {
		v := float64(int16(uint16(frame[2*i]) | uint16(frame[2*i+1])<<8))
		sum += v * v
		if i > 0 {
			steps += math.Abs(v - prev)
		}
		prev = v
	}
	rms = math.Sqrt(sum / float64(n))
	if rms == 0 || n < 2 {
		return 0, rms
	}
	return steps / float64(n-1) / rms, rms
}

// paceUplink writes one frame every 20 ms and publishes the stream's
// statistics once a second.
func (s *Service) paceUplink(b *audioBridge) {
	tick := time.NewTicker(frameTime)
	defer tick.Stop()
	silence := make([]byte, b.frame)
	var lastRx int64
	n := 0
	for {
		select {
		case <-b.done:
			return
		case <-tick.C:
		}
		if !b.port.waitToWrite() {
			return
		}
		frame, mic, speech := silence, false, false
		s.audioMu.Lock()
		if s.audio != b {
			s.audioMu.Unlock()
			return
		}
		ai := s.ai
		blocked := b.queue != nil || s.media.Queue != nil
		g := b.greeting
		greeting := s.greetingFrameLocked(b)
		var voice []byte
		late := 0
		if ai == nil && greeting == nil && !blocked {
			voice, late = b.up.next()
		}
		s.audioMu.Unlock()
		if ai != nil {
			if f := ai.next(); f != nil {
				f = b.fromAI.convert(ai.Rates().Speaks, b.rate, f)
				frame, speech = f, true
				select {
				case b.monitor <- f:
				default:
				}
			}
		} else if greeting != nil {
			frame, speech = greeting, true
		} else if voice != nil {
			frame, mic = b.echo.pass(voice, late), true // handoff: see echo_gate.go
		}
		// A frame the modem does not take in time is skipped; the pacing
		// must go on, since the downlink stalls without an uplink. Only the
		// end of the call stops it.
		written, err := b.port.port.Write(frame)
		if greeting != nil {
			s.greetingWritten(b, g, err == nil && written == len(frame))
		}
		if err != nil && errors.Is(err, io.ErrClosedPipe) {
			return
		}
		if b.txFile != nil && err == nil {
			b.txFile.Write(frame)
		}
		if b.rec != nil && err == nil {
			b.rec.add(trackUp, frame)
		}
		b.mu.Lock()
		if err == nil {
			b.paced = time.Now()
		}
		switch {
		case err != nil:
			b.stats.WriteFails++
		case speech:
			b.stats.AIFrames++
		case mic:
			b.stats.MicFrames++
		default:
			b.stats.FillFrames++
		}
		st := b.stats
		b.mu.Unlock()
		if n++; n%50 == 0 {
			rate := st.RxBytes - lastRx
			lastRx = st.RxBytes
			s.update(func(snap *Snapshot) {
				snap.Audio.RxPerSecond, snap.Audio.MaxGapMs = int(rate), int(st.MaxGap.Milliseconds())
				snap.Audio.MicFrames, snap.Audio.FillFrames = st.MicFrames, st.FillFrames
			})
		}
	}
}

func (s *Service) stopAudio(ctx context.Context, m *modem.Modem) {
	s.stopProgress()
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
		go s.saveRecording(context.WithoutCancel(ctx), b)
	}
	// handoff: voice over USB stays on after a call, see voice_ready.go
	if b != nil {
		s.update(func(snap *Snapshot) { snap.Audio.Active = false })
	}
}

// noteAudioStats logs how the audio stream behaved, the first thing to look
// at when a call sounds wrong.
func (s *Service) noteAudioStats(ctx context.Context, b *audioBridge) {
	b.mu.Lock()
	st := b.stats
	b.mu.Unlock()
	s.audioMu.Lock()
	lumps, most, cut := b.up.lumps, b.up.most, b.up.cut
	s.audioMu.Unlock()
	secs := time.Since(st.Started).Seconds()
	if secs < 1 {
		return
	}
	rate, right := float64(st.RxBytes)/secs, float64(2*b.rate)
	text := fmt.Sprintf("通话音频统计：时长 %.0f 秒；下行平均 %.0f 字节/秒（正常约 %d），共读取 %d 次，奇数长度 %d 次，最长中断 %d 毫秒；上行麦克风 %d 帧，AI 语音 %d 帧，补静音 %d 帧，丢弃 %d 帧，为追上时间剪掉 %d 帧，写入超时 %d 帧，麦克风声音每批平均 %.1f 帧、最多 %d 帧；字节对齐修正 %d 次",
		secs, rate, 2*b.rate, st.Reads, st.OddReads, st.MaxGap.Milliseconds(), st.MicFrames, st.AIFrames, st.FillFrames, st.Dropped, cut, st.WriteFails,
		float64(st.MicFrames+st.Dropped+int64(cut))/float64(max(1, lumps)), most, st.Realigned)
	level := "info"
	if rate < right*0.8 || rate > right*1.2 || st.MaxGap > 200*time.Millisecond || st.WriteFails > 0 {
		level = "warn"
	}
	s.note(ctx, level, text)
}
