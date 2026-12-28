package service

import (
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/f0rmatting/haobot/internal/agent/pcm"
)

const (
	// maxRecording caps a recording.
	maxRecording = time.Hour
	// recordSlack is how far a stream may fall behind the clock before
	// the gap is filled with silence: bursts within it are kept in order.
	recordSlack = 100 * time.Millisecond
	// recordChunk is how much of a recording is allocated at a time.
	recordChunk = 10 * time.Second
)

// recorder keeps both directions of a call mixed into one, each placed by
// wall-clock time so they stay aligned when one of them stalls. handoff: it
// mixes as they come and in pieces, so that an hour at 16 kHz takes 115 MB and
// not three times that.
type recorder struct {
	start time.Time
	from  int           // the rate of what comes
	rate  int           // and of the recording
	plain [2]rateChange // from one to the other; each direction comes on a goroutine of its own

	mu     sync.Mutex
	chunks [][]int16 // of recordChunk each; nil is silence
	pos    [2]int    // where each direction goes on, in samples
	saved  bool
}

const (
	trackDown = 0 // the other side
	trackUp   = 1 // this side
)

func newRecorder(rate int) *recorder {
	return &recorder{start: time.Now(), from: rate, rate: plainRate(rate)}
}

// samples is how many the recording has in d.
func (r *recorder) samples(d time.Duration) int {
	return int(d * time.Duration(r.rate) / time.Second)
}

// add places a frame of 16-bit PCM that just arrived (downlink) or was just
// sent (uplink).
func (r *recorder) add(which int, frame []byte) {
	frame = r.plain[which].convert(r.from, r.rate, frame)
	n := len(frame) / 2
	if n == 0 {
		return
	}
	at := r.samples(time.Since(r.start)) - n
	r.mu.Lock()
	defer r.mu.Unlock()
	pos := r.pos[which]
	if pos < at-r.samples(recordSlack) {
		pos = at
	}
	if pos+n > r.samples(maxRecording) {
		return // pos never passes what is kept
	}
	r.pos[which] = pos + n
	size := r.samples(recordChunk)
	for i, v := range pcm.Decode(frame) {
		at := pos + i
		for len(r.chunks) <= at/size {
			r.chunks = append(r.chunks, nil)
		}
		if r.chunks[at/size] == nil {
			r.chunks[at/size] = make([]int16, size)
		}
		s := &r.chunks[at/size][at%size]
		*s = int16(max(-32768, min(32767, int32(*s)+int32(v))))
	}
}

// length is how long the recording is so far.
func (r *recorder) length() time.Duration {
	r.mu.Lock()
	defer r.mu.Unlock()
	return time.Duration(max(r.pos[0], r.pos[1])) * time.Second / time.Duration(r.rate)
}

func wavHeader(rate, n int) []byte {
	head := make([]byte, 44)
	copy(head, "RIFF")
	binary.LittleEndian.PutUint32(head[4:], uint32(36+2*n))
	copy(head[8:], "WAVEfmt ")
	binary.LittleEndian.PutUint32(head[16:], 16)
	binary.LittleEndian.PutUint16(head[20:], 1) // PCM
	binary.LittleEndian.PutUint16(head[22:], 1) // mono
	binary.LittleEndian.PutUint32(head[24:], uint32(rate))
	binary.LittleEndian.PutUint32(head[28:], uint32(2*rate))
	binary.LittleEndian.PutUint16(head[32:], 2)
	binary.LittleEndian.PutUint16(head[34:], 16)
	copy(head[36:], "data")
	binary.LittleEndian.PutUint32(head[40:], uint32(2*n))
	return head
}

// writeWAV writes the recording as a mono WAV file.
func (r *recorder) writeWAV(w io.Writer) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	n := max(r.pos[0], r.pos[1])
	head := wavHeader(r.rate, n)
	if _, err := w.Write(head); err != nil {
		return err
	}
	size := r.samples(recordChunk)
	silence, buf := make([]int16, size), make([]byte, 0, 2*size)
	for i := 0; i*size < n; i++ {
		chunk := r.chunks[i]
		if chunk == nil {
			chunk = silence
		}
		buf, _ = binary.Append(buf[:0], binary.LittleEndian, chunk[:min(size, n-i*size)])
		if _, err := w.Write(buf); err != nil {
			return err
		}
	}
	return nil
}

// save writes the recording to a new file, or leaves none.
func (r *recorder) save(path string) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	err = r.writeWAV(f)
	if e := f.Close(); err == nil {
		err = e
	}
	if err != nil {
		os.Remove(path)
	}
	return err
}

// saveRecording writes a finished call's recording when the policy wants
// it and links it to the call record.
func (s *Service) saveRecording(ctx context.Context, b *audioBridge) {
	if b.rec == nil || b.recordID == 0 {
		return
	}
	s.saveCallRecording(ctx, b.rec, b.recordID, b.byAI)
}

// saveOpenRecordings saves what there is of the calls the connection to the
// module ends with. One on hold has no audio bridge that would do it.
func (s *Service) saveOpenRecordings(ctx context.Context) {
	for _, t := range s.calls.tracked {
		go s.saveCallRecording(ctx, t.rec, t.info.RecordID, t.hadAI)
	}
}

func (s *Service) saveCallRecording(ctx context.Context, rec *recorder, recordID int64, byAI bool) {
	if rec == nil || recordID == 0 {
		return
	}
	rec.mu.Lock()
	if rec.saved {
		rec.mu.Unlock()
		return
	}
	rec.saved = true
	rec.mu.Unlock()
	keep := s.opts.KeepRecording
	if keep == nil || !keep(ctx, s.DeviceID(), byAI) {
		return
	}
	if rec.length() < time.Second {
		return
	}
	rel := filepath.Join(safeName(s.DeviceID()), fmt.Sprintf("call-%d-%s.wav", recordID, rec.start.Format("20060102-150405")))
	path := filepath.Join(s.opts.RecordingDir, rel)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		s.note(ctx, "warn", "保存通话录音失败："+err.Error())
		return
	}
	if err := rec.save(path); err != nil {
		s.note(ctx, "warn", "保存通话录音失败："+err.Error())
		return
	}
	if err := s.store.SetCallRecording(ctx, recordID, rel); err != nil {
		s.note(ctx, "warn", "保存通话录音失败："+err.Error())
		return
	}
	s.hub.Publish(TopicCalls)
}

// safeName keeps a device id usable as a directory name.
func safeName(id string) string {
	out := []rune(id)
	for i, r := range out {
		if !(r >= '0' && r <= '9' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r == '-' || r == '_') {
			out[i] = '_'
		}
	}
	if len(out) == 0 {
		return "unknown"
	}
	return string(out)
}
