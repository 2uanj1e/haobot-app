package service

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/f0rmatting/haobot/internal/agent/modem"
	"github.com/f0rmatting/haobot/internal/agent/store"
)

// sendTimeout bounds one send through the module, including waiting for the
// modem to be free.
var sendTimeout = 3 * time.Minute

// partTimeout bounds one part through the host: twice as long as the network
// may take to answer, for two ways of addressing it, and its report.
const partTimeout = 2 * time.Minute

// ErrNotReady is returned when the SIM cannot send yet.
var ErrNotReady = errors.New("SIM 卡未就绪，暂时无法发送短信")

// handoff: a module whose own VoLTE is off, as while the host has the calls,
// takes an SMS to send and then answers nothing for minutes. It must never
// get one.
var (
	errHostNoSMS   = errors.New("主机还没登记上 IMS，暂时不能发短信，请稍后再试")
	errModuleNoSMS = errors.New("模组自带的 VoLTE 关着，发短信会让它卡住几分钟，所以没有发")
	errModuleSoon  = errors.New("模组自带的 VoLTE 还没就绪，短信没有发，请稍后再试")
	errModuleMute  = errors.New("模组没有应答，短信没有发，请稍后再试")
	errSendQueue   = errors.New("前面的短信一直没发完，这条没有发")
)

// Send queues text to a number. The message is stored at once with status
// "sending" and updated when the modem answers, so the UI shows it
// immediately; the result arrives through the hub.
func (s *Service) Send(ctx context.Context, to, text string) (store.Message, error) {
	to, err := modem.CleanNumber(to)
	if err != nil {
		return store.Message{}, err
	}
	pdus, err := modem.EncodeSubmit(to, text)
	if err != nil {
		return store.Message{}, err
	}
	if err := s.canSend(); err != nil {
		return store.Message{}, err
	}
	msg, err := s.store.AddOutgoing(ctx, s.DeviceID(), to, text, len(pdus), time.Now())
	if err != nil {
		return msg, err
	}
	s.hub.Publish(TopicMessages)
	go s.deliver(msg)
	return msg, nil
}

// Resend retries a failed outgoing message.
func (s *Service) Resend(ctx context.Context, msg store.Message) (store.Message, error) {
	if msg.Direction != store.DirectionOut || msg.Status != store.StatusFailed {
		return msg, errors.New("只能重发发送失败的短信")
	}
	if err := s.canSend(); err != nil {
		return msg, err
	}
	if err := s.store.SetOutgoingStatus(ctx, msg.ID, store.StatusSending, ""); err != nil {
		return msg, err
	}
	msg.Status, msg.Error = store.StatusSending, ""
	s.hub.Publish(TopicMessages)
	go s.deliver(msg)
	return msg, nil
}

func (s *Service) canSend() error {
	snap := s.Snapshot()
	switch {
	case !snap.Connected:
		return ErrOffline
	case !snap.Device.Enabled:
		return errors.New("这张卡已停用，请先在“SIM 卡”页启用")
	case snap.Modem.SIM != modem.SIMReady || !snap.SMSReady:
		return ErrNotReady
	case snap.HostVoice != nil && !snap.HostVoice.Registered:
		return errHostNoSMS
	case snap.HostVoice == nil && snap.Voice.Module == ModuleIMSOff:
		return errModuleNoSMS
	}
	return nil
}

func (s *Service) deliver(msg store.Message) {
	ctx, cancel := context.WithTimeout(context.Background(), sendTimeout)
	defer cancel()
	err := s.sendSMS(ctx, msg.Sender, msg.Body)
	status, text := store.StatusSent, ""
	if err != nil {
		status, text = store.StatusFailed, err.Error()
		s.note(ctx, "warn", "发送短信到 "+msg.Sender+" 失败："+text)
	}
	if err := s.store.SetOutgoingStatus(context.Background(), msg.ID, status, text); err != nil {
		s.log.Error("record send result", "id", msg.ID, "error", err)
	}
	s.hub.Publish(TopicMessages)
}

// sendSMS sends a message the way the card's calls go: through the host's
// line when there is one, else through the module.
func (s *Service) sendSMS(ctx context.Context, to, text string) error {
	var host HostVoice
	err := s.Do(ctx, func(ctx context.Context, m *modem.Modem) error {
		if host = s.host; host != nil {
			return nil
		}
		// The snapshot may not know yet. A module that answers with an error
		// has no such setting.
		mode, ready, err := m.IMSMode(ctx)
		switch {
		case errors.Is(err, modem.ErrTimeout):
			return errModuleMute
		case err != nil || ready:
		case mode == modem.IMSOff:
			return errModuleNoSMS
		case s.Snapshot().Voice.Problem != "":
			// Its setting may be changed and the restart that makes it so
			// not done.
			return errModuleSoon
		}
		_, err = m.SendSMS(ctx, to, text)
		return friendly(err)
	})
	if err != nil || host == nil {
		return err
	}
	// Not on the session goroutine: the network may take its time, and calls
	// must go on meanwhile.
	pdus, err := modem.EncodeSubmit(to, text)
	if err != nil {
		return err
	}
	select {
	case s.hostSend <- struct{}{}:
		defer func() { <-s.hostSend }()
	case <-ctx.Done():
		return errSendQueue
	}
	for i, p := range pdus {
		tpdu, err := p.TPDU()
		if err == nil {
			// Not what waiting left of ctx: a part cut off while it is on
			// its way may arrive, and be sent again.
			part, cancel := context.WithTimeout(context.WithoutCancel(ctx), partTimeout)
			err = host.SendSMS(part, tpdu)
			cancel()
		}
		if err != nil && len(pdus) > 1 {
			return fmt.Errorf("第 %d/%d 段发送失败：%w", i+1, len(pdus), err)
		}
		if err != nil {
			return err
		}
	}
	return nil
}
