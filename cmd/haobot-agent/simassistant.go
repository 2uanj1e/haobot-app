package main

import (
	"context"
	"encoding/json"
	"math"
	"time"

	"github.com/f0rmatting/haobot/internal/agent/pcm"
	"github.com/f0rmatting/haobot/internal/agent/service"
)

// simAssistant plays a fixed two-sided conversation on a simulated call.
type simAssistant struct {
	delay func(context.Context) time.Duration
}

func (a simAssistant) AnswerAfter(ctx context.Context, _, _ string, _ service.AssistantRates) (time.Duration, bool) {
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
	tone := simTone(call.Rates().Speaks)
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

// Half a second at 660 Hz, as PCM of rate.
func simTone(rate int) []byte {
	x := make([]int16, rate/2)
	for i := range x {
		x[i] = int16(6000 * math.Sin(2*math.Pi*660*float64(i)/float64(rate)))
	}
	return pcm.Encode(x)
}

// Exercise the real takeover, audio gating and DTMF path on a simulated line
// without opening a cloud connection. Only selected with -sim-assistant.
func (simAssistant) QueueReady(context.Context) error { return nil }

func (simAssistant) ListenQueue(ctx context.Context, _ int, frames <-chan []byte, event func(service.QueueEvent)) error {
	event(service.QueueEvent{Kind: "ready"})
	tick := time.NewTicker(3 * time.Second)
	defer tick.Stop()
	pressed := false
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-frames:
		case <-tick.C:
			if pressed {
				event(service.QueueEvent{Kind: "human", Confident: true, Text: "您好，这里是人工客服，请问有什么可以帮您？"})
				return nil
			}
			event(service.QueueEvent{Kind: "press", Key: "1", ItemID: "sim-prompt"})
			pressed = true
		}
	}
}
