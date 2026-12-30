package simmodem

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/f0rmatting/haobot/internal/agent/simims"
)

type controlSMS struct {
	// To is the destination phone number.
	To string `json:"to"`
	// Text is the decoded message body.
	Text string `json:"text"`
	// At is the time the modem recorded the complete message.
	At time.Time `json:"at"`
}

type controlDevice struct {
	// Name identifies the device in the hub.
	Name string `json:"name"`
	// IMEI is the modem's fixed equipment identifier.
	IMEI string `json:"imei"`
	// Number is the modem's own phone number.
	Number string `json:"number"`
	// Call is the current call state, or empty when idle.
	Call string `json:"call"`
	// Stored counts received SMS segments still in modem storage.
	Stored int `json:"stored"`
	// Sent contains complete outgoing messages in send order.
	Sent []controlSMS `json:"sent"`
}

func (h *Hub) controlSnapshot(d *Device) controlDevice {
	core, host := h.hostRegistered(d)
	d.mu.Lock()
	defer d.mu.Unlock()
	sent := make([]controlSMS, len(d.sent))
	for i, msg := range d.sent {
		sent[i] = controlSMS{To: msg.To, Text: msg.Text, At: msg.At}
	}
	call := d.callStateLocked()
	if host && call == "" {
		call = core.CallState(d.Number())
	}
	return controlDevice{
		Name: d.Name(), IMEI: d.IMEI(), Number: d.Number(), Call: call,
		Stored: len(d.inbox), Sent: sent,
	}
}

// ControlHandler lists the hub's devices and accepts simulated SMS and call events.
// audio does "cut-audio", "choke-audio" or "restore-audio" for the way from the
// gateway to the phones and pages on a device's call.
func ControlHandler(h *Hub, audio ...func(imei, action string)) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /devices", func(w http.ResponseWriter, r *http.Request) {
		if !emptyControlBody(r) {
			http.Error(w, errControlBody.Error(), http.StatusBadRequest)
			return
		}
		names := h.Names()
		devices := make([]controlDevice, 0, len(names))
		for _, name := range names {
			devices = append(devices, h.controlSnapshot(h.Device(name)))
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(devices)
	})
	if len(audio) > 0 && audio[0] != nil {
		for _, action := range []string{"cut-audio", "choke-audio", "restore-audio"} {
			mux.HandleFunc("POST /devices/{name}/"+action, func(w http.ResponseWriter, r *http.Request) {
				d := h.Device(r.PathValue("name"))
				if d == nil || !emptyControlBody(r) {
					http.Error(w, "无效请求", 400)
					return
				}
				audio[0](d.IMEI(), action)
				w.Header().Set("Content-Type", "application/json")
				io.WriteString(w, `{"ok":true}`)
			})
		}
	}
	// The module receives its cell badly, or well again.
	for _, action := range []string{"signal-weak", "signal-good"} {
		mux.HandleFunc("POST /devices/{name}/"+action, func(w http.ResponseWriter, r *http.Request) {
			d := h.Device(r.PathValue("name"))
			if d == nil || !emptyControlBody(r) {
				http.Error(w, "无效请求", http.StatusBadRequest)
				return
			}
			d.SetWeakSignal(action == "signal-weak")
			w.Header().Set("Content-Type", "application/json")
			io.WriteString(w, `{"ok":true}`)
		})
	}
	// The network takes no registration of the host any more, or does again; the
	// phones its calls are with have EVS from now on; what the host hears of
	// them has gaps, stops, or is whole again.
	for _, action := range []string{"ims-down", "ims-up", "ims-evs", "line-lossy", "line-dead", "line-good"} {
		mux.HandleFunc("POST /devices/{name}/"+action, func(w http.ResponseWriter, r *http.Request) {
			d := h.Device(r.PathValue("name"))
			if d == nil || !emptyControlBody(r) || h.Core() == nil {
				http.Error(w, "无效请求", http.StatusBadRequest)
				return
			}
			switch action {
			case "ims-down":
				h.Core().RejectRegister(http.StatusForbidden)
				h.Core().Deregister(d.Number())
			case "ims-up":
				h.Core().RejectRegister(0)
			case "ims-evs":
				h.Core().SetEVS(simims.EVSByPhone)
			case "line-lossy":
				h.Core().SetLine(simims.LineLossy)
			case "line-dead":
				h.Core().SetLine(simims.LineDead)
			case "line-good":
				h.Core().SetLine(simims.LineGood)
			}
			w.Header().Set("Content-Type", "application/json")
			io.WriteString(w, `{"ok":true}`)
		})
	}
	for _, action := range []string{"sms", "flash", "call", "answer", "hangup"} {
		mux.HandleFunc("POST /devices/{name}/"+action, func(w http.ResponseWriter, r *http.Request) {
			d := h.Device(r.PathValue("name"))
			if d == nil {
				http.Error(w, "找不到模拟模组", http.StatusNotFound)
				return
			}
			err := h.applyControl(w, r, d, action)
			switch {
			case errors.Is(err, ErrBusy):
				http.Error(w, "模组已有通话", http.StatusConflict)
			case errors.Is(err, ErrNoCall):
				http.Error(w, "没有可执行此操作的通话", http.StatusConflict)
			case err != nil:
				http.Error(w, err.Error(), http.StatusBadRequest)
			default:
				w.Header().Set("Content-Type", "application/json")
				io.WriteString(w, `{"ok":true}`)
			}
		})
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, hasOrigin := r.Header["Origin"]; hasOrigin || !allowedControlHost(r.Host) {
			http.Error(w, "请求来源不受信任", http.StatusForbidden)
			return
		}
		mux.ServeHTTP(w, r)
	})
}

// allowedControlHost matches a local HTTP host with an optional numeric port.
func allowedControlHost(authority string) bool {
	authority = strings.ToLower(authority)
	for _, host := range []string{"127.0.0.1", "[::1]", "localhost"} {
		if authority == host {
			return true
		}
		if port, ok := strings.CutPrefix(authority, host+":"); ok {
			_, err := strconv.ParseUint(port, 10, 16)
			return err == nil
		}
	}
	return false
}

var errControlBody = errors.New("请求格式错误")

func emptyControlBody(r *http.Request) bool {
	if r.Body == nil {
		return true
	}
	_, err := io.CopyN(io.Discard, r.Body, 1)
	return err == io.EOF
}

// applyControl acts on d. Calls and SMS of a device whose host registered
// with the simulated IMS core go through the core; the rest go through the
// module.
func (h *Hub) applyControl(w http.ResponseWriter, r *http.Request, d *Device, action string) error {
	core, host := h.hostRegistered(d)
	if host {
		d.mu.Lock()
		host = d.call == nil // a module call still going keeps the module's way
		d.mu.Unlock()
	}
	if action == "answer" || action == "hangup" {
		var from string
		if action == "hangup" && host && r.Body != nil {
			body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
			if err != nil {
				return errControlBody
			}
			if len(strings.TrimSpace(string(body))) > 0 {
				var in struct {
					From string `json:"from"`
				}
				if json.Unmarshal(body, &in) != nil {
					return errControlBody
				}
				from = in.From
			}
		} else if !emptyControlBody(r) {
			return errControlBody
		}
		if host {
			var err error
			if action == "answer" {
				err = core.Answer(d.Number())
			} else if from != "" {
				err = core.HangupFrom(d.Number(), from)
			} else {
				err = core.Hangup(d.Number())
			}
			if errors.Is(err, simims.ErrNoCall) {
				return ErrNoCall
			}
			return err
		}
		if action == "answer" {
			return d.RemoteAnswer()
		}
		return d.RemoteHangup()
	}
	var in struct {
		// From is required and can be empty for a call with no caller ID.
		From *string `json:"from"`
		// Text is the incoming SMS body.
		Text *string `json:"text"`
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
	if err != nil || json.Unmarshal(body, &in) != nil || in.From == nil {
		return errControlBody
	}
	if action == "call" {
		if host {
			if core.CallCount(d.Number()) >= 2 {
				return ErrBusy
			}
			return core.Invite(d.Number(), *in.From)
		}
		return d.IncomingCall(*in.From)
	}
	if *in.From == "" || in.Text == nil {
		return errControlBody
	}
	if core != nil && core.TakesSMS(d.Number()) {
		return d.receiveByIMS(core, *in.From, *in.Text, action == "flash")
	}
	if action == "flash" {
		return d.ReceiveFlash(*in.From, *in.Text)
	}
	return d.ReceiveSMS(*in.From, *in.Text)
}
