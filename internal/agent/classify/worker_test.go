package classify

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/f0rmatting/haobot/internal/agent/phonebook"
	"github.com/f0rmatting/haobot/internal/agent/store"
)

func TestWorkerLogsEveryDecision(t *testing.T) {
	var down atomic.Bool
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if down.Load() {
			http.Error(w, `{"error":{"message":"quota exceeded"}}`, http.StatusTooManyRequests)
			return
		}
		json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]string{"content": `{"category":"快递物流","confidence":0.88}`}}}})
	}))
	defer api.Close()

	st, err := store.Open(filepath.Join(t.TempDir(), "w.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx, now := context.Background(), time.Now()
	for i, body := range []string{"您的快递到了，取件码 5-1-2001", "验证码 123456，5 分钟有效"} {
		st.SaveSegment(ctx, store.Segment{PDUHash: string(rune('a' + i)), PDU: "p", Sender: "1069", SentAt: now, ReceivedAt: now, Total: 1, Seq: 1, Body: body})
	}
	st.AssemblePending(ctx, now, time.Hour, nil)

	cfg := DefaultConfig()
	cfg.Enabled, cfg.BaseURL, cfg.Model = true, api.URL+"/v1", "m1"
	w := NewWorker(st, func(context.Context) (Config, error) { return cfg, nil }, NewClient(), slog.New(slog.NewTextHandler(io.Discard, nil)), nil, nil)

	if !w.ModelUp() {
		t.Fatal("model down before any request")
	}
	down.Store(true)
	if _, err := w.batch(ctx); err == nil {
		t.Fatal("batch succeeded while the model is down")
	}
	if w.ModelUp() {
		t.Fatal("ModelUp after a failed request; new SMS would wait for nothing")
	}
	down.Store(false)
	if n, err := w.batch(ctx); err != nil || n != 2 {
		t.Fatalf("batch = %d, %v", n, err)
	}
	if !w.ModelUp() {
		t.Fatal("model still down after it answered")
	}

	logs, total, err := st.RecentClassifyLogs(ctx, "", false, 10, 0)
	if err != nil || total != 3 {
		t.Fatalf("logs = %d, %v", total, err)
	}
	var failed, llm *store.ClassifyLog
	sources := map[string]int{}
	for i := range logs {
		l := &logs[i]
		sources[l.Source]++
		switch {
		case l.Error != "":
			failed = l
		case strings.Contains(l.Prompt, "[取件码]"):
			llm = l
		}
	}
	// Every text message goes to the model, verification codes included.
	if sources[SourceLLM] != 3 {
		t.Fatalf("sources = %v, want only the model", sources)
	}
	if failed == nil || !strings.Contains(failed.Error, "quota exceeded") || failed.Category != "" || failed.Prompt == "" {
		t.Fatalf("failed attempt = %+v", failed)
	}
	if llm == nil || llm.Category != Logistics || llm.Model != "m1" || llm.Confidence != 0.88 || strings.Contains(llm.Prompt, "5-1-2001") || llm.Reply == "" {
		t.Fatalf("model decision = %+v", llm)
	}
	for _, l := range logs {
		if strings.Contains(l.Prompt, "123456") {
			t.Fatalf("verification code sent to the model: %q", l.Prompt)
		}
	}
	if mine, _ := st.MessageClassifyLogs(ctx, llm.MessageID); len(mine) != 2 {
		t.Fatalf("message history = %d entries, want 2 (failed then decided)", len(mine))
	}
}

func TestWorkerWaitsForAModel(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "n.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx, now := context.Background(), time.Now()
	st.SaveSegment(ctx, store.Segment{PDUHash: "a", PDU: "p", Sender: "1069", SentAt: now, ReceivedAt: now, Total: 1, Seq: 1, Body: "验证码 123456"})
	st.SaveSegment(ctx, store.Segment{PDUHash: "b", PDU: "p", Sender: "1064", SentAt: now, ReceivedAt: now, Total: 1, Seq: 1, Body: "30EB1F", Binary: true})
	st.AssemblePending(ctx, now, time.Hour, nil)
	cfg := DefaultConfig() // model not enabled
	w := NewWorker(st, func(context.Context) (Config, error) { return cfg, nil }, NewClient(), slog.New(slog.NewTextHandler(io.Discard, nil)), nil, nil)
	if _, err := w.batch(ctx); err != nil {
		t.Fatalf("batch without a model = %v, want a quiet wait", err)
	}
	pending, _ := st.Unclassified(ctx, 10)
	if len(pending) != 1 || pending[0].Binary {
		t.Fatalf("pending = %+v, want the text message waiting and the binary one classified", pending)
	}
	if w.Status().LastError == "" {
		t.Fatal("status does not say classification waits for a model")
	}
	if _, total, _ := st.RecentClassifyLogs(ctx, "", true, 10, 0); total != 0 {
		t.Fatalf("waiting logged %d failures", total)
	}
}

type mmsModel struct{ down bool }

func (model mmsModel) RoundTrip(r *http.Request) (*http.Response, error) {
	defer r.Body.Close()
	if err := r.Context().Err(); err != nil {
		return nil, err
	}
	if model.down {
		return &http.Response{StatusCode: http.StatusTooManyRequests, Body: http.NoBody}, nil
	}
	body := `{"choices":[{"message":{"content":"快递物流"}}]}`
	return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body))}, nil
}

func mmsWorker(t *testing.T) (*Worker, Config) {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "mms.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	cfg := DefaultConfig()
	cfg.Enabled, cfg.BaseURL, cfg.Model = true, "https://model.invalid/v1", "m1"
	client := NewClient()
	client.HTTP.Transport = mmsModel{}
	w := NewWorker(st, func(context.Context) (Config, error) { return cfg, nil }, client, slog.New(slog.DiscardHandler), nil, nil)
	w.Phonebook = &phonebook.Book{Store: st}
	return w, cfg
}

func TestMMSNotificationRules(t *testing.T) {
	ctx := t.Context()
	w, cfg := mmsWorker(t)
	if _, err := w.store.SaveContact(ctx, store.Contact{Name: "联系人", Number: "13800000000", Key: "13800000000"}); err != nil {
		t.Fatal(err)
	}
	if err := w.Phonebook.Reload(ctx); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ sender, class, title, category, reason string }{
		{"+8613800000000", "advertisement", "优惠", Personal, "通讯录"},
		{"13800000001", "advertisement", "标题", Marketing, "广告"},
		{"106123456789012", "", "", Marketing, "106"},
		{"95533", "informational", "", Marketing, "短号码"},
		{"+8613800000001", "", "（彩信里写的发件人：95533，未经核实）", Personal, "手机号"},
		{"unknown", "", "", Marketing, "缺少"},
	} {
		m := store.Message{Kind: store.KindMMS, Sender: tc.sender, MMSClass: tc.class, Body: tc.title}
		d, err := w.Classify(ctx, cfg, m)
		if err != nil || d.Category != tc.category || d.Source != SourceRule || d.Call != nil || !strings.Contains(d.Rule, tc.reason) {
			t.Fatalf("sender %q: %+v, %v", tc.sender, d, err)
		}
	}
	cfg.Enabled = false
	cfg.Categories = []Category{{Name: Other}, {Name: "自定义"}}
	for _, sender := range []string{"13800000000", "10699"} {
		d, err := w.Classify(ctx, cfg, store.Message{Kind: store.KindMMS, Sender: sender, Body: "标题"})
		if err != nil || d.Category != Other || d.Source != SourceRule {
			t.Fatalf("custom categories: %+v, %v", d, err)
		}
	}
}

func TestMMSClassifiesTitleThenDownloadedText(t *testing.T) {
	w, cfg := mmsWorker(t)
	ctx, now := t.Context(), time.Now()
	if _, err := w.store.SaveSegment(ctx, store.Segment{PDUHash: "mms", PDU: "p", Sender: "13800000001",
		SentAt: now, ReceivedAt: now, Total: 1, Seq: 1, Body: "取件码 12345（彩信里写的发件人：95533，未经核实）"}); err != nil {
		t.Fatal(err)
	}
	created, err := w.store.AssemblePending(ctx, now, time.Hour, func(m *store.Message) { m.Kind = store.KindMMS })
	if err != nil || len(created) != 1 {
		t.Fatal(created, err)
	}
	m := created[0]
	check := func(want, reason string) {
		t.Helper()
		if n, err := w.batch(ctx); err != nil || n != 1 {
			t.Fatalf("batch = %d, %v", n, err)
		}
		logs, err := w.store.MessageClassifyLogs(ctx, m.ID)
		if err != nil || len(logs) == 0 || logs[0].Source != SourceLLM || logs[0].Category != Logistics ||
			logs[0].Prompt != userPrompt("[个人手机号]", want) || !strings.Contains(logs[0].Rule, reason) {
			t.Fatalf("logs = %+v, err = %v", logs, err)
		}
	}
	check("彩信标题：取件码 [取件码]", "标题")
	if err := w.store.SaveMMSContent(ctx, m.ID, "", []store.MMSPart{
		{ContentType: "application/smil", Text: "layout"}, {ContentType: "text/plain; charset=utf-8", Text: "快递到了"},
		{ContentType: "image/jpeg", Data: []byte("photo")}, {ContentType: "text/plain", Text: "验证码 654321"},
	}); err != nil {
		t.Fatal(err)
	}
	m.MMSState, m.MMSClass = store.MMSDownloaded, "advertisement"
	check("快递到了\n验证码 [验证码]", "正文")
	w.client.HTTP.Transport = mmsModel{down: true}
	if d, err := w.Classify(ctx, cfg, m); err == nil || d.Source != SourceLLM {
		t.Fatalf("downloaded text must retry after a model error: %+v, %v", d, err)
	}
	cfg.Enabled = false
	if _, err := w.Classify(ctx, cfg, m); err != ErrNoModel {
		t.Fatalf("downloaded text without model: %v", err)
	}
}

func TestMMSTitleFailureUsesSender(t *testing.T) {
	w, cfg := mmsWorker(t)
	w.client.HTTP.Transport = mmsModel{down: true}
	ctx, now := t.Context(), time.Now()
	for i, body := range []string{"快递到了", ""} {
		if _, err := w.store.SaveSegment(ctx, store.Segment{PDUHash: string(rune('a' + i)), PDU: "p", Sender: "13800000001",
			SentAt: now, ReceivedAt: now, Total: 1, Seq: 1, Body: body}); err != nil {
			t.Fatal(err)
		}
	}
	rows, err := w.store.AssemblePending(ctx, now, time.Hour, func(m *store.Message) { m.Kind = store.KindMMS })
	if err != nil || len(rows) != 2 {
		t.Fatal(rows, err)
	}
	if n, err := w.batch(ctx); err != nil || n != 2 || w.ModelUp() {
		t.Fatalf("batch = %d, %v, model up = %t", n, err, w.ModelUp())
	}
	logs, err := w.store.MessageClassifyLogs(ctx, rows[0].ID)
	if err != nil || len(logs) != 2 || logs[1].Source != SourceLLM || !strings.Contains(logs[1].Error, "429") ||
		logs[0].Source != SourceRule || logs[0].Category != Personal || !strings.Contains(logs[0].Rule, "标题分类失败") {
		t.Fatalf("logs = %+v, err = %v", logs, err)
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := w.Classify(canceled, cfg, rows[0]); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled title classification: %v", err)
	}
}

func TestMMSNotificationAheadOfSMSWaitingForModel(t *testing.T) {
	w, cfg := mmsWorker(t)
	cfg.Enabled = false
	w.config = func(context.Context) (Config, error) { return cfg, nil }
	ctx, now := t.Context(), time.Now()
	for i := range batchSize + 2 {
		sender := "10086"
		if i == batchSize+1 {
			sender = "10655"
		}
		if _, err := w.store.SaveSegment(ctx, store.Segment{PDUHash: string(rune('a' + i)), PDU: "p",
			Sender: sender, SentAt: now, ReceivedAt: now, Total: 1, Seq: 1, Body: "标题"}); err != nil {
			t.Fatal(err)
		}
	}
	rows, err := w.store.AssemblePending(ctx, now, time.Hour, func(m *store.Message) {
		if m.Sender == "10655" {
			m.Kind = store.KindMMS
		}
	})
	if err != nil || len(rows) != batchSize+2 || rows[len(rows)-1].Kind != store.KindMMS {
		t.Fatalf("expected an MMS after %d SMS, got %d messages, %v", batchSize+1, len(rows), err)
	}
	if n, err := w.batch(ctx); err != nil || n != 1 {
		t.Fatalf("batch = %d, %v", n, err)
	}
	got, err := w.store.GetMessage(ctx, rows[len(rows)-1].ID)
	if err != nil || got.Category != Marketing || got.CategorySource != SourceRule {
		t.Fatalf("notification category = %q, %v", got.Category, err)
	}
}
