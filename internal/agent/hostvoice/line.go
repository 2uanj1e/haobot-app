package hostvoice

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/netip"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/f0rmatting/haobot/internal/agent/aka"
	"github.com/f0rmatting/haobot/internal/agent/ims"
	"github.com/f0rmatting/haobot/internal/agent/imsnet"
	"github.com/f0rmatting/haobot/internal/agent/modem"
	"github.com/f0rmatting/haobot/internal/agent/pcm"
	"github.com/f0rmatting/haobot/internal/agent/qmi"
	"github.com/f0rmatting/haobot/internal/agent/service"
)

// pcscfCID is the module's context id of the ims connection.
const pcscfCID = int(qmi.IMSProfile)

// How long the module's own IMS must have stayed off, while the module is
// registered on the network, before a new line first registers, and how
// often that is checked; tests shorten them. A real module's own IMS can
// come up a while after a reboot.
var (
	settleUSB, settleSim = 45 * time.Second, time.Second
	settlePoll           = 5 * time.Second
)

// statsEvery is how often a line logs its registration and traffic.
var statsEvery = time.Hour

// stopBudget covers wwan-go's own budgets for stopping the call and
// releasing its client ids (5 s each): cut short, the module keeps the ids
// until it restarts.
const stopBudget = 12 * time.Second

// How often a line looks for packets its network stack dropped, and how
// long it says no more after a line about them.
const dropsEvery, dropsPause = 5 * time.Second, time.Minute

// backoff is how long the line waits before bringing a failed data
// connection up again, the same steps as the UA's registration retries.
var backoff = []time.Duration{10 * time.Second, 30 * time.Second, time.Minute, 2 * time.Minute, 5 * time.Minute}

var (
	errNotRegistered = errors.New("主机还没登记上 IMS，暂时不能打电话")
	errNoSMSYet      = errors.New("主机还没登记上 IMS，暂时不能发短信")
)

// line is one host voice line.
type line struct {
	name    string
	link    qmi.Link
	env     service.HostVoiceEnv
	settle  time.Duration
	settled atomic.Bool   // the first check of the module's own IMS has passed
	kept    int           // ISIM reads that may have left a client id with the module; session's own
	every   time.Duration // statsEvery when the line was made
	quality Quality       // as Factory has it
	rate    int           // of the calls' PCM
	log     *slog.Logger

	ctx    context.Context
	cancel context.CancelFunc
	done   chan struct{} // run has returned

	changes chan struct{}
	closing atomic.Pointer[modem.Modem] // while Close holds the session goroutine

	bytesIn, bytesOut atomic.Uint64 // IP packets on the ims connection

	mu       sync.Mutex
	id       modem.Identity    // read at the first session that can
	as       ims.Identity      // what to register as, once the SIM has told
	cell     modem.ServingCell // read at the start of each session, for P-Access-Network-Info
	ua       *ims.UA
	feed     *feed
	state    service.HostVoiceState
	lastNote string    // "ok" or "fail", so each is noted once in a row
	until    time.Time // the registration's end the UA last reported, to count refreshes

	waits *waits // shared with the lines before and after this one
}

// waits keeps by IMSI what the network asked for, so a new connection, or a
// new line on the same SIM, made when the AT session restarts, keeps to it.
type waits struct {
	mu    sync.Mutex
	bySIM map[string]*ims.Waits
}

func (w *waits) of(imsi string) *ims.Waits {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.bySIM == nil {
		w.bySIM = map[string]*ims.Waits{}
	}
	if w.bySIM[imsi] == nil {
		w.bySIM[imsi] = &ims.Waits{}
	}
	return w.bySIM[imsi]
}

var _ service.HostVoice = (*line)(nil)

func newLine(name string, link qmi.Link, env service.HostVoiceEnv, settle time.Duration, w *waits, log *slog.Logger) *line {
	l := &line{
		name: name, link: link, env: env, settle: settle, waits: w, every: statsEvery, log: log,
		done: make(chan struct{}), changes: make(chan struct{}, 1), rate: pcm.Wide,
		state: service.HostVoiceState{Since: time.Now()},
	}
	l.env.Modem = nil // only valid while the factory ran
	l.ctx, l.cancel = context.WithCancel(context.Background())
	return l
}

func (l *line) notify() {
	select {
	case l.changes <- struct{}{}:
	default:
	}
}

// run keeps a data connection and a UA on it until Close.
func (l *line) run() {
	defer close(l.done)
	go l.stats()
	if l.link == nil && !l.openLink() {
		return
	}
	defer l.link.Close()
	go l.pump()
	failures := 0
	for {
		registered, err := l.session(l.ctx)
		if l.ctx.Err() != nil {
			return
		}
		if registered {
			failures = 0
		}
		l.failed(err)
		wait := backoff[min(failures, len(backoff)-1)]
		failures++
		l.mu.Lock()
		imsi := l.id.IMSI
		l.mu.Unlock()
		if imsi != "" { // a new connection must not cut the network's wait short
			wait = max(wait, time.Until(l.waits.of(imsi).Until()))
		}
		select {
		case <-l.ctx.Done():
			return
		case <-time.After(wait):
		}
	}
}

// openLink opens the QMI port the factory could not, retrying with the
// backoff. It opens it on the session goroutine, so the AT port's USB
// handle it borrows stays open meanwhile. It reports false when the line
// closes first.
func (l *line) openLink() bool {
	failures := 0
	for {
		var link qmi.Link
		err := l.env.Do(l.ctx, func(context.Context, *modem.Modem) error {
			var err error
			link, err = openQMI(l.env.Transport, l.env.Port)
			return err
		})
		if err == nil {
			l.link = link
			return true
		}
		if l.ctx.Err() != nil {
			return false
		}
		l.failed(fmt.Errorf("主机通话的数据口打不开：%w", err))
		wait := backoff[min(failures, len(backoff)-1)]
		failures++
		select {
		case <-l.ctx.Done():
			return false
		case <-time.After(wait):
		}
	}
}

// session brings up the data connection, the network stack and the UA,
// and runs them until the connection drops or the line closes. It reports
// whether the UA registered.
func (l *line) session(ctx context.Context) (bool, error) {
	if err := l.moduleIMSOff(ctx); err != nil {
		return false, err
	}
	id, err := l.identity(ctx)
	if err != nil {
		return false, fmt.Errorf("读不到 SIM 身份：%w", err)
	}
	asked := l.waits.of(id.IMSI)
	if at := asked.Until(); time.Now().Before(at) {
		return false, fmt.Errorf("网络要求过一阵再登记，还要等 %d 秒", int(time.Until(at).Seconds()))
	}
	l.readCell(ctx)
	as, guess := l.registerAs(ctx, id) // before the data connection takes the QMI port
	ds, err := qmi.StartData(ctx, l.link, "ims", qmi.IMSProfile)
	if err != nil {
		return false, fmt.Errorf("ims 数据连接拉不起来：%w", err)
	}
	defer func() {
		sctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), stopBudget)
		defer cancel()
		if err := ds.Stop(sctx); err != nil {
			l.log.Warn("ims 数据连接没停干净", "err", err)
		}
	}()
	pcscf, err := PickPCSCF(ds.PCSCF, func() ([]netip.Addr, error) {
		var list []netip.Addr
		err := l.env.Do(ctx, func(ctx context.Context, m *modem.Modem) error {
			var err error
			list, err = m.PCSCF(ctx, pcscfCID)
			return err
		})
		return list, err
	})
	if err != nil {
		return false, fmt.Errorf("读不到 P-CSCF：%w", err)
	}

	f := newFeed(l.link, &l.bytesOut)
	st, err := imsnet.New(f, imsnet.Config{Addr: ds.Addr.Addr(), MTU: ds.MTU})
	if err != nil {
		f.Close()
		return false, err
	}
	defer st.Close()
	stopWatch, watched := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(watched)
		l.watchDrops(stopWatch, func() map[string]int {
			drops := st.Drops()
			drops["主机来不及收"] = int(f.lost.Load())
			return drops
		}, dropsEvery, dropsPause)
	}()
	defer func() { close(stopWatch); <-watched }()
	ua, err := ims.New(ims.Config{
		Identity: as,
		Net:      st, PCSCF: pcscf, Auth: l, Log: l.log,
		AccessInfo: l.accessInfo,
		Trace:      func(line string) { l.log.Info("主机 IMS 信令", "summary", line) }, // l.log has line=<name>
		// Every REGISTER but a deregistration checks again that the
		// module's own IMS is off: it may come back after a while.
		Precheck: l.moduleIMSOff,
		SMS:      l.env.SMS, SteadyVoice: l.quality == Standard, EVS: l.quality == EVS, Rate: l.rate,
		Waits: asked,
		Scrub: func(s string) string { return Scrub(s, id, as) },
	})
	if err != nil {
		return false, err
	}
	uaCtx, stopUA := context.WithCancel(ctx)
	defer stopUA()
	runDone := make(chan error, 1)
	go func() { runDone <- ua.Run(uaCtx) }()
	l.mu.Lock()
	l.ua, l.feed = ua, f
	l.mu.Unlock()
	l.notify()
	defer func() {
		l.mu.Lock()
		l.ua, l.feed = nil, nil
		l.state.Registered = false
		l.mu.Unlock()
		l.notify()
	}()

	registered := false
	for {
		select {
		case <-ua.Changes():
			state := ua.State()
			if l.follow(state) {
				registered = true
			}
			l.notify()
			if guess && state.Refused {
				// Perhaps for the guess: end the session, so the next one
				// reads the ISIM again.
				stopUA()
				<-runDone
				return registered, errors.New(state.Err)
			}
		case <-ds.Down():
			stopUA()
			<-runDone
			return registered, errors.New("ims 数据连接断了")
		case <-ctx.Done():
			stopUA()
			<-runDone // the UA hangs up and deregisters, in at most 7 s
			return registered, ctx.Err()
		case err := <-runDone:
			if err == nil {
				err = errors.New("IMS 客户端停了")
			}
			return registered, err
		}
	}
}

// readCell keeps the module's serving cell for P-Access-Network-Info. A
// REGISTER goes without it when the cell cannot be read.
func (l *line) readCell(ctx context.Context) {
	var cell modem.ServingCell
	err := l.env.Do(ctx, func(ctx context.Context, m *modem.Modem) error {
		st, err := m.ReadStatus(ctx)
		cell = st.Cell
		return err
	})
	if err != nil {
		cell = modem.ServingCell{}
	}
	l.mu.Lock()
	l.cell = cell
	l.mu.Unlock()
}

func (l *line) accessInfo() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return AccessInfo(l.cell)
}

// moduleIMSOff checks that the module's VoLTE setting is still 2 and its
// own IMS not ready: the host must not register the number while the
// module has it. The line's first check also waits until that has held for
// l.settle while the module is registered on the network.
func (l *line) moduleIMSOff(ctx context.Context) error {
	var since time.Time // when the module was first seen registered with its IMS off
	for {
		var mode int
		var ready, registered bool
		err := l.env.Do(ctx, func(ctx context.Context, m *modem.Modem) error {
			var err error
			if mode, ready, err = m.IMSMode(ctx); err != nil || l.settled.Load() {
				return err
			}
			st, err := m.ReadStatus(ctx)
			registered = st.Registered
			return err
		})
		switch {
		case err != nil:
			return ims.Unsure{Err: fmt.Errorf("读不到模组的 VoLTE 设置：%w", err)}
		case mode != modem.IMSOff:
			return fmt.Errorf("模组的 VoLTE 设置变成了 %d，主机不登记", mode)
		case ready:
			return errors.New("模组自带的 IMS 还就绪，主机不登记（两边会抢同一个号）")
		case l.settled.Load():
			return nil
		case !registered:
			since = time.Time{}
		case since.IsZero():
			since = time.Now()
			l.log.Info("确认模组自带 IMS 关着", "settle", l.settle)
		}
		if !since.IsZero() && time.Since(since) >= l.settle {
			l.settled.Store(true)
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(settlePoll):
		}
	}
}

// PickPCSCF keeps the IPv6 P-CSCF addresses the data connection gave and
// reads the module's own list only when it gave none. The stack is IPv6
// only: an IPv4 P-CSCF could not be reached.
func PickPCSCF(fromQMI []netip.Addr, readAT func() ([]netip.Addr, error)) ([]netip.Addr, error) {
	v6 := func(list []netip.Addr) []netip.Addr {
		return slices.DeleteFunc(slices.Clone(list), func(a netip.Addr) bool { return !a.Is6() || a.Is4In6() })
	}
	if list := v6(fromQMI); len(list) > 0 {
		return list, nil
	}
	fromAT, err := readAT()
	if err != nil {
		return nil, err
	}
	if list := v6(fromAT); len(list) > 0 {
		return list, nil
	}
	return nil, errors.New("网络没给 IPv6 的 P-CSCF 地址")
}

// follow takes in the UA's registration state and reports whether it is
// registered.
func (l *line) follow(s ims.State) bool {
	l.mu.Lock()
	changed := l.state.Registered != s.Registered
	l.state.Registered, l.state.Error = s.Registered, l.scrub(s.Err)
	if s.Registered && !s.Until.Equal(l.until) {
		l.state.Registrations++
	}
	l.until = s.Until
	if changed {
		l.state.Since = time.Now()
	}
	note := ""
	switch {
	case s.Registered && l.lastNote != "ok":
		note, l.lastNote = l.name+"：主机已登记 IMS", "ok"
	case !s.Registered && s.Err != "" && l.lastNote != "fail":
		note, l.lastNote = l.name+"：主机登记失败："+l.state.Error, "fail"
	}
	l.mu.Unlock()
	if note != "" {
		level := "info"
		if !s.Registered {
			level = "warn"
		}
		l.env.Note(level, note)
	}
	return s.Registered
}

// failed records why the data connection or UA stopped.
func (l *line) failed(err error) {
	if err == nil {
		return
	}
	l.mu.Lock()
	l.state.Registered, l.state.Error = false, l.scrub(err.Error())
	msg := l.state.Error
	note := ""
	if l.lastNote != "fail" {
		note, l.lastNote = l.name+"：主机登记失败："+l.state.Error, "fail"
	}
	l.mu.Unlock()
	l.log.Warn("主机通话线路停了", "err", msg)
	if note != "" {
		l.env.Note("warn", note)
	}
	l.notify()
}

// identity is the SIM's identity, read from the module the first time it
// can be.
func (l *line) identity(ctx context.Context) (modem.Identity, error) {
	l.mu.Lock()
	id := l.id
	l.mu.Unlock()
	if id.IMSI != "" {
		return id, nil
	}
	err := l.env.Do(ctx, func(ctx context.Context, m *modem.Modem) error {
		var err error
		id, err = m.ReadIdentity(ctx)
		return err
	})
	if err == nil && id.IMSI == "" {
		err = errors.New("模组没有报告 IMSI，SIM 可能还没准备好")
	}
	if err != nil {
		return id, err
	}
	l.mu.Lock()
	l.id = id
	l.mu.Unlock()
	return id, nil
}

// scrub keeps the SIM's identities, and the number and IMPUs made from
// them, out of text shown to people. l.mu is held.
func (l *line) scrub(s string) string {
	// Addresses too: of the P-CSCF and the module, in network errors.
	return ims.Redact(Scrub(s, l.id, l.as))
}

// Authenticate runs IMS-AKA on the module's USIM.
func (l *line) Authenticate(ctx context.Context, rand, autn [16]byte) (aka.Result, error) {
	if m := l.closing.Load(); m != nil { // the network challenges the deregistration
		return m.AuthenticateUSIM(ctx, rand, autn)
	}
	var res aka.Result
	err := l.env.Do(ctx, func(ctx context.Context, m *modem.Modem) error {
		var err error
		res, err = m.AuthenticateUSIM(ctx, rand, autn)
		return err
	})
	return res, err
}

// pump reads the QMI port for the line's whole life and hands each packet
// to the current network stack, so a new stack can take over the port when
// the data connection comes up again.
func (l *line) pump() {
	buf := make([]byte, 65535)
	for {
		n, err := l.link.ReadPacket(buf)
		if err != nil {
			return
		}
		l.bytesIn.Add(uint64(n))
		l.mu.Lock()
		f := l.feed
		l.mu.Unlock()
		if f != nil {
			f.deliver(buf[:n])
		}
	}
}

// feed is one network stack's view of the QMI port: packets the pump
// hands it, and writes straight to the port. Closing it leaves the port
// open.
type feed struct {
	link    qmi.Link
	sent    *atomic.Uint64
	lost    atomic.Int64 // packets the stack was too slow for
	packets chan []byte
	closed  chan struct{}
	once    sync.Once
}

func newFeed(link qmi.Link, sent *atomic.Uint64) *feed {
	return &feed{link: link, sent: sent, packets: make(chan []byte, 256), closed: make(chan struct{})}
}

func (f *feed) deliver(p []byte) {
	select {
	case f.packets <- append([]byte(nil), p...):
	default: // the stack fell behind: drop, as a link would
		f.lost.Add(1)
	}
}

func (f *feed) ReadPacket(b []byte) (int, error) {
	select {
	case p := <-f.packets:
		return copy(b, p), nil
	case <-f.closed:
		return 0, io.EOF
	}
}

func (f *feed) WritePacket(p []byte) error {
	select {
	case <-f.closed:
		return io.ErrClosedPipe
	default:
	}
	if err := f.link.WritePacket(p); err != nil {
		return err
	}
	f.sent.Add(uint64(len(p)))
	return nil
}

func (f *feed) Close() error {
	f.once.Do(func() { close(f.closed) })
	return nil
}

func (l *line) current() *ims.UA {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.ua
}

func (l *line) registered() *ims.UA {
	l.mu.Lock()
	defer l.mu.Unlock()
	if !l.state.Registered {
		return nil
	}
	return l.ua
}

var callStates = map[ims.CallState]modem.CallState{
	ims.Dialing:  modem.CallDialing,
	ims.Alerting: modem.CallAlerting,
	ims.Incoming: modem.CallIncoming,
	ims.Active:   modem.CallActive,
	ims.Held:     modem.CallHeld,
	ims.Waiting:  modem.CallWaiting,
}

func (l *line) Calls(context.Context) ([]modem.Call, error) {
	ua := l.current()
	if ua == nil {
		return nil, nil
	}
	var out []modem.Call
	for _, c := range ua.Calls() {
		out = append(out, modem.Call{ID: c.ID, Incoming: c.Incoming, State: callStates[c.State], Number: c.Number, Codec: c.Codec, Rate: c.Rate, SuperWideband: c.SuperWideband, Quality: c.Quality.Level, Gone: c.Quality.Gone})
	}
	return out, nil
}

func (l *line) CanRedial() bool {
	ua := l.registered()
	return ua != nil && ua.CanRedial()
}

func (l *line) Dial(ctx context.Context, number string) error {
	ua := l.registered()
	if ua == nil {
		return errNotRegistered
	}
	return ua.Dial(ctx, number)
}

func (l *line) Answer(ctx context.Context) error {
	return l.AnswerCall(ctx, 0, true)
}

func (l *line) AnswerCall(ctx context.Context, id int, holdOthers bool) error {
	ua := l.registered()
	if ua == nil {
		return errNotRegistered
	}
	return ua.AnswerCall(ctx, id, holdOthers)
}

func (l *line) Hangup(ctx context.Context) error {
	return l.HangupCall(ctx, 0)
}

func (l *line) HangupCall(ctx context.Context, id int) error {
	ua := l.current()
	if ua == nil {
		return ims.ErrNoCall
	}
	return ua.HangupCall(ctx, id)
}

func (l *line) HoldCall(ctx context.Context, id int, held bool) error {
	ua := l.current()
	if ua == nil {
		return ims.ErrNoCall
	}
	return ua.HoldCall(ctx, id, held)
}

func (l *line) SendDTMF(ctx context.Context, key string) error {
	return l.SendDTMFFor(ctx, 0, key)
}

func (l *line) SendDTMFFor(ctx context.Context, id int, key string) error {
	ua := l.current()
	if ua == nil {
		return ims.ErrNoCall
	}
	return ua.SendDTMFFor(ctx, id, key)
}

// SendSMS sends one short message, given as its SMS-SUBMIT TPDU.
func (l *line) SendSMS(ctx context.Context, tpdu []byte) error {
	ua := l.registered()
	if ua == nil {
		return errNoSMSYet
	}
	centre, err := l.smsCentre(ctx)
	if err != nil {
		return err
	}
	if err := ua.SendSMS(ctx, centre, tpdu); err != nil {
		l.mu.Lock()
		defer l.mu.Unlock()
		return errors.New(l.scrub(err.Error()))
	}
	return nil
}

// smsCentre is the number of the SIM's SMS service centre. The module may not
// have had it yet when the line read the SIM's identity.
func (l *line) smsCentre(ctx context.Context) (string, error) {
	l.mu.Lock()
	centre := l.id.SMSC
	l.mu.Unlock()
	if centre != "" {
		return centre, nil
	}
	err := l.env.Do(ctx, func(ctx context.Context, m *modem.Modem) (err error) {
		centre, err = m.SMSCentre(ctx)
		return err
	})
	if err != nil {
		return "", fmt.Errorf("暂时读不到 SIM 卡里的短信中心号码：%w", err)
	}
	if centre == "" {
		return "", errors.New("SIM 卡里没有短信中心号码，发不了短信")
	}
	l.mu.Lock()
	l.id.SMSC = centre
	l.mu.Unlock()
	return centre, nil
}

func (l *line) Changes() <-chan struct{} { return l.changes }

func (l *line) AudioRate() int { return l.rate }

// PlayProgress never opens an uplink. The call may ring before SDP arrives,
// or receive announcements well before the other party answers.
func (l *line) PlayProgress(id int, stop <-chan struct{}, play func([]byte, bool)) {
	ua := l.current()
	if ua == nil {
		return
	}
	for {
		stream, _, live := ua.ProgressFor(id)
		if !live {
			return
		}
		var frame []byte
		if stream == nil {
			select {
			case <-stop:
				return
			case <-time.After(20 * time.Millisecond):
			}
		} else {
			var err error
			frame, err = stream.ReadFrame(stop)
			if err != nil {
				return
			}
		}
		current, ring, live := ua.ProgressFor(id)
		if !live {
			return
		}
		if current != stream {
			continue
		}
		if ring && stream != nil {
			counts := stream.Counts()
			ring = counts.Voice == counts.Quiet
		}
		play(frame, ring)
	}
}

func (l *line) OpenAudio() (io.ReadWriteCloser, error) {
	return l.OpenCallAudio(0)
}

func (l *line) OpenCallAudio(id int) (io.ReadWriteCloser, error) {
	ua := l.current()
	if ua == nil {
		return nil, ims.ErrNoCall
	}
	a, err := ua.AudioFor(id)
	if err != nil {
		return nil, err
	}
	return &callAudio{s: a, closed: make(chan struct{})}, nil
}

// frameStream is the subset of *media.Stream that callAudio uses.
type frameStream interface {
	ReadFrame(stop <-chan struct{}) ([]byte, error)
	Write(p []byte) (int, error)
}

// callAudio is a call's voice the way the service expects an audio port to
// behave: when the call ends it goes quiet and stays open until the service
// closes it, as the module's port does, instead of failing the read. Closing
// callAudio detaches without closing the underlying media.Stream so a held
// call keeps its RTP socket open.
type callAudio struct {
	s      frameStream
	rest   []byte
	once   sync.Once
	closed chan struct{}
}

func (a *callAudio) Read(p []byte) (int, error) {
	if len(a.rest) == 0 {
		frame, err := a.s.ReadFrame(a.closed)
		if err != nil {
			select {
			case <-a.closed:
			default:
				<-a.closed
			}
			return 0, err
		}
		a.rest = frame
	}
	n := copy(p, a.rest)
	a.rest = a.rest[n:]
	return n, nil
}

func (a *callAudio) Write(p []byte) (int, error) {
	select {
	case <-a.closed:
		return 0, io.ErrClosedPipe
	default:
	}
	if _, err := a.s.Write(p); err != nil && !errors.Is(err, io.ErrClosedPipe) {
		return 0, err
	}
	return len(p), nil // the call has ended: the far end hears nothing
}

func (a *callAudio) Close() error {
	a.once.Do(func() { close(a.closed) })
	return nil
}

func (l *line) State() service.HostVoiceState {
	l.mu.Lock()
	st := l.state
	l.mu.Unlock()
	st.BytesIn, st.BytesOut = l.bytesIn.Load(), l.bytesOut.Load()
	return st
}

// stats logs, every statsEvery until the line closes, whether it is
// registered and how many registrations and bytes the period had: what a
// long trial on a real network is read by.
func (l *line) stats() {
	t := time.NewTicker(l.every)
	defer t.Stop()
	var last service.HostVoiceState
	for {
		select {
		case <-l.ctx.Done():
			return
		case <-t.C:
		}
		st := l.State()
		word := "没登记"
		if st.Registered {
			word = "已登记"
		}
		l.log.Info(fmt.Sprintf("主机 IMS：%s，这一小时登记 %d 次，收 %d KB，发 %d KB", word,
			st.Registrations-last.Registrations, (st.BytesIn-last.BytesIn)/1024, (st.BytesOut-last.BytesOut)/1024))
		last = st
	}
}

// watchDrops logs what the host's network has dropped, by reason, each time
// a count has grown, and at stop: a message that never shows up in the
// trace, or one that is there but never left, may be among it. Until then a
// count must hold for two looks, as a long packet still on its way in
// counts as incomplete. A reason not seen before is logged at once, others at
// most once per pause. What gVisor itself drops is not counted.
func (l *line) watchDrops(stop <-chan struct{}, drops func() map[string]int, every, pause time.Duration) {
	logged, before := map[string]int{}, map[string]int{}
	say := func(now map[string]int) bool {
		grown := false
		for why, n := range now {
			if n > logged[why] {
				grown, logged[why] = true, n
			}
		}
		if grown {
			l.log.Warn("主机网络丢了包", "drops", imsnet.DropText(logged))
		}
		return grown
	}
	t := time.NewTicker(every)
	defer t.Stop()
	var last time.Time
	for {
		select {
		case <-stop:
			say(drops())
			return
		case <-t.C:
		}
		now, held, first := drops(), map[string]int{}, false
		for why, n := range now {
			held[why] = min(n, before[why])
			first = first || held[why] > 0 && logged[why] == 0
		}
		before = now
		if (first || time.Since(last) >= pause) && say(held) {
			last = time.Now()
		}
	}
}

// Close stops the UA (it deregisters, in at most 7 s), the data
// connection and the QMI port. The module's VoLTE setting stays as it is:
// the module goes on without calls until ims-mode module switches it back.
func (l *line) Close(ctx context.Context, m *modem.Modem) error {
	l.closing.Store(m)
	defer l.closing.Store(nil)
	l.cancel()
	select {
	case <-l.done:
		return nil
	case <-ctx.Done():
		return fmt.Errorf("%s：主机通话没在限时内停下：%w", l.name, ctx.Err())
	}
}
