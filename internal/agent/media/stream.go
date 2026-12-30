package media

import (
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/pion/rtp"

	"github.com/f0rmatting/haobot/internal/agent/pcm"
)

// Rate is the sample rate a stream has when its call does without
// super-wideband: AMR-WB loses nothing by it. FrameBytes is one 20 ms frame,
// 16-bit little-endian mono.
const (
	Rate       = pcm.Wide
	FrameBytes = Rate / 50 * 2
)

const (
	frameTime    = 20 * time.Millisecond
	jitterTarget = 3  // 60 ms
	jitterMax    = 10 // 200 ms
	conceal      = 3  // lost frames the decoder fills before silence
	// comfort is how many frames of noise the decoder makes from one
	// description of the far end's silence, before real silence. The next is
	// due after 8, so three of them are missing by then; the AMR-NB decoder
	// turns loud after 50.
	comfort = 25
	// comfortEVS is the same for EVS, whose encoder may send the next one up
	// to 100 frames later (TS 26.445 4.4.3).
	comfortEVS = 100
	// climb is after how many voice frames (600 ms) the encoder goes up to
	// the next mode, unless the far end wants less (TS 26.114 7.5.2.1.6).
	climb      = 30
	dtmfVolume = 10
)

// Format describes the negotiated RTP payloads.
type Format struct {
	Wideband     bool // 16 kHz: AMR-WB or EVS
	PT           uint8
	EVS          EVS // zero but for EVS
	OctetAligned bool
	DTMFPT       uint8  // 0 when the other side takes no key presses
	ModeSet      string // the codec modes allowed, as in "0,1,2"; empty for all
	MaxRate      int    // kbit/s the other side takes, headers included (b=AS); 0 when it does not say
	Mute         bool   // the other side takes no voice, as when it holds the call
	Steady       bool   // send in no better mode than the first, whatever the other side asks for
}

// allows says whether the codec has a mode and both sides agreed to it. An EVS
// format's ModeSet is about AMR-WB inside it.
func (f Format) allows(mode int) bool {
	if f.EVS.on() {
		if mode >= 0 && mode < evsSID {
			rate := evsBits[mode] * 50
			return f.EVS.From <= rate && rate <= f.EVS.To
		}
		mode -= evsIO
	}
	return mode >= 0 && mode <= maxMode(f.Wideband) && (f.ModeSet == "" || slices.Contains(strings.Split(f.ModeSet, ","), strconv.Itoa(mode)))
}

// codec is the format's place in Counts, but for AMR-WB inside EVS.
func (f Format) codec() int {
	switch {
	case f.EVS.on():
		return inEVS
	case f.Wideband:
		return inWB
	}
	return inAMR
}

// SuperWideband says whether what we send can have more than 8 kHz of sound:
// only EVS can, unless the two sides agreed on less.
func (f Format) SuperWideband() bool { return f.EVS.on() && f.EVS.Band == "swb" && !f.EVS.InIO }

// count adds a frame of a mode to n.
func (f Format) count(n *[codecs][12]int, mode int) {
	c := f.codec()
	if c == inEVS && mode >= evsIO {
		c, mode = inIO, mode-evsIO
	}
	n[c][mode]++
}

// speech is a frame's mode; ok is false for one that only describes silence, or
// holds nothing.
func (f Format) speech(frame []byte) (mode int, ok bool) {
	if !f.EVS.on() {
		mode = frameType(frame)
		return mode, mode <= maxMode(f.Wideband)
	}
	mode = int(frame[0] &^ evsGood)
	return mode, mode < evsSID || mode >= evsIO && mode <= evsIO+maxMode(true)
}

func (f Format) pack(frame []byte) ([]byte, error) {
	if f.EVS.on() {
		return f.EVS.pack(frame), nil
	}
	return Pack([][]byte{frame}, f.Wideband, f.OctetAligned, FTNoData)
}

func (f Format) unpack(p []byte) (cmr int, frames [][]byte, err error) {
	if f.EVS.on() {
		cmr, frames, err = unpackEVS(p, f.EVS.HeaderFull)
		if slices.ContainsFunc(frames, evsTooMuch) {
			return -1, nil, errEVS
		}
		return cmr, frames, err
	}
	return Unpack(p, f.Wideband, f.OctetAligned)
}

// open makes the codec for a stream at rate. That of AMR-WB and AMR keeps its
// own, see Codec.Rate.
func (f Format) open(rate int) (Codec, error) {
	if f.EVS.on() {
		mode := f.mode()
		if f.EVS.Band == "wb" {
			mode |= evsPlain
		}
		return NewEVS(mode, rate)
	}
	return newCodec(f.Wideband, f.mode())
}

// mode is what we send in unless told otherwise: the default, or else the
// next lower mode allowed, or else the next higher.
func (f Format) mode() int {
	def, least, most := defaultMode(f.Wideband), 0, maxMode(f.Wideband)
	switch {
	case f.EVS.InIO:
		def, least, most = evsIO+def, evsIO, evsIO+most
	case f.EVS.on():
		def, most = evsStart, evsTop
	}
	for m := def; m >= least; m-- {
		if f.allows(m) {
			return m
		}
	}
	for m := def + 1; m <= most; m++ {
		if f.allows(m) {
			return m
		}
	}
	return def
}

// top is the best mode we may ever send in.
func (f Format) top() int {
	switch {
	case f.Steady:
		return f.mode()
	case f.EVS.InIO:
		return evsIO + maxMode(true)
	case f.EVS.on():
		return evsTop
	}
	return maxMode(f.Wideband)
}

// rate is a mode's bandwidth as SDP counts it: kbit/s with the RTP, UDP and
// IP headers, at one frame a packet.
func (f Format) rate(mode int, v4 bool) int {
	bits := 0
	if f.EVS.on() && mode < evsIO {
		bits = evsBits[mode]
	} else {
		bits = FrameBits(f.Wideband, mode&^evsIO)
	}
	payload := (4 + 6 + bits + 7) / 8
	if f.OctetAligned || f.EVS.on() {
		payload = 2 + (bits+7)/8
	}
	header := 40 + 8 + 12
	if v4 {
		header -= 20
	}
	return ((header+payload)*8*50 + 999) / 1000
}

// newCodec is replaced in tests.
var newCodec = NewAMR

// defaultMode is what a call starts with: AMR-WB 12.65 kbit/s, or AMR-NB
// 12.2 kbit/s, which is its best.
func defaultMode(wideband bool) int {
	if wideband {
		return 2
	}
	return 7
}

// Counts is what became of a stream's RTP packets and of the voice it was
// given to send.
type Counts struct {
	Voice, Keys                    int // received and readable; even voice packets can hold silence, or come too late to play
	Quiet                          int // those of Voice that only describe the far end's silence
	OtherAddr, OtherType, Unusable int // received and dropped: not from the far end, in no format agreed on, not readable
	Sent                           int // voice packets
	Held                           int // voice frames not sent, as the far end takes none
	Failed                         int // voice frames the codec or the socket refused
	// By codec and mode: speech frames received and sent, and packets that
	// asked us to send in no better mode.
	Heard, Said, Asked [codecs][12]int
	// Bands are the EVS speech frames played, by the band their encoder found
	// in the voice: NB, WB, SWB, FB.
	Bands [4]int
}

func modes(what string, n [codecs][12]int) string {
	var out []string
	for codec, name := range codecNames {
		for mode, n := range n[codec] {
			if n > 0 {
				out = append(out, fmt.Sprintf("%s %s×%d", name, kbits[codec][mode], n))
			}
		}
	}
	if out == nil {
		return ""
	}
	return "；" + what + " " + strings.Join(out, "、")
}

func (c Counts) String() string {
	bands := ""
	for i, name := range []string{"NB", "WB", "SWB", "FB"} {
		if c.Bands[i] > 0 {
			bands += fmt.Sprintf("、%s×%d", name, c.Bands[i])
		}
	}
	if bands != "" {
		bands = "；收到的频带 " + strings.TrimPrefix(bands, "、")
	}
	return fmt.Sprintf("收到语音 %d 包（其中静音 %d）、按键 %d 包，丢掉 %d 包（地址不符 %d，类型不符 %d，读不懂 %d）；发出语音 %d 包，对方不收时没发 %d 帧，出错 %d 帧",
		c.Voice, c.Quiet, c.Keys, c.OtherAddr+c.OtherType+c.Unusable, c.OtherAddr, c.OtherType, c.Unusable, c.Sent, c.Held, c.Failed) +
		modes("收到的码率", c.Heard) + modes("发出的码率", c.Said) + modes("对方要求", c.Asked) + bands
}

// Stream turns RTP on one socket into PCM frames and back. Read yields a frame
// every 20 ms even when no packets arrive. The PCM has one rate all the time,
// whatever codec the call has and changes to.
type Stream struct {
	conn net.PacketConn
	rate int // of the PCM

	mu       sync.Mutex
	remote   netip.AddrPort
	format   Format
	codec    Codec
	mode     int            // what codec sends in
	limit    int            // the best mode the far end wants
	plain    bool           // the far end wants no super-wideband
	held     int            // voice frames sent since mode was set
	up       *pcm.Resampler // from the codec's rate, for what we hear
	down     *pcm.Resampler // to the codec's rate, for what we send
	jit      *jitter
	pending  [][]byte
	lost     int  // frames in a row the decoder had to make up
	quiet    bool // the last frame received describes silence
	band     int  // one more than the widest EVS band heard in this format, see hears
	opening  int  // speech frames heard in the band it began with, while that may be wrong
	ssrc     uint32
	seq      rtp.Sequencer
	ts       uint32
	marker   bool
	dtmfBusy bool
	lastKey  [2]uint32 // RTP timestamp and event of the last key press heard
	heardKey bool
	partial  []byte // written bytes short of a frame
	counts   Counts
	line     line           // handoff: see line.go
	reportTo netip.AddrPort // where our RTCP goes, if anywhere

	frames chan []byte
	keys   chan byte
	dtmf   chan byte
	rest   []byte // unread part of the last frame

	done      chan struct{}
	closeOnce sync.Once
	wg        sync.WaitGroup
}

func random32() uint32 {
	var b [4]byte
	rand.Read(b[:])
	return binary.BigEndian.Uint32(b[:])
}

// NewStream starts a stream on conn, which it owns and closes. rate is that of
// its PCM: Rate, or pcm.Full for all that EVS can carry.
func NewStream(conn net.PacketConn, remote netip.AddrPort, f Format, rate int) (*Stream, error) {
	codec, err := f.open(rate)
	if err != nil {
		return nil, err
	}
	s := &Stream{
		conn: conn, rate: rate, remote: remote, format: f, codec: codec, mode: f.mode(), limit: f.top(), jit: newJitter(jitterTarget, jitterMax), lost: conceal,
		up: pcm.NewResampler(codec.Rate(), rate), down: pcm.NewResampler(rate, codec.Rate()),
		ssrc: random32(), seq: rtp.NewRandomSequencer(), ts: random32(), marker: true,
		frames: make(chan []byte, 8), keys: make(chan byte, 16), dtmf: make(chan byte, 16), done: make(chan struct{}),
		line: newLine(f),
	}
	if p, ok := conn.(*ports); ok { // handoff: see line.go
		s.wg.Add(2)
		go s.receiveReports(p.rtcp)
		go s.sendReports(p.rtcp, reportEvery)
	}
	s.wg.Add(3)
	go s.receive()
	go s.playout()
	go s.sendKeys()
	return s, nil
}

// SetRemote changes where packets go and what format they use, as after
// an SDP answer or update.
func (s *Stream) SetRemote(remote netip.AddrPort, f Format) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	old := s.format
	if f.codec() != old.codec() {
		codec, err := f.open(s.rate)
		if err != nil {
			return err
		}
		s.codec.Close()
		s.mode, s.limit, s.plain, s.held = f.mode(), f.top(), false, 0
		s.codec, s.up, s.down = codec, pcm.NewResampler(codec.Rate(), s.rate), pcm.NewResampler(s.rate, codec.Rate())
		s.jit, s.pending, s.lost, s.quiet = newJitter(jitterTarget, jitterMax), nil, conceal, false
		s.band, s.opening = 0, 0
	}
	s.marker = s.marker || old.Mute && !f.Mute
	s.remote, s.format = remote, f
	s.line.limits(f)
	if f.codec() == old.codec() && (f.ModeSet != old.ModeSet || f.EVS != old.EVS) {
		s.limit, s.plain = f.top(), false
		s.setMode(f.mode())
	}
	if !s.fits(s.mode) { // the bandwidth is now less
		m := s.mode - 1
		for m >= 0 && !(f.allows(m) && s.fits(m)) {
			m--
		}
		if m < 0 {
			m = min(s.mode, f.mode())
		}
		s.setMode(m)
	}
	return nil
}

// setMode changes what we send in; s.mu is held.
func (s *Stream) setMode(mode int) {
	s.mode, s.held = mode, 0
	if s.format.EVS.on() && (s.plain || s.format.EVS.Band == "wb") {
		mode |= evsPlain
	}
	s.codec.SetMode(mode)
}

// fits says whether the far end takes a mode's bandwidth.
func (s *Stream) fits(mode int) bool {
	return s.format.MaxRate == 0 || s.format.rate(mode, s.remote.Addr().Unmap().Is4()) <= s.format.MaxRate
}

// better is the next mode up that we may send in, or the present one.
func (s *Stream) better() int {
	for m := s.mode + 1; m <= s.limit; m++ {
		if s.format.allows(m) && s.fits(m) {
			return m
		}
	}
	return s.mode
}

// asked takes in a packet's codec mode request: the best mode the far end
// wants from now on, or that it no longer minds (TS 26.114 7.5.2.1.2). With EVS
// it cannot say the latter: a request without a mode changes nothing. One with
// a mode names the best band too. s.mu is held.
func (s *Stream) asked(cmr int) {
	plain := cmr > 0 && s.format.EVS.on() && cmr&evsPlain != 0
	if plain {
		cmr &^= evsPlain
	}
	switch {
	case cmr == FTNoData && !s.format.EVS.on():
		s.limit = s.format.top()
	case s.format.allows(cmr):
		s.format.count(&s.counts.Asked, cmr)
		if s.format.Steady {
			cmr = min(cmr, s.format.top())
		}
		s.limit = cmr
		for cmr > s.mode && !(s.format.allows(cmr) && s.fits(cmr)) {
			cmr--
		}
		if cmr != s.mode || plain != s.plain {
			s.plain = plain
			s.setMode(cmr)
		}
	}
}

func (s *Stream) receive() {
	defer s.wg.Done()
	buf := make([]byte, 2048)
	for {
		n, from, err := s.conn.ReadFrom(buf)
		if err != nil {
			return
		}
		s.mu.Lock()
		s.take(buf[:n], from)
		s.mu.Unlock()
	}
}

// take uses or drops one packet, and counts it; s.mu is held.
func (s *Stream) take(b []byte, from net.Addr) {
	if ap, ok := from.(*net.UDPAddr); ok && ap.AddrPort().Addr().Unmap() != s.remote.Addr() {
		s.counts.OtherAddr++ // only the far end's media address
		return
	}
	var pkt rtp.Packet
	if pkt.Unmarshal(b) != nil {
		s.counts.Unusable++
		return
	}
	h, payload := pkt.Header, pkt.Payload
	now, before := time.Now(), s.line.heard
	s.line.packet(&h, now)
	switch {
	case h.PayloadType == s.format.PT:
		cmr, frames, err := s.format.unpack(payload)
		if err != nil {
			s.counts.Unusable++
			return
		}
		s.counts.Voice++
		speech := 0
		for _, f := range frames {
			if mode, ok := s.format.speech(f); ok {
				s.format.count(&s.counts.Heard, mode)
				speech++
			}
		}
		if speech == 0 {
			s.counts.Quiet++
		}
		s.line.voice(h.Timestamp, dtmfRate(s.format.Wideband), speech == 0, before, now)
		s.asked(cmr)
		if !s.jit.push(h.SequenceNumber, frames) {
			s.line.late(1, now)
		}
	case h.PayloadType == s.format.DTMFPT && s.format.DTMFPT != 0:
		key, ok := parseDTMF(payload)
		if !ok {
			s.counts.Unusable++
			return
		}
		s.counts.Keys++
		if id := [2]uint32{h.Timestamp, uint32(payload[0])}; !s.heardKey || id != s.lastKey {
			s.heardKey, s.lastKey = true, id
			select {
			case s.keys <- key:
			default:
			}
		}
	default:
		s.counts.OtherType++
	}
}

// Counts is what the stream has done so far; it can be read after Close.
func (s *Stream) Counts() Counts {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.counts
}

// Sound names the call's codec and the sample rate the far end's voice needs.
// EVS carries anything from 8 to 48 kHz, so its rate is the best that came so
// far and fits the stream's, and 0 before the first voice.
func (s *Stream) Sound() (codec string, rate int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	switch c := s.format.codec(); {
	case c == inEVS:
		return codecNames[c], min(s.rate, [...]int{0, pcm.Narrow, pcm.Wide, 2 * pcm.Wide, pcm.Full}[s.band])
	case s.format.Wideband:
		return codecNames[c], pcm.Wide
	default:
		return codecNames[c], pcm.Narrow
	}
}

// ResetSound forgets the rate so far: what comes before the answer is the
// network's ringback, not the far end's voice.
func (s *Stream) ResetSound() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.band, s.opening = 0, 0
}

// hears takes in the band of an EVS speech frame. An EVS encoder begins with
// the widest band agreed on, whatever the voice has, and takes some seconds of
// speech to find a narrower one. So a narrower band soon after the start
// replaces the first; after that the widest counts. s.mu is held.
func (s *Stream) hears(band int) {
	const doubt = 500 // frames: 10 s of speech
	switch {
	case s.band == 0:
		s.band, s.opening = band+1, 1
	case band+1 > s.band, band+1 < s.band && s.opening > 0:
		s.band, s.opening = band+1, 0
	case s.opening > 0:
		if s.opening++; s.opening > doubt {
			s.opening = 0
		}
	}
}

// next decodes the next 20 ms into samples of the stream's rate.
func (s *Stream) next() []int16 {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.pending) == 0 {
		s.pending, _ = s.jit.pop()
		if s.jit.spilled > 0 {
			s.line.late(s.jit.spilled, time.Now())
			s.jit.spilled = 0
		}
	}
	var frame []byte
	if len(s.pending) > 0 {
		frame, s.pending = s.pending[0], s.pending[1:]
	}
	var voice []int16
	noise := comfort
	if s.format.EVS.on() {
		noise = comfortEVS
	}
	if len(frame) > 1 { // more than a header
		_, speech := s.format.speech(frame)
		s.lost, s.quiet = 0, !speech
		voice, _ = s.codec.Decode(frame)
		if c, ok := s.codec.(interface{ Band() int }); ok && speech {
			if b := c.Band(); b >= 0 && b < len(s.counts.Bands) {
				s.counts.Bands[b]++
				s.hears(b)
			}
		}
	} else if s.lost < conceal || s.quiet && s.lost < noise {
		s.lost++
		voice, _ = s.codec.Decode(nil)
	}
	if s.quiet && len(s.pending) == 0 {
		s.jit.pause()
	}
	if n := s.codec.Rate() / 50; len(voice) != n {
		voice = make([]int16, n)
	}
	return s.up.Samples(voice)
}

func (s *Stream) playout() {
	defer s.wg.Done()
	defer close(s.frames)
	tick := time.NewTicker(frameTime)
	defer tick.Stop()
	for {
		select {
		case <-s.done:
			return
		case <-tick.C:
		}
		frame := pcm.Encode(s.next())
		for {
			select {
			case s.frames <- frame:
			default:
				select {
				case <-s.frames: // the reader fell behind: drop the oldest
				default:
				}
				continue
			}
			break
		}
	}
}

// Read returns what the far end says, a frame per 20 ms. Only one goroutine
// may read.
func (s *Stream) Read(p []byte) (int, error) {
	if len(s.rest) == 0 {
		frame, ok := <-s.frames
		if !ok {
			return 0, io.EOF
		}
		s.rest = frame
	}
	n := copy(p, s.rest)
	s.rest = s.rest[n:]
	return n, nil
}

// ReadFrame returns the next 20 ms frame without closing the stream when stop
// closes (returning nil, io.EOF instead). Used so a caller can detach from a
// held call's stream and reattach when it resumes.
func (s *Stream) ReadFrame(stop <-chan struct{}) ([]byte, error) {
	select {
	case frame, ok := <-s.frames:
		if !ok {
			return nil, io.EOF
		}
		return frame, nil
	case <-stop:
		return nil, io.EOF
	}
}

// Drain discards any queued decoded frames so resuming a held call does not
// play stale audio.
func (s *Stream) Drain() {
	for {
		select {
		case _, ok := <-s.frames:
			if !ok {
				return
			}
		default:
			return
		}
	}
}

// SetMuted stops or resumes sending RTP voice frames immediately (without
// tearing down the stream). Resuming sets the RTP Marker bit.
func (s *Stream) SetMuted(muted bool) {
	s.mu.Lock()
	was := s.format.Mute
	s.format.Mute = muted
	if was && !muted {
		s.marker = true
	}
	s.mu.Unlock()
}

// Write sends PCM, one RTP packet per complete 20 ms frame.
func (s *Stream) Write(p []byte) (int, error) {
	select {
	case <-s.done:
		return 0, io.ErrClosedPipe
	default:
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.partial = append(s.partial, p...)
	for size := pcm.FrameBytes(s.rate); len(s.partial) >= size; {
		voice := pcm.Decode(s.partial[:size])
		s.partial = s.partial[size:]
		if err := s.sendVoice(voice); err != nil {
			select {
			case <-s.done: // Close came in between: not a fault
			default:
				s.counts.Failed++
			}
			return len(p), err
		}
	}
	return len(p), nil
}

func (s *Stream) sendVoice(voice []int16) error {
	voice = s.down.Samples(voice)
	ts := s.ts
	s.ts += uint32(Samples(s.format.Wideband))
	if s.held >= climb {
		s.setMode(s.better())
	}
	frame, err := s.codec.Encode(voice)
	if err != nil {
		return err
	}
	if s.format.Mute {
		s.counts.Held++
		return nil
	}
	if s.dtmfBusy {
		return nil // a key press is going out instead
	}
	payload, err := s.format.pack(frame)
	if err != nil {
		return err
	}
	pkt, err := s.packet(s.format.PT, s.marker, ts, payload)
	if err != nil {
		return err
	}
	s.marker = false
	if _, err := s.conn.WriteTo(pkt, net.UDPAddrFromAddrPort(s.remote)); err != nil {
		return err
	}
	s.counts.Sent++
	s.held++
	if mode, ok := s.format.speech(frame); ok {
		s.format.count(&s.counts.Said, mode)
	}
	return nil
}

// packet builds the next RTP packet; s.mu is held.
func (s *Stream) packet(pt uint8, marker bool, ts uint32, payload []byte) ([]byte, error) {
	s.line.sent(ts, len(payload), time.Now())
	return (&rtp.Packet{
		Header: rtp.Header{
			Version: 2, PayloadType: pt, Marker: marker,
			SequenceNumber: s.seq.NextSequenceNumber(), Timestamp: ts, SSRC: s.ssrc,
		},
		Payload: payload,
	}).Marshal()
}

// SendDTMF queues a key press (0–9, *, #, A–D) as RFC 4733 events.
func (s *Stream) SendDTMF(key byte) error {
	if _, err := dtmfEvent(key); err != nil {
		return err
	}
	s.mu.Lock()
	ok := s.format.DTMFPT != 0
	s.mu.Unlock()
	if !ok {
		return errors.New("对方不接受按键事件")
	}
	select {
	case s.dtmf <- key:
		return nil
	case <-s.done:
		return io.ErrClosedPipe
	default:
		return errors.New("按键太多，还没发完")
	}
}

func (s *Stream) sendKeys() {
	defer s.wg.Done()
	for {
		select {
		case <-s.done:
			return
		case key := <-s.dtmf:
			s.sendKey(key)
		}
	}
}

// sendKey sends one press: 100 ms of event packets every 20 ms, then three
// end packets, all with the timestamp of the start. Events share the voice
// clock, so the step is one voice frame.
func (s *Stream) sendKey(key byte) {
	event, _ := dtmfEvent(key)
	s.mu.Lock()
	s.dtmfBusy = true
	start, step := s.ts, uint16(Samples(s.format.Wideband))
	s.mu.Unlock()
	send := func(i int, end bool, duration uint16) {
		s.mu.Lock()
		pkt, err := s.packet(s.format.DTMFPT, i == 0, start, dtmfPayload(event, end, dtmfVolume, duration))
		remote := s.remote
		s.mu.Unlock()
		if err == nil {
			s.conn.WriteTo(pkt, net.UDPAddrFromAddrPort(remote))
		}
	}
	for i := 0; i < 5; i++ {
		send(i, false, step*uint16(i+1))
		select {
		case <-s.done:
			return
		case <-time.After(frameTime):
		}
	}
	for i := 0; i < 3; i++ {
		send(5+i, true, step*5)
	}
	s.mu.Lock()
	s.dtmfBusy = false
	s.marker = true
	if end := start + 5*uint32(step); int32(s.ts-end) < 0 {
		s.ts = end // no voice was written meanwhile: the next event or frame starts after this one
	}
	s.mu.Unlock()
}

// DTMF delivers key presses the far end sends, once each.
func (s *Stream) DTMF() <-chan byte { return s.keys }

// Close stops the stream and closes its socket. Read then returns io.EOF.
func (s *Stream) Close() error {
	s.closeOnce.Do(func() {
		close(s.done)
		s.conn.Close()
		s.wg.Wait()
		s.mu.Lock()
		s.codec.Close()
		s.mu.Unlock()
	})
	return nil
}
