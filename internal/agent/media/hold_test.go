package media

import (
	"io"
	"net"
	"net/netip"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestSDPHold(t *testing.T) {
	offer, err := ParseSDP([]byte(strings.Join([]string{
		"v=0",
		"o=- 12345 2 IN IP6 fd8a:1::1",
		"s=-",
		"c=IN IP6 fd8a:1::1",
		"t=0 0",
		"m=video 50998 RTP/AVP 113",
		"a=rtpmap:113 H264/90000",
		"m=audio 40000 RTP/AVP 104 102",
		"a=rtpmap:104 AMR-WB/16000",
		"a=rtpmap:102 AMR/8000",
		"a=curr:qos local sendrecv",
		"a=curr:qos remote sendrecv",
		"a=des:qos mandatory local sendrecv",
		"a=des:qos mandatory remote sendrecv",
		"a=conf:qos remote sendrecv",
		"a=sendrecv",
		"",
	}, "\r\n")), false)
	if err != nil {
		t.Fatal(err)
	}
	ans, _, err := Answer(offer, netip.MustParseAddr("fd8a:2::1"), 40002)
	if err != nil {
		t.Fatal(err)
	}
	hold := ans.Hold("sendonly")
	if hold.ID != ans.ID || hold.Version != ans.Version+1 {
		t.Fatalf("version: got id=%d ver=%d, want id=%d ver=%d", hold.ID, hold.Version, ans.ID, ans.Version+1)
	}
	if hold.Direction != "sendonly" || hold.Precondition || hold.Confirm {
		t.Fatalf("unexpected hold SDP fields: %+v", hold)
	}
	if !slices.Equal(hold.Formats, ans.Formats) || hold.Lines() != 2 {
		t.Fatalf("formats/lines changed: formats=%+v lines=%d", hold.Formats, hold.Lines())
	}
	raw := string(hold.Bytes())
	if !strings.Contains(raw, "a=sendonly\r\n") || !strings.Contains(raw, "m=video 0 RTP/AVP 113\r\n") {
		t.Fatalf("hold SDP bytes:\n%s", raw)
	}

	inactive := hold.Hold("inactive")
	if inactive.Version != hold.Version+1 || !strings.Contains(string(inactive.Bytes()), "a=inactive\r\n") {
		t.Fatalf("inactive SDP:\n%s", inactive.Bytes())
	}

	resume := inactive.Hold("")
	if resume.Version != inactive.Version+1 || !strings.Contains(string(resume.Bytes()), "a=sendrecv\r\n") {
		t.Fatalf("resume SDP:\n%s", resume.Bytes())
	}
}

func TestStreamReadFrameDrainAndMute(t *testing.T) {
	c1, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	c2, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		c1.Close()
		t.Fatal(err)
	}
	defer c2.Close()

	s, err := NewStream(c1, netip.MustParseAddrPort(c2.LocalAddr().String()), Format{Wideband: true, PT: 104}, Rate)
	if err == ErrNoCodec {
		c1.Close()
		t.Skip(err)
	}
	if err != nil {
		c1.Close()
		t.Fatal(err)
	}
	defer s.Close()

	stop := make(chan struct{})
	if f, err := s.ReadFrame(stop); err != nil || len(f) != FrameBytes {
		t.Fatalf("ReadFrame got len=%d err=%v", len(f), err)
	}
	close(stop)
	err = nil
	for i := 0; i < 100 && err == nil; i++ { // it may still give a frame it has
		_, err = s.ReadFrame(stop)
	}
	if err != io.EOF {
		t.Fatalf("ReadFrame after stop got err=%v, want EOF", err)
	}
	// Stream must still be alive and readable after ReadFrame returns EOF.
	open := make(chan struct{})
	if f, err := s.ReadFrame(open); err != nil || len(f) != FrameBytes {
		t.Fatalf("stream died after caller stop: len=%d err=%v", len(f), err)
	}

	// SetMuted stops outbound RTP and restores with Marker bit on unmute.
	pcmFrame := make([]byte, FrameBytes)
	if _, err := s.Write(pcmFrame); err != nil {
		t.Fatal(err)
	}
	if s.Counts().Sent != 1 {
		t.Fatalf("expected 1 sent, got %d", s.Counts().Sent)
	}
	s.SetMuted(true)
	if _, err := s.Write(pcmFrame); err != nil {
		t.Fatal(err)
	}
	if s.Counts().Sent != 1 || s.Counts().Held != 1 {
		t.Fatalf("expected muted write held: %+v", s.Counts())
	}
	s.SetMuted(false)
	s.mu.Lock()
	marker := s.marker
	s.mu.Unlock()
	if !marker {
		t.Fatal("expected RTP marker set on unmute")
	}
	if _, err := s.Write(pcmFrame); err != nil {
		t.Fatal(err)
	}
	if s.Counts().Sent != 2 {
		t.Fatalf("expected 2 sent after unmute, got %d", s.Counts().Sent)
	}

	// Drain clears queued frames without blocking or closing.
	time.Sleep(80 * time.Millisecond)
	s.Drain()
	if len(s.frames) > 1 { // one may have come since
		t.Fatalf("expected empty frames after Drain, got %d", len(s.frames))
	}
}
