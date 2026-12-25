package service

import (
	"context"

	"github.com/f0rmatting/haobot/internal/agent/modem"
	"github.com/f0rmatting/haobot/internal/agent/pcm"
)

// handoff: a call's audio has one rate from the port on: the host line's, up
// to 48 kHz, or a module's 8 kHz. Each browser and phone gets that or the best
// it knows, whichever is lower; those from before 16 kHz know only 8. Frames
// always last 20 ms, so the size of one tells its rate. Recordings and what the
// assistant hears stay at 16 kHz or less. See
// docs/superpowers/specs/2026-12-23-wideband-16k-design.md and
// 2026-12-24-swb-opus-design.md.

// audioRate is the rate of this session's calls. Only for the session's own
// goroutine.
func (s *Service) audioRate() int {
	if s.host != nil {
		return s.host.AudioRate()
	}
	return pcm.Narrow
}

// plainRate is the rate of a call's recording and of what its assistant hears:
// an hour at 48 kHz would take 345 MB of memory, and a model needs no more than
// 16 to understand speech.
func plainRate(rate int) int { return min(rate, pcm.Wide) }

// AssistantRates are the sample rates of the voice an assistant hears and of
// its own.
type AssistantRates struct{ Hears, Speaks int }

// assistantRates are those for a call on a line of rate. It speaks at 24 kHz
// only where the other side can hear more than 8 kHz of sound: in every other
// call the model would just send half as much again.
func assistantRates(rate int, superWideband bool) AssistantRates {
	r := AssistantRates{Hears: plainRate(rate), Speaks: plainRate(rate)}
	if rate == pcm.Full && superWideband {
		r.Speaks = pcm.Speech
	}
	return r
}

// AssistantRates are the highest the card's calls may have.
func (s Snapshot) AssistantRates() AssistantRates {
	if s.HostVoice == nil {
		return assistantRates(pcm.Narrow, false)
	}
	return assistantRates(s.HostVoice.Rate, true)
}

// keepSound notes what an answered call's voice comes in, for the owner to see
// in the call log. A module passes on 8 kHz whatever the network gives it, and
// does not say what that is.
func (s *Service) keepSound(ctx context.Context, t *trackedCall, c modem.Call) {
	codec, rate := c.Codec, c.Rate
	if s.host == nil {
		codec, rate = "", pcm.Narrow
	}
	if codec == "" && rate == 0 || codec == t.info.Codec && rate == t.info.Rate {
		return
	}
	t.info.Codec, t.info.Rate = codec, rate
	s.store.SetCallSound(ctx, t.info.RecordID, codec, rate)
	s.hub.Publish(TopicCalls)
}

// streamRates converts between a call and one listener; audioMu guards it.
type streamRates struct {
	best     int // the highest it knows
	from, to rateChange
}

// fromCall turns a frame of the call into one the listener knows.
func (r *streamRates) fromCall(rate int, frame []byte) []byte {
	return r.from.convert(rate, min(rate, r.best), frame)
}

// toCall turns what the listener says into the call's rate, in a copy.
func (r *streamRates) toCall(rate int, voice []byte) []byte {
	said := pcm.Narrow
	for _, known := range []int{pcm.Wide, pcm.Full} {
		if known <= r.best && len(voice) == pcm.FrameBytes(known) {
			said = known
		}
	}
	if said == rate {
		return append([]byte(nil), voice...)
	}
	return r.to.convert(said, rate, voice)
}

// rateChange is one direction's conversion, started over when the rates
// change.
type rateChange struct {
	in, out int
	r       *pcm.Resampler
}

func (c *rateChange) convert(in, out int, p []byte) []byte {
	if in == out {
		return p
	}
	if c.r == nil || c.in != in || c.out != out {
		c.in, c.out, c.r = in, out, pcm.NewResampler(in, out)
	}
	return c.r.Bytes(p)
}
