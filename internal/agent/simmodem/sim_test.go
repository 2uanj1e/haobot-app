package simmodem_test

import (
	"bufio"
	"fmt"
	"io"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/f0rmatting/haobot/internal/agent/modem"
	"github.com/f0rmatting/haobot/internal/agent/pdu"
	"github.com/f0rmatting/haobot/internal/agent/simmodem"
)

// TestATDialogue checks AT replies, exclusive access and SMS storage after reopening the port.
func TestATDialogue(t *testing.T) {
	hub := simmodem.NewHub(2)
	if names := hub.Names(); !slices.Equal(names, []string{"sim0", "sim1"}) || hub.Device("sim2") != nil {
		t.Fatalf("unexpected device inventory: %v", names)
	}
	dev := hub.Device("sim0")
	open := func() (io.ReadWriteCloser, *bufio.Reader) {
		t.Helper()
		port, err := hub.Open("sim0")
		if err != nil {
			t.Fatal(err)
		}
		timer := time.AfterFunc(20*time.Second, func() { port.Close() })
		t.Cleanup(func() { timer.Stop(); port.Close() })
		return port, bufio.NewReader(port)
	}
	port, reader := open()
	if second, err := hub.Open("sim0"); err == nil {
		second.Close()
		t.Fatal("opened an occupied AT port")
	}
	line := func() string {
		t.Helper()
		for {
			s, err := reader.ReadString('\n')
			if err != nil {
				t.Fatal(err)
			}
			if s = strings.TrimRight(s, "\r\n"); s != "" {
				return s
			}
		}
	}
	command := func(cmd string) []string {
		t.Helper()
		if _, err := io.WriteString(port, cmd+"\r"); err != nil {
			t.Fatal(err)
		}
		var lines []string
		for {
			s := line()
			lines = append(lines, s)
			if s == "OK" || s == "ERROR" {
				return lines
			}
		}
	}
	for _, tc := range []struct {
		cmd  string
		want []string
	}{
		{"ATI", []string{"Quectel", "EC20F", "Revision: EC20CEFAGR08A03M4G", "OK"}},
		{"AT+NOSUCH", []string{"OK"}},
		{"AT+CPIN?", []string{"+CPIN: READY", "OK"}},
		{"AT+CSQ", []string{"+CSQ: 23,99", "OK"}},
		{"AT+COPS?", []string{`+COPS: 0,0,"CHINA MOBILE",7`, "OK"}},
		{"AT+CEREG?", []string{"+CEREG: 0,1", "OK"}},
		{"AT+CREG?", []string{"+CREG: 0,1", "OK"}},
		{"AT+CFUN?", []string{"+CFUN: 1", "OK"}},
		{`AT+QCFG="nwscanmode"`, []string{`+QCFG: "nwscanmode",3`, "OK"}},
		{`AT+QURCCFG="urcport"`, []string{`+QURCCFG: "urcport","usbat"`, "OK"}},
	} {
		if got := command(tc.cmd); !slices.Equal(got, tc.want) {
			t.Fatalf("%s = %q, want %q", tc.cmd, got, tc.want)
		}
	}
	before := time.Now().Truncate(time.Second)
	if err := dev.ReceiveSMS("10690000", "测试"); err != nil {
		t.Fatal(err)
	}
	if got := line(); got != `+CMTI: "ME",1` {
		t.Fatalf("notification = %q", got)
	}
	if err := port.Close(); err != nil {
		t.Fatal(err)
	}
	port, reader = open()
	if got := dev.Stored(); got != 1 {
		t.Fatalf("stored after reopen = %d, want 1", got)
	}
	if got := command("AT+CPMS?"); !slices.Equal(got, []string{`+CPMS: "ME",1,255,"ME",1,255,"ME",1,255`, "OK"}) {
		t.Fatalf("CPMS = %q", got)
	}
	got := command("AT+CMGL=4")
	if len(got) != 3 || !strings.HasPrefix(got[0], "+CMGL: 1,0,,") || got[2] != "OK" {
		t.Fatalf("CMGL = %q", got)
	}
	seg, err := pdu.Decode(got[1])
	if err != nil {
		t.Fatal(err)
	}
	_, offset := seg.SentAt.Zone()
	if seg.Sender != "10690000" || seg.Text != "测试" || offset != 8*3600 || seg.SentAt.Before(before) || seg.SentAt.After(time.Now()) {
		t.Fatalf("stored SMS-DELIVER = %+v", seg)
	}
}

// A module whose own VoLTE is off takes the message and then answers nothing,
// on a port opened afresh neither, as a real one did.
func TestSendHangsWithoutIMS(t *testing.T) {
	// In a bubble 300 ms without an answer pass only when nobody is at one.
	synctest.Test(t, func(t *testing.T) {
		hub := simmodem.NewHub(1)
		dev := hub.Device("sim0")
		var port io.ReadWriteCloser
		var got chan string
		open := func() {
			t.Helper()
			p, err := hub.Open("sim0")
			if err != nil {
				t.Fatal(err)
			}
			port, got = p, make(chan string, 64)
			go func(got chan<- string) {
				for r := bufio.NewReader(p); ; {
					s, err := r.ReadString('\n')
					if err != nil {
						close(got)
						return
					}
					got <- strings.TrimSpace(s)
				}
			}(got)
		}
		answers := func(cmd string) bool {
			t.Helper()
			if _, err := io.WriteString(port, cmd); err != nil {
				t.Fatal(err)
			}
			for {
				select {
				case s := <-got:
					if s == "OK" {
						return true
					}
				case <-time.After(300 * time.Millisecond):
					return false
				}
			}
		}
		open()
		pdus, err := modem.EncodeSubmit("13900000002", "你好")
		if err != nil {
			t.Fatal(err)
		}
		send := fmt.Sprintf("AT+CMGS=%d\r%s\x1a", pdus[0].Length, pdus[0].Hex)
		if !answers(send) || !answers(`AT+QCFG="ims",2`+"\r") || dev.Hung() {
			t.Fatal("no answer before the hang")
		}
		if answers(send) || !dev.Hung() || answers("AT\r") {
			t.Error("it still answers")
		}
		port.Close()
		open()
		defer port.Close()
		if answers("AT\r") {
			t.Error("it answers again")
		}
		if n := len(dev.Sent()); n != 1 {
			t.Errorf("%d messages sent, want the first", n)
		}
	})
}
