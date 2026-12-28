package modem

import (
	"bufio"
	"fmt"
	"io"
	"net"
	"slices"
	"strings"
	"sync"
	"testing"
)

// callModem answers AT+CLCC with calls and records every other command.
func callModem(t *testing.T, calls ...Call) (*Modem, func() []string) {
	t.Helper()
	host, device := net.Pipe()
	s := NewSession(host)
	t.Cleanup(func() { s.Close() })
	var mu sync.Mutex
	var sent []string
	go func() {
		r := bufio.NewReader(device)
		for {
			cmd, err := r.ReadString('\r')
			if err != nil {
				return
			}
			cmd = strings.TrimSpace(cmd)
			if cmd == "AT+CLCC" {
				for _, c := range calls {
					in := 0
					if c.Incoming {
						in = 1
					}
					fmt.Fprintf(device, "\r\n+CLCC: %d,%d,%d,0,0,\"%s\",129\r\n", c.ID, in, c.State, c.Number)
				}
			} else {
				mu.Lock()
				sent = append(sent, cmd)
				mu.Unlock()
			}
			io.WriteString(device, "\r\nOK\r\n")
		}
	}()
	return New(s), func() []string {
		mu.Lock()
		defer mu.Unlock()
		return slices.Clone(sent)
	}
}

func TestHoldCallSendsOneSwap(t *testing.T) {
	active, held := Call{ID: 1, State: CallActive, Number: "10010"}, Call{ID: 2, State: CallHeld, Number: "10086"}
	waiting := Call{ID: 2, State: CallWaiting, Incoming: true, Number: "10086"}
	for _, tt := range []struct {
		name  string
		calls []Call
		id    int
		hold  bool
		want  []string
		fails bool
	}{
		{"hold", []Call{active}, 1, true, []string{"AT+CHLD=2"}, false},
		{"resume", []Call{held}, 2, false, []string{"AT+CHLD=2"}, false},
		{"swap", []Call{active, held}, 2, false, []string{"AT+CHLD=2"}, false},
		{"held already", []Call{active, held}, 2, true, nil, false},
		{"active already", []Call{active, held}, 1, false, nil, false},
		{"one waits", []Call{active, waiting}, 1, true, nil, true},
		{"gone", []Call{active}, 2, false, nil, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			m, sent := callModem(t, tt.calls...)
			if err := m.HoldCall(t.Context(), tt.id, tt.hold); (err != nil) != tt.fails {
				t.Errorf("HoldCall = %v", err)
			}
			if got := sent(); !slices.Equal(got, tt.want) {
				t.Errorf("sent %q, want %q", got, tt.want)
			}
		})
	}
}
