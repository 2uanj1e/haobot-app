// Package opus packs call audio for the way between the gateway and a phone or
// browser: 20 ms of mono voice a packet (RFC 6716), about a twelfth of the PCM
// it stands for. It binds the system's libopus; builds without cgo have none.
package opus

import (
	"errors"

	"github.com/f0rmatting/haobot/internal/agent/pcm"
)

const (
	// bitrate leaves nothing to hear at any rate a call has. Packets then take
	// 160 bytes on average.
	bitrate = 64000
	// complexity is libopus's, 0 to 10. More than this costs time and is not
	// heard at such a bit rate.
	complexity = 5
	// maxPacket is the most one frame takes (RFC 6716 3.2.1, with its TOC byte).
	maxPacket = 1276
	// samples is what a packet decodes to, always at 48 kHz.
	samples = pcm.Full / 50
)

// ErrNoCodec is returned in builds without cgo.
var ErrNoCodec = errors.New("这个版本没有 Opus 编解码器")

var errPacket = errors.New("不是一帧 20 毫秒的 Opus")
