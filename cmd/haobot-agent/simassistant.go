package main

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"math"
	"time"

	"github.com/f0rmatting/haobot/internal/agent/service"
)

// simAssistant plays a fixed two-sided conversation on a simulated call.
type simAssistant struct {
	delay func(context.Context) time.Duration
}

func (a simAssistant) AnswerAfter(ctx context.Context, _, _ string) (time.Duration, bool) {
	return a.delay(ctx), true
}

func (simAssistant) Ready(string) (bool, error) { return true, nil }

const simSummary = `{"caller":"快递","purpose":"问东西能不能放门口","urgency":"低","callback":"不需要","category":"快递外卖","brief":"快递：问东西能不能放门口"}`

func (simAssistant) Handle(ctx context.Context, call *service.AssistantCall) {
	const interval = 1500 * time.Millisecond
	lines := []struct{ role, text string }{
		{service.RoleAssistant, "您好，请问哪位？"},
		{service.RoleCaller, "我是快递。"},
		{service.RoleAssistant, "好的，请问有什么事？"},
		{service.RoleCaller, "东西放门口可以吗？"},
		{service.RoleAssistant, "好的，我会转告他。"},
	}
	tone := simTone()
	call.SetPhase(service.AssistantTalking)
	for _, line := range lines {
		select {
		case <-call.Done():
			return
		default:
		}
		call.Transcript(line.role, line.text, true)
		if line.role == service.RoleAssistant {
			call.Play(tone)
			call.EndSpeech()
		}
		// Leave the last reply time to play, too.
		select {
		case <-call.Done():
			return
		case <-ctx.Done():
			return
		case <-time.After(interval):
		}
	}
	call.SetPhase(service.AssistantEnding)
	transcript, err := json.Marshal(call.Lines())
	select {
	case <-call.Done():
		return
	default:
	}
	if err == nil {
		err = call.SaveNote(ctx, string(transcript), simSummary)
	}
	if err != nil {
		call.SetError("通话小结保存失败")
	}
	if err := call.Hangup(ctx); err != nil {
		call.SetError("挂断失败")
	}
}

// Half a second at 660 Hz, in the service's 8 kHz little-endian PCM format.
func simTone() []byte {
	const samples = 8000 / 2
	pcm := make([]byte, 2*samples)
	for i := 0; i < samples; i++ {
		v := int16(6000 * math.Sin(2*math.Pi*660*float64(i)/8000))
		binary.LittleEndian.PutUint16(pcm[i*2:], uint16(v))
	}
	return pcm
}
