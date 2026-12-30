package simmodem

import (
	"bufio"
	"bytes"
	"fmt"
	"io"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Commands arrive on a pipe. Replies and URCs share a buffered return path:
// injecting an SMS can finish even when the host is not currently reading.
type atPort struct {
	commands *io.PipeWriter
	input    *io.PipeReader // the command loop's end of commands
	done     chan struct{}
	device   *Device
	storage  string // read store selected by the command loop

	ready  *sync.Cond // guards output and closed
	output bytes.Buffer
	closed bool
}

func newATPort(d *Device) *atPort {
	input, commands := io.Pipe()
	p := &atPort{
		commands: commands, input: input, done: make(chan struct{}), device: d,
		storage: "ME", ready: sync.NewCond(new(sync.Mutex)),
	}
	go func() {
		p.serve(bufio.NewReader(input))
		input.Close()
		p.ready.L.Lock()
		p.closed = true
		p.ready.Broadcast()
		p.ready.L.Unlock()
		d.mu.Lock()
		d.port = nil
		if d.call != nil && d.call.Incoming {
			d.call.stopTimer()
		}
		d.mu.Unlock()
		close(p.done)
	}()
	return p
}

// Read returns bytes from command replies and unsolicited notifications.
func (p *atPort) Read(b []byte) (int, error) {
	p.ready.L.Lock()
	defer p.ready.L.Unlock()
	for p.output.Len() == 0 && !p.closed && len(b) > 0 {
		p.ready.Wait()
	}
	// What was answered before the port went away is still read, like the
	// OK a module sends before it drops off USB to reboot.
	if p.output.Len() == 0 && p.closed {
		return 0, io.EOF
	}
	return p.output.Read(b)
}

// Write sends AT commands or SMS submission data to the device.
func (p *atPort) Write(b []byte) (int, error) { return p.commands.Write(b) }

// Close waits for the command loop to exit and release the port.
func (p *atPort) Close() error {
	err := p.commands.Close()
	<-p.done
	return err
}

// emit enqueues a whole frame under one lock, including multi-line replies.
func (p *atPort) emit(frame string) {
	p.ready.L.Lock()
	p.output.WriteString(frame)
	p.ready.Broadcast()
	p.ready.L.Unlock()
}

func (p *atPort) serve(r *bufio.Reader) {
	rebootAt := false // a reboot is due once the drop delay has passed
	for {
		cmd, err := r.ReadString('\r')
		if err != nil {
			return
		}
		if p.device.Hung() {
			continue
		}
		cmd = strings.TrimSpace(cmd)
		if arg, ok := strings.CutPrefix(cmd, "AT+CMGS="); ok {
			if !p.readSubmit(r, arg) {
				return
			}
			continue
		}
		p.emit("\r\n" + p.answer(cmd) + "\r\n")
		if cmd == "AT+CFUN=1,1" && !rebootAt {
			d := p.device
			d.mu.Lock()
			refuse, delay := d.refuseReboot, d.dropDelay
			d.mu.Unlock()
			switch {
			case refuse:
			case delay > 0:
				// Still answering for a while after the OK, like a real
				// EC20 before it drops off USB, whether or not the host
				// keeps this port open.
				rebootAt = true
				time.AfterFunc(delay, d.dropAndReboot)
			default:
				d.reboot()
				return // the port goes away with the reboot
			}
		}
	}
}

func (p *atPort) answer(cmd string) string {
	d := p.device
	const ok = "\r\nOK"
	switch cmd {
	case "AT+CLCC":
		return d.listCalls()
	case "ATA":
		return d.answerIncoming()
	case "AT+CHUP":
		d.mu.Lock()
		d.endCallLocked()
		d.mu.Unlock()
		return "OK"
	case "AT+QPCMV=1,0", "AT+QPCMV=0":
		d.setVoiceUSB(cmd == "AT+QPCMV=1,0")
		return "OK"
	case "ATI":
		return "Quectel\r\nEC20F\r\nRevision: EC20CEFAGR08A03M4G" + ok
	case "AT+CGSN":
		return d.IMEI() + ok
	case "AT+CIMI":
		return d.IMSI() + ok
	case `AT+QCFG="ims"`:
		return d.imsQuery() + ok
	case "AT+CGCONTRDP=5":
		return d.contextDetails() + ok
	case "AT+CGCONTRDP":
		return d.allContexts() + ok
	case "AT+QCCID":
		return "+QCCID: 898600000000000010" + d.suffix + ok
	case "AT+CNUM":
		return `+CNUM: "","` + d.Number() + `",129` + ok
	case "AT+CSCA?":
		return `+CSCA: "+8613800000000",145` + ok
	case "AT+CPIN?":
		return "+CPIN: READY" + ok
	case `AT+QPINC="SC"`:
		return `+QPINC: "SC",3,10` + ok
	case `AT+CLCK="SC",2`:
		return "+CLCK: 0" + ok
	case "AT+CSQ":
		return "+CSQ: 23,99" + ok
	case "AT+COPS?":
		return `+COPS: 0,0,"CHINA MOBILE",7` + ok
	case "AT+CEREG?", "AT+CREG?":
		return strings.TrimSuffix(cmd[2:], "?") + ": 0,1" + ok
	case "AT+CFUN?":
		return "+CFUN: 1" + ok
	case `AT+QMBNCFG="list"`:
		return `+QMBNCFG: "List",0,0,0,"ROW_Generic_3GPP",0x0501081F,202307241` + "\r\n" +
			`+QMBNCFG: "List",3,1,1,"Volte_OpenMkt-Commercial-CMCC",0x05012071,202303133` + ok
	case "AT+CFUN=1,1":
		d.mu.Lock()
		refuse := d.refuseReboot
		d.mu.Unlock()
		if refuse {
			return "ERROR"
		}
		return "OK" // then reboots, see serve
	case "AT+CGATT?":
		return "+CGATT: 1" + ok
	case "AT+CGDCONT?":
		return `+CGDCONT: 1,"IP","cmnet"` + ok
	case "AT+CGPADDR=1":
		return `+CGPADDR: 1,"192.0.2.1"` + ok
	case `AT+QCFG="nwscanmode"`:
		return `+QCFG: "nwscanmode",3` + ok
	case `AT+QURCCFG="urcport"`:
		return `+QURCCFG: "urcport","usbat"` + ok
	case "AT+QNWINFO":
		return `+QNWINFO: "FDD LTE","46000","LTE BAND 3",1650` + ok
	case `AT+QENG="servingcell"`:
		d.mu.Lock()
		weak := d.weakSignal
		d.mu.Unlock()
		radio := "-85,-10,-65,20"
		if weak {
			radio = "-119,-18,-95,-4"
		}
		return `+QENG: "servingcell","NOCONN","LTE","FDD",460,00,1A2B,1,1650,3,5,5,1A,` + radio + ok
	case "AT+CMEE?":
		return "+CMEE: 2" + ok
	case "AT+CPMS?":
		store := fmt.Sprintf(`"ME",%d,%d`, d.Stored(), storageCapacity)
		return "+CPMS: " + store + "," + store + "," + store + ok
	case "AT+CMGL=4":
		if p.storage == "ME" {
			return d.listSMS() + "OK"
		}
	}
	if number, ok := strings.CutPrefix(cmd, "ATD"); ok && strings.HasSuffix(number, ";") {
		return d.dial(strings.TrimSuffix(number, ";"))
	}
	if arg, ok := strings.CutPrefix(cmd, "AT+CCFC="); ok {
		return d.forwardingCommand(arg)
	}
	if arg, ok := strings.CutPrefix(cmd, "AT+CSIM="); ok {
		return d.csim(arg)
	}
	if arg, ok := strings.CutPrefix(cmd, `AT+QCFG="ims",`); ok {
		return d.setIMSMode(arg)
	}
	if arg, ok := strings.CutPrefix(cmd, "AT+CPMS="); ok {
		first, _, _ := strings.Cut(arg, ",")
		p.storage = strings.Trim(first, `"`)
	}
	if arg, ok := strings.CutPrefix(cmd, "AT+CMGD="); ok {
		index, err := strconv.Atoi(arg)
		if err != nil || p.storage != "ME" || !d.deleteSMS(index) {
			return "ERROR"
		}
	}
	return "OK"
}

// readSubmit consumes the PDU through Ctrl-Z or cancels input on ESC.
func (p *atPort) readSubmit(r *bufio.Reader, arg string) bool {
	length, err := strconv.Atoi(arg)
	if err != nil || length <= 0 {
		p.emit("\r\nERROR\r\n")
		return true
	}
	p.emit("\r\n> ")
	var payload strings.Builder
	for {
		b, err := r.ReadByte()
		if err != nil {
			return false
		}
		switch b {
		case 0x1a:
			if p.device.hang() {
				return true
			}
			ref, err := p.device.submitSMS(payload.String(), length)
			if err != nil {
				p.emit("\r\nERROR\r\n")
			} else {
				p.emit(fmt.Sprintf("\r\n+CMGS: %d\r\nOK\r\n", ref))
			}
			return true
		case 0x1b:
			p.emit("\r\nOK\r\n")
			return true
		default:
			payload.WriteByte(b)
		}
	}
}
