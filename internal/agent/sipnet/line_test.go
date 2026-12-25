package sipnet

import (
	"net"
	"testing"

	"github.com/emiago/sipgo/sip"
)

// A connection that has ended stays so, also when sipgo's pool took it back
// just then.
func TestEndedLine(t *testing.T) {
	for name, end := range map[string]func(l *line, peer net.Conn){
		"closed here":  func(l *line, _ net.Conn) { l.Close() },
		"closed there": func(l *line, peer net.Conn) { peer.Close(); l.Read(make([]byte, 1)) },
	} {
		c, peer := net.Pipe()
		l := &line{Conn: c}
		d := dialed{l, &sip.TCPConnection{Conn: l}}
		if !d.open() {
			t.Fatalf("%s: a new one is not open", name)
		}
		end(l, peer)
		d.known.Ref(1)
		if d.open() {
			t.Errorf("%s: still open", name)
		}
	}
}
