package service

// handoff: host voice, a line on which the host registers IMS itself over
// the module's ims data connection instead of the module's own VoLTE. See
// docs/superpowers/specs/2026-12-20-host-ims-design.md.

import (
	"context"
	"errors"
	"fmt"
	"io"
	"sync/atomic"
	"time"

	"github.com/f0rmatting/haobot/internal/agent/modem"
	"github.com/f0rmatting/haobot/internal/agent/pdu"
	"github.com/f0rmatting/haobot/internal/agent/transport"
)

// VoiceLine places and takes calls.
type VoiceLine interface {
	Calls(ctx context.Context) ([]modem.Call, error)
	Dial(ctx context.Context, number string) error
	Answer(ctx context.Context) error
	Hangup(ctx context.Context) error
	SendDTMF(ctx context.Context, key string) error
}

// CallHoldLine is an optional extension of VoiceLine for call waiting and
// call hold.
type CallHoldLine interface {
	AnswerCall(ctx context.Context, id int, holdOthers bool) error
	HangupCall(ctx context.Context, id int) error
	HoldCall(ctx context.Context, id int, held bool) error
}

// CallAudioOpener is an optional extension of HostVoice to open a specific
// call's audio without closing the underlying stream when detached.
type CallAudioOpener interface {
	OpenCallAudio(id int) (io.ReadWriteCloser, error)
}

// HostVoice is a line the host runs itself.
type HostVoice interface {
	VoiceLine
	// Changes signals that State or the calls changed. Signals coalesce.
	Changes() <-chan struct{}
	// SendSMS sends one short message, or one part of a long one, given as
	// its SMS-SUBMIT TPDU, and returns once the network has it or will not
	// take it. Called on any goroutine.
	SendSMS(ctx context.Context, tpdu []byte) error
	// AudioRate is the sample rate of OpenAudio, the same for every call.
	AudioRate() int
	// OpenAudio is the current call's voice: 16-bit PCM, 20 ms frames.
	OpenAudio() (io.ReadWriteCloser, error)
	State() HostVoiceState
	// Close stops the line. Called on the session goroutine, so Do gets
	// nowhere meanwhile: m is there for what the line still needs of the
	// modem. It leaves the module's VoLTE setting as it is.
	Close(ctx context.Context, m *modem.Modem) error
}

// HostVoiceState is a host voice line's registration.
type HostVoiceState struct {
	Registered bool      `json:"registered"`
	Error      string    `json:"error,omitempty"`
	Since      time.Time `json:"since"`
	// Registrations counts registrations and refreshes that succeeded.
	Registrations int `json:"registrations"`
	// BytesIn and BytesOut count the IP packets on the ims connection.
	BytesIn  uint64 `json:"bytesIn"`
	BytesOut uint64 `json:"bytesOut"`
	// Rate is the line's AudioRate; the session fills it in.
	Rate int `json:"-"`
}

// HostVoiceEnv is what a host voice line gets from the session.
type HostVoiceEnv struct {
	Transport transport.Config
	Choice    VoiceChoice // which way the device's calls should go
	Port      io.ReadWriteCloser
	Modem     *modem.Modem // only while the factory runs
	// Do runs fn with the modem on the session goroutine.
	Do   func(ctx context.Context, fn func(context.Context, *modem.Modem) error) error
	Note func(level, msg string)
	// SMS keeps a short message the line got over IMS, given as the hex PDU
	// the module lists its own in. After an error the message is not kept.
	SMS func(ctx context.Context, pdu string) error
}

// HostVoiceFactory makes the host voice line of a session, or puts the
// module back to its own calls, as env.Choice says. It runs on the session
// goroutine and must return quickly; (nil, nil) means the module keeps its
// own calls. ErrHostVoiceRebooting means it rebooted the module: the
// session ends quietly, the way a reboot of the health checks does.
type HostVoiceFactory func(ctx context.Context, env HostVoiceEnv) (HostVoice, error)

// ErrHostVoiceRebooting: the factory rebooted the module to switch it.
var ErrHostVoiceRebooting = errors.New("切换通话方式，模组正在重启")

// line is where calls go: the host voice line when the session has one,
// else the module. Session goroutine only.
func (s *Service) line(m *modem.Modem) VoiceLine {
	if s.host != nil {
		return s.host
	}
	return m
}

// startHostVoice asks the factory for the session's host voice line and
// returns the channel of its changes, nil without one, or errRestarting
// when the factory rebooted the module. Session goroutine.
func (s *Service) startHostVoice(ctx context.Context, m *modem.Modem, port io.ReadWriteCloser) (<-chan struct{}, error) {
	s.host = nil
	choice, err := s.voiceChoice(ctx)
	voice := VoiceState{Choice: choice, Known: err == nil}
	defer func() { s.update(func(snap *Snapshot) { snap.Voice = voice }) }()
	if err != nil {
		voice.Problem = "读不到这张卡的通话方式：" + err.Error()
		s.note(ctx, "warn", voice.Problem)
		return nil, nil
	}
	s.update(func(snap *Snapshot) { snap.Voice = voice })
	if s.opts.HostVoice == nil {
		return nil, nil
	}
	// The last warning: why there is no line, when the factory gives none.
	// The line it gives warns from goroutines of its own.
	var warned atomic.Value
	hv, err := s.opts.HostVoice(ctx, HostVoiceEnv{
		Transport: s.opts.Transport, Choice: choice, Port: port, Modem: m, Do: s.Do,
		Note: func(level, msg string) {
			if level == "warn" {
				warned.Store(msg)
			}
			s.note(context.WithoutCancel(ctx), level, msg)
		},
		SMS: func(smsCtx context.Context, raw string) error { return s.hostSMS(smsCtx, ctx, raw) },
	})
	switch {
	case errors.Is(err, ErrHostVoiceRebooting):
		return nil, errRestarting
	case err != nil && !choice.Host:
		voice.Problem = err.Error()
		s.note(ctx, "warn", "没有切回模组通话（"+err.Error()+"）")
		return nil, nil
	case err != nil:
		voice.Problem = err.Error()
		s.note(ctx, "warn", "主机通话没有启用（"+err.Error()+"），继续用模块通话")
		return nil, nil
	case hv == nil:
		voice.Problem, _ = warned.Load().(string)
		return nil, nil
	}
	voice.Module = ModuleIMSOff // or there would be no line
	s.host = hv
	s.refreshHostState()
	return hv.Changes(), nil
}

// hostSMS keeps an SMS of the host line. It runs on the line's goroutines,
// not the session's, so an SMS never waits for the modem, and one that comes
// as the session ends is kept too; run is the service's own context, which
// has ended by then if the program is stopping. A disabled device's are kept
// as well: there is no storage they could wait in.
func (s *Service) hostSMS(ctx, run context.Context, raw string) error {
	now := time.Now()
	// The two kinds that are not for the user, which the module's firmware
	// is there to handle on its own path. The log keeps the PDU.
	if seg, err := pdu.Decode(raw); err == nil {
		switch {
		case seg.PID == pdu.PIDSilent:
			s.note(ctx, "info", fmt.Sprintf("已忽略来自 %s 的静默短信（发信方要求不提示）；原始 PDU：%s", seg.Sender, raw))
			return nil
		case seg.PID == pdu.PIDSIMData && seg.Binary:
			s.note(ctx, "warn", fmt.Sprintf("收到来自 %s、给 SIM 卡本身的数据短信，主机通话时还不会转给卡；原始 PDU：%s", seg.Sender, raw))
			return nil
		}
	}
	if _, err := s.keepPDU(ctx, raw, "IMS 短信", now); err != nil {
		return err
	}
	if run.Err() != nil {
		// Notifications have stopped: after the restart the first sync, of
		// any module, makes it a message and announces it.
		return nil
	}
	if err := s.assemble(ctx, now); err != nil {
		s.log.Warn("assemble host SMS", "error", err) // stored: the next sync does it
	}
	return nil
}

// refreshHostState copies the line's registration into the snapshot.
func (s *Service) refreshHostState() {
	var st *HostVoiceState
	if s.host != nil {
		v := s.host.State()
		v.Rate = s.host.AudioRate()
		st = &v
	}
	s.update(func(snap *Snapshot) { snap.HostVoice = st })
}

// stopHostVoice closes the line as the session ends: the line deregisters
// and stops the ims connection. Session goroutine.
func (s *Service) stopHostVoice(ctx context.Context, m *modem.Modem) {
	hv := s.host
	if hv == nil {
		return
	}
	s.host = nil
	// Deregistering takes at most 7 s and stopping the connection at most
	// 12 s.
	cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 20*time.Second)
	defer cancel()
	if err := hv.Close(cctx, m); err != nil {
		s.log.Warn("host voice close", "error", err)
	}
	s.update(func(snap *Snapshot) { snap.HostVoice = nil })
}

// hostAudioLater reports that the host line has no call audio yet because
// no call is answered: it starts with the answer, so this is no error.
func (s *Service) hostAudioLater() bool {
	if s.host == nil {
		return false
	}
	for _, t := range s.calls.tracked {
		if t.info.State == modem.CallActive {
			return false
		}
	}
	return true
}
