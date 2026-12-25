package web

import (
	"context"
	"errors"
	"net/url"

	"github.com/coder/websocket"

	"github.com/f0rmatting/haobot/internal/agent/opus"
	"github.com/f0rmatting/haobot/internal/agent/pcm"
)

// Call audio on a WebSocket is binary messages of 20 ms each, 16-bit
// little-endian mono PCM unless said otherwise: 320 bytes are 8 kHz and 640 are
// 16 kHz. A client says in the query what it can do:
//
//	(nothing)               8 kHz PCM, whatever the call has
//	rate=16000              16 kHz PCM too, on a call that has it
//	rate=16000&codec=opus   Opus packets, on a call that has more than 8 kHz
//
// The size of an Opus packet tells nothing, so whoever sends them first sends
// opusFormat as a text message; from then on each binary message of that
// direction is one packet. The gateway goes first, and a client that was not
// told goes on with PCM. That way each side works with one from before. See
// docs/superpowers/specs/2026-12-24-swb-opus-design.md.
const opusFormat = "audio-format:opus"

// audioFormat is what a client can do: the best sample rate it knows, and
// whether it wants Opus.
func audioFormat(q url.Values) (best int, packed bool) {
	switch {
	case opus.Available && q.Get("codec") == "opus":
		return pcm.Full, true
	case q.Get("rate") == "16000":
		return pcm.Wide, false
	}
	return pcm.Narrow, false
}

// hearing is the way from the call to a client. For one goroutine.
type hearing struct {
	conn   *websocket.Conn
	packed bool // the client wants Opus
	enc    *opus.Encoder
}

// send passes on a frame of the call. Frames may be missing before it, but no
// packet is ever left out, as the ones after it build on it.
func (h *hearing) send(ctx context.Context, frame []byte) error {
	rate := len(frame) / 2 * 50
	if !h.packed || h.enc == nil && rate <= pcm.Narrow {
		return h.conn.Write(ctx, websocket.MessageBinary, frame)
	}
	if h.enc == nil || h.enc.Rate() != rate {
		enc, err := opus.NewEncoder(rate)
		if err != nil {
			return err
		}
		if h.enc == nil {
			err = h.conn.Write(ctx, websocket.MessageText, []byte(opusFormat))
		} else {
			h.enc.Close()
		}
		h.enc = enc
		if err != nil {
			return err
		}
	}
	packet, err := h.enc.Encode(frame)
	if err != nil {
		return err
	}
	return h.conn.Write(ctx, websocket.MessageBinary, packet)
}

func (h *hearing) close() {
	if h.enc != nil {
		h.enc.Close()
	}
}

// speaking is the way from a client to the call. For one goroutine.
type speaking struct {
	dec *opus.Decoder // nil while the client sends PCM
	bad int           // packets that were none
}

var errAudioFormat = errors.New("不认识的声音格式")

// take turns a message into PCM for the call; nil is nothing to play.
func (s *speaking) take(kind websocket.MessageType, data []byte) ([]byte, error) {
	if kind == websocket.MessageText {
		if string(data) != opusFormat || s.dec != nil {
			return nil, nil
		}
		dec, err := opus.NewDecoder()
		if err != nil {
			return nil, errors.Join(errAudioFormat, err) // its packets must not be played as PCM
		}
		s.dec = dec
		return nil, nil
	}
	if s.dec == nil {
		if len(data) > 8000 {
			return nil, nil
		}
		return data, nil
	}
	voice, err := s.dec.Decode(data)
	if err != nil {
		s.bad++
		return nil, nil
	}
	return voice, nil
}

func (s *speaking) close() {
	if s.dec != nil {
		s.dec.Close()
	}
}
