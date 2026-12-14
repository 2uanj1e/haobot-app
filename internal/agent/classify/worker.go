package classify

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/f0rmatting/haobot/internal/agent/phonebook"
	"github.com/f0rmatting/haobot/internal/agent/store"
)

// Category sources stored on messages.
const (
	SourceRule   = "rule"
	SourceLLM    = "llm"
	SourceManual = "manual"
)

const (
	batchSize    = 20
	idleInterval = time.Minute
	minBackoff   = time.Minute
	maxBackoff   = 15 * time.Minute
	// classifyTimeout bounds one model request; a short answer that takes
	// longer means the model is in trouble.
	classifyTimeout = 15 * time.Second
)

// Worker classifies new messages in the background.
type Worker struct {
	Phonebook *phonebook.Book

	store  *store.Store
	config func(context.Context) (Config, error)
	client *Client
	log    *slog.Logger
	// notify is called after messages were classified.
	notify func()
	// event records an operational event for the log page.
	event func(level, text string)

	wake chan struct{}

	mu     sync.Mutex
	status WorkerStatus
	// modelDown is set when the last model request failed and cleared by
	// the next success; meanwhile new SMS are pushed without waiting.
	modelDown bool
}

// WorkerStatus is shown on the settings page.
type WorkerStatus struct {
	LastRun     time.Time `json:"lastRun"`
	LastError   string    `json:"lastError"`
	LastErrorAt time.Time `json:"lastErrorAt"`
	Classified  int       `json:"classified"` // since start
	ByModel     int       `json:"byModel"`    // of which the model decided
}

func NewWorker(st *store.Store, config func(context.Context) (Config, error), client *Client, log *slog.Logger, notify func(), event func(level, text string)) *Worker {
	return &Worker{store: st, config: config, client: client, log: log, notify: notify, event: event, wake: make(chan struct{}, 1)}
}

// Wake asks the worker to look for work now, e.g. after a new message or a
// configuration change. It also cancels an error backoff.
func (w *Worker) Wake() {
	select {
	case w.wake <- struct{}{}:
	default:
	}
}

// ModelUp reports whether the model answered the last request, so a new
// SMS is worth holding back for its category.
func (w *Worker) ModelUp() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return !w.modelDown
}

// setModelDown records whether a model request failed, and notes when the
// model is back.
func (w *Worker) setModelDown(down bool) {
	w.mu.Lock()
	was := w.modelDown
	w.modelDown = down
	w.mu.Unlock()
	if was && !down && w.event != nil {
		w.event("info", "短信分类已恢复，大模型可以正常调用")
	}
}

func (w *Worker) Status() WorkerStatus {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.status
}

// Run processes the queue until ctx is cancelled.
func (w *Worker) Run(ctx context.Context) {
	backoff := time.Duration(0)
	for ctx.Err() == nil {
		n, err := w.batch(ctx)
		wait := idleInterval
		switch {
		case err != nil:
			backoff = min(max(backoff*2, minBackoff), maxBackoff)
			wait = backoff
		case n > 0:
			backoff = 0
			continue
		default:
			backoff = 0
		}
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-w.wake:
			backoff = 0
		case <-timer.C:
		}
		timer.Stop()
	}
}

func (w *Worker) batch(ctx context.Context) (int, error) {
	cfg, err := w.config(ctx)
	if err != nil {
		return 0, w.fail(err)
	}
	pending, err := w.store.Unclassified(ctx, batchSize)
	if err != nil {
		return 0, w.fail(err)
	}
	done, byModel, waiting := 0, 0, false
	defer func() {
		w.mu.Lock()
		w.status.LastRun = time.Now()
		w.status.Classified += done
		w.status.ByModel += byModel
		w.mu.Unlock()
		if done > 0 && w.notify != nil {
			w.notify()
		}
	}()
	for _, m := range pending {
		d, err := w.Classify(ctx, cfg, m)
		if errors.Is(err, ErrNoModel) {
			// Not a failure: the message waits for a configured model,
			// while the ones that need none (binary) are still settled.
			waiting = true
			continue
		}
		if d.Call != nil {
			w.setModelDown(d.Call.Err != "")
			if d.Source == SourceRule {
				// Keep the failed title request and the local decision separate.
				w.logDecision(ctx, m.ID, Decision{Source: SourceLLM, Call: d.Call}, nil)
				d.Call = nil
			}
		}
		w.logDecision(ctx, m.ID, d, err)
		if err != nil {
			return done, w.fail(err)
		}
		saved, err := w.store.SetPendingCategory(ctx, m, d.Category, d.Source, time.Now())
		if err != nil {
			return done, w.fail(err)
		}
		if !saved {
			continue
		}
		done++
		if d.Source == SourceLLM {
			byModel++
		}
	}
	switch {
	case waiting:
		w.mu.Lock()
		w.status.LastError = ErrNoModel.Error()
		w.mu.Unlock()
	case done > 0:
		w.mu.Lock()
		w.status.LastError = ""
		w.mu.Unlock()
	}
	return done, nil
}

// logDecision keeps every attempt, failed ones included, for the UI.
func (w *Worker) logDecision(ctx context.Context, messageID int64, d Decision, err error) {
	entry := DecisionLog(messageID, d)
	if err != nil {
		entry.Category = ""
		if entry.Error == "" {
			entry.Error = err.Error()
		}
	}
	if err := w.store.AddClassifyLog(ctx, entry); err != nil {
		w.log.Warn("record classification", "error", err)
	}
}

// DecisionLog turns a decision into a log row.
func DecisionLog(messageID int64, d Decision) store.ClassifyLog {
	entry := store.ClassifyLog{MessageID: messageID, At: time.Now(), Source: d.Source, Category: d.Category, Rule: d.Rule}
	if c := d.Call; c != nil {
		entry.Provider, entry.Model, entry.Endpoint = c.Provider, c.Model, c.Endpoint
		entry.System, entry.Prompt, entry.Reply = c.System, c.Prompt, c.Reply
		entry.Confidence, entry.LatencyMs, entry.Error = c.Confidence, c.Latency.Milliseconds(), c.Err
	}
	return entry
}

func (w *Worker) fail(err error) error {
	w.mu.Lock()
	repeated := w.status.LastError == err.Error()
	w.status.LastError, w.status.LastErrorAt = err.Error(), time.Now()
	down := w.modelDown
	w.mu.Unlock()
	if !repeated {
		w.log.Warn("classify messages", "error", err)
		if w.event != nil {
			text := "短信分类失败：" + err.Error()
			if down {
				text += "。新短信先不等分类直接推送，大模型恢复后会自动补上分类"
			}
			w.event("warn", text)
		}
	}
	return err
}

// Decision says how a message got its category.
type Decision struct {
	Category string
	Source   string // SourceRule or SourceLLM
	Rule     string // why a rule decided, or what the model saw for an MMS
	Call     *Call  // the model request, when one was made
}

// ErrNoModel means classification waits for a model to be configured.
var ErrNoModel = errors.New("大模型未启用或配置不完整，新短信会保持“待分类”，配置好后自动分类")

// RedactMessage shares the model input with the web preview. Without a
// downloaded text part, an MMS has at most a title to classify.
func RedactMessage(ctx context.Context, st *store.Store, m store.Message) (text string, findings []Finding, title bool, err error) {
	body := m.Body
	if m.Kind == store.KindMMS {
		body = ""
		if m.MMSState == store.MMSDownloaded {
			body, err = st.MMSText(ctx, m.ID)
			if err != nil {
				return "", nil, false, err
			}
		}
		if body == "" {
			title = true
			body = strings.TrimSpace(m.Body)
			// finalizeMMS appends the unverified From claim to the subject.
			if strings.HasSuffix(body, "，未经核实）") {
				body, _, _ = strings.Cut(body, "（彩信里写的发件人：")
				body = strings.TrimSpace(body)
			}
		}
	}
	text, findings = Redact(body)
	if title && text != "" {
		text = "彩信标题：" + text
	}
	return text, findings, title, nil
}

func ruleDecision(cfg Config, name, reason string) Decision {
	if !cfg.Has(name) {
		name = Other
	}
	if !cfg.Has(name) && len(cfg.Categories) > 0 {
		name = cfg.Categories[len(cfg.Categories)-1].Name
	}
	return Decision{Category: name, Source: SourceRule, Rule: reason}
}

func mmsSenderDecision(cfg Config, sender string) Decision {
	number := phonebook.Key(sender)
	switch {
	case strings.HasPrefix(number, "106"):
		return ruleDecision(cfg, Marketing, "彩信来自 106 开头的号码")
	case number != "" && len(number) < 11 && strings.Trim(number, "0123456789") == "":
		return ruleDecision(cfg, Marketing, "彩信来自短号码")
	case len(number) == 11 && number[0] == '1' && mobileSender.MatchString(number):
		return ruleDecision(cfg, Personal, "彩信来自普通手机号")
	default:
		return ruleDecision(cfg, Marketing, "彩信缺少其他分类依据，按营销处理")
	}
}

// Classify asks the model for the category of one message; only redacted
// text ever reaches it. Binary messages carry no text to judge and get a
// fixed category. When the model fails, the returned Decision still carries
// the failed Call for the log.
func (w *Worker) Classify(ctx context.Context, cfg Config, m store.Message) (Decision, error) {
	if m.Binary {
		return ruleDecision(cfg, Other, "二进制数据短信没有文字内容，固定归类"), nil
	}
	if m.Kind != store.KindMMS && !cfg.Ready() {
		return Decision{}, ErrNoModel
	}
	redacted, _, title, err := RedactMessage(ctx, w.store, m)
	if err != nil {
		return Decision{}, err
	}
	var reason string
	if title {
		entry, _ := w.Phonebook.Lookup(m.Sender)
		switch {
		case entry.Source == phonebook.SourceContact:
			return ruleDecision(cfg, Personal, "彩信发件人在通讯录中"), nil
		case strings.EqualFold(m.MMSClass, "advertisement"):
			return ruleDecision(cfg, Marketing, "运营商将彩信标为广告"), nil
		case redacted != "" && cfg.Ready():
			reason = "根据彩信标题分类"
		default:
			return mmsSenderDecision(cfg, m.Sender), nil
		}
	} else if !cfg.Ready() {
		return Decision{}, ErrNoModel
	} else if m.Kind == store.KindMMS {
		reason = "根据下载后的彩信正文分类"
	}
	callCtx, cancel := context.WithTimeout(ctx, classifyTimeout)
	defer cancel()
	result, call, err := w.client.Classify(callCtx, cfg, RedactSender(m.Sender), redacted)
	if title && err != nil && ctx.Err() == nil {
		d := mmsSenderDecision(cfg, m.Sender)
		d.Rule = "彩信标题分类失败，" + d.Rule
		d.Call = &call
		return d, nil
	}
	return Decision{Category: result.Category, Source: SourceLLM, Rule: reason, Call: &call}, err
}
