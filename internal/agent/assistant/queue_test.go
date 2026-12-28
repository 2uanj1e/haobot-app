package assistant

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"

	"github.com/f0rmatting/haobot/internal/agent/classify"
	"github.com/f0rmatting/haobot/internal/agent/pcm"
	"github.com/f0rmatting/haobot/internal/agent/service"
)

func TestQueuePrompt(t *testing.T) {
	for text, want := range map[string]string{
		"您好，当前所有坐席均忙，如需继续等待请按1，否则系统将自动挂断":                     "press1",
		"如需继续等候，请按星号键":                                        "press*",
		"您前面还有5位正在排队，请耐心等待":                                   "waiting",
		"您前面还有三位来电人正在排队，请耐心等待。继续排队等候请按 1。":                    "attention",
		"所有话务员均在通话中，如您要继续等待，请在5秒内按2，若未操作系统将自动挂机。":             "press2",
		"目前所有座席均忙。":                                           "waiting",
		"您好，诉讼服务热线，工号1234，请问有什么可以帮您？":                         "human",
		"当前所有坐席均忙，继续等待按1，返回上一级请按0。":                           "attention",
		"您好，当前所有坐席均忙，如需继续等待请按1，预约回拨请按2。":                      "attention",
		"如需继续等待请按案件编号后四位。":                                    "attention",
		"诉讼服务请按1，执行案件请按2。":                                    "attention",
		"如您同意收费，请按星号键继续排队。":                                   "attention",
		"我们将按来电先后顺序为您接听":                                      "waiting",
		"我们将按排队顺序为您服务，请耐心等待":                                  "waiting",
		"先生您好，让您等候了，有什么需要":                                    "human",
		"您好，感谢您的等待，我这边是客服小王":                                  "human",
		"如果您不想等候，":                                            "waiting",
		"感谢您的等待，如果您不想":                                        "waiting",
		"如您不方便等待":                                             "waiting",
		"If you would rather not stay on hold,":               "waiting",
		"感谢您的耐心等待，有什么可以为您服务？":                                 "human",
		"感谢您的等待，请讲。":                                          "human",
		"感谢您的耐心等待，我能为您做些什么？":                                  "human",
		"感谢您的耐心等待，有什么问题？":                                     "human",
		"感谢您的耐心等待，您的问题是？":                                     "human",
		"您好，感谢您的等待，需要什么帮助？":                                   "human",
		"感谢您的耐心等待，人工客服为您服务。":                                  "human",
		"感谢您的耐心等待，这边为您查询一下。":                                  "human",
		"您好，请稍等，我查一下。":                                        "human",
		"请稍候":                                                 "waiting",
		"客服1023号将为您服务":                                        "attention",
		"你先别挂啊":                                               "attention",
		"有什么问题可以登录官网，您前面还有三位客户":                               "waiting",
		"Thank you for holding, what can I do for you today?": "human",
		"Thank you for holding. May I have your name please?": "human",
		"Thank you for your patience. How can we help?":       "human",
		"所有坐席均忙，请问您要继续等待吗？":                                   "human",
		"感谢您的等待，您那边是北京吗？":                                     "attention",
		"Thank you for holding. Is this about your order?":    "attention",
		"非常抱歉，让您长时间等待，您前面还有三位客户，请不要挂机。":                       "waiting",
		"不好意思让您等待了，所有客服仍在忙，请不要挂机。":                            "waiting",
		"客服正在忙，让您等候了，请继续等待。":                                  "waiting",
		"对不起，让您久等了，目前坐席全忙，请您继续等待。":                            "waiting",
		"如您有什么需要，可以关注我们的公众号，请耐心等待。":                           "waiting",
		"让您久等了。":             "human",
		"您前面还有若干位客户正在排队，":    "waiting",
		"您前面还有三位客户，":         "waiting",
		"如果您继续等待，我们会尽快为您接通。": "waiting",
		"如果您愿意等候，":           "waiting",
		"当前咨询人数较多，请您耐心等待，如果您的问题不紧急，建议您稍后再来电。":                                        "waiting",
		"感谢您的耐心等待，如果您暂时不方便等待，可关注我们的微信公众号。":                                           "waiting",
		"如果您不想继续等待，可关注我们的微信公众号。":                                                     "waiting",
		"Please stay on the line. If you hang up, you'll lose your place in line.":   "waiting",
		"Thank you for holding. If you stay on the line, we'll be with you shortly.": "waiting",
		"If you stay on the line,": "waiting",
		"让您久等了，目前坐席全忙，您可以关注我们的公众号。":                                                                 "attention",
		"让您久等了，请您稍候。":                                                                               "human",
		"您好，感谢您的等待。":                                                                                "human",
		"请不要挂机，稍等一下。":                                                                               "attention",
		"您的来电将按接入顺序为您接听，请耐心等待。":                                                                     "waiting",
		"我们将按您呼入的先后顺序为您接听":                                                                          "waiting",
		"我们将按时间次序为您接听，请稍候":                                                                          "waiting",
		"请按1，我们将按顺序为您接听":                                                                            "attention",
		"如果您的问题较急，请耐心等待":                                                                            "waiting",
		"If you stay on the line, your call will be answered in order. Thank you for your patience": "waiting",

		"如需继续等待，please press 1。":                                        "attention",
		"如需继续等待，请按 1 2。":                                                "attention",
		"所有坐席均忙，请稍候。All our agents are busy, please hold.":              "waiting",
		"请稍候，您可以在官网查看进度。":                                               "attention",
		"All our representatives are busy.":                             "waiting",
		"This is an automated message. Please remain on hold.":          "waiting",
		"Your call is important to us. To continue to hold, press one.": "press1",
		"Please press one now to remain on hold.":                       "press1",

		"如需继续等待，请按 １ 键。":                                                   "press1",
		"您好，所有客服代表都在忙。如果您需要继续等候，请按下井号键。":                                   "press#",
		"按星号键继续排队。":                                                        "press*",
		"若您还想继续等待，请按幺，否则系统将自动挂断。":                                          "press1",
		"继续等，请按０。":                                                         "press0",
		"请按三号键，以继续等候。":                                                     "press3",
		"请按＃继续等待":                                                          "press#",
		"如需继续等待请按数字1，若未按键系统将自动挂断。":                                         "press1",
		"请按 * 键继续等待":                                                       "press*",
		"Please press one to stay on the line.":                            "press1",
		"To remain on hold, press the pound key now.":                      "press#",
		"If you would like to continue holding, please press star.":        "press*",
		"All our agents are currently busy. To continue waiting, press 8.": "press8",
		"Press 2 to stay in the queue.":                                    "press2",
		"Press 2 to keep your place in the queue.":                         "attention", // and be called back?
		"请按2保留您的排队位置。":                                                     "attention",
		"Stay on the line, press 1.":                                       "attention",
		"保持在线，请按1。":                                                        "attention",
		"如需保持在线，请按1。":                                                      "press1",
		"坐席全忙，请不要挂机，继续等待，请按1。":                                             "attention",
		"客服人员正在处理其他来电，请您稍等片刻。":                                             "waiting",
		"正在分配坐席，请稍等。":                                                      "waiting",
		"坐席全忙，非常抱歉，请稍候。":                                                   "waiting",
		"Welcome to Acme. Thank you. Press 1 to keep holding.":             "attention",
		"如需继续等待请拨1。":                                                       "attention",
		"人工服务请拨打0，继续等待请拨打1。":                                               "attention",
		"继续等待请点击1。":                                                        "attention",
		"If you'd like to stay on hold, hit 1.":                            "attention",
		"To stay on hold, push the star key.":                              "attention",
		"感谢致电中国移动，不要挂断电话，坐席全忙，继续等待，请按1。":                                   "attention",
		"感谢致电小米，保持在线，我们的客服会尽快为您服务，继续等待，请按1。":                               "attention",
		"继续等待请拨数字1。":                                                       "attention",
		"如需继续等待，请点1。":                                                      "attention",
		"如需继续等待，请点击数字键1。":                                                  "attention",
		"如需继续等待，请摁1。":                                                      "attention",
		"To stay on hold, tap 1.":                                          "attention",
		"To stay in the queue, push button 1.":                             "attention",
		"欢迎拨打114预约挂号平台，当前排队人数较多，请耐心等候。":                                    "waiting",
		"对不起，现在是高峰期，请您耐心等待。":                                               "waiting",
		"等待超时，系统即将挂断。":                                                     "attention",
		"您等待的时间过长，通话将在10秒后自动挂断。":                                           "attention",
		"坐席全忙，本次通话即将结束，感谢您的来电。":                                            "attention",
		"坐席均已下班，不再排队，再见。":                                                  "attention",
		"坐席全忙，系统将在1分钟后自动挂断。":                                               "attention",
		"坐席全忙，将为您挂断电话。":                                                    "attention",
		"坐席全忙，请稍后重新致电。":                                                    "attention",
		"坐席全忙，请改日再拨。":                                                      "attention",
		"等待已超时，感谢您的来电。":                                                    "attention",
		"All agents are busy. Your call will now be disconnected.":         "attention",
		"All agents are busy. This call will now end.":                     "attention",
		"All lines are busy. Please try your call later.":                  "attention",
		"当前坐席全忙，请您挂机后再拨。":                                                  "attention",
		"All agents are busy. Goodbye.":                                    "attention",
		"If you stay on the line, you will be disconnected.":               "attention",
		"感谢您的耐心等待，请勿挂机。":                                                   "waiting",
		"请稍候，正在为您转接。":                                                      "waiting",
		"您好，欢迎致电客户服务中心。":                                                   "waiting",
		"[音乐]":    "waiting",
		"(Music)": "waiting",
		"Please hold for the next available agent.": "waiting",
		"Your call is important to us.":             "waiting",
		"喂？":                                        "human",
		"您好，工号 1234 为您服务。":                          "human",
		"感谢您的耐心等待，请问有什么可以帮您？":                       "human",
		"Hello?": "human",
		"Thanks for holding, this is Alex speaking.":                 "human",
		"Are you still there?":                                       "human",
		"您好，请输入您的验证码。":                                               "attention",
		"同意扣费请按1继续等待。":                                               "attention",
		"如需继续等待请按一，退订请按二。":                                           "attention",
		"继续等待请按一二。":                                                  "attention",
		"如果不想继续等待请按一。":                                               "attention",
		"继续等待请按十号键。":                                                 "attention",
		"继续等待请按1#":                                                   "attention",
		"请按1，继续等待请按2。":                                               "attention",
		"继续等待，请按两次1":                                                 "attention",
		"继续等待请按1确认授权。":                                               "attention",
		"退款请按0。":                                                     "attention",
		"请按1。":                                                       "attention",
		"继续等待无需按键。":                                                  "attention",
		"Press 1 to continue waiting or press 2 to leave a message.": "attention",
		"To continue waiting, press 10.":                             "attention",
		"To stop waiting, press 2.":                                  "attention",
		"'To continue waiting, press 1.'":                            "attention",
		"Don't press 1 to remain on hold":                            "attention",
		"To pay, press 1 to remain on hold.":                         "attention",
		"To remain on hold press 1 to authorize payment.":            "attention",
		"Enter your PIN and press one to remain on hold.":            "attention",
		"Press any key to continue waiting.":                         "attention",
		"otherwise unrecognized speech":                              "attention",
		"":                                                           "",

		// Words of a person or of a menu that recordings use in passing.
		"当前坐席全忙，下载手机App自助查单，不用再等待。":                                                           "waiting",
		"您前面还有1位客户，快到您了，请耐心等待。":                                                               "waiting",
		"您正在排队，即将轮到您，请不要挂机。":                                                                  "waiting",
		"您正在排队，马上轮到您了，请不要挂机。":                                                                 "waiting",
		"您正在排队，轮到您后将自动接通，请不要挂机。":                                                              "waiting",
		"排队期间请不要挂机，否则轮到您需要重新排队。":                                                              "waiting",
		"您好，轮到您了。":                                                                            "human",
		"不用排队，现在就给您办。":                                                                        "human",
		"来电高峰时间点一般为上午九点到十一点，请耐心等待。":                                                           "waiting",
		"坐席全忙，请耐心等待，晚点一定为您接通。":                                                                "waiting",
		"坐席全忙，全国网点一览请关注公众号，请继续等待。":                                                            "waiting",
		"All agents are busy. Keep in touch 24 hours a day with our mobile app. Please hold.": "waiting",
		"All agents are busy. You can also tap one of the links on our website. Please hold.": "waiting",
		"To stay on hold, touch one.":                                                         "attention",
		"坐席全忙，请继续等待或稍后致电。":                                                                    "waiting",
		"目前排队人数较多，您可以继续等待或者稍后再拨。":                                                             "waiting",
		"We are experiencing high call volumes. Please hold or try your call later.":          "waiting",
		"坐席全忙，继续等待或留言请稍后，或稍后再拨。":                                                              "attention",
		"Hey, you are in a queue, give me your name please.":                                  "attention",
		"Hello, you are in a queue, do you want a table.":                                     "attention",
		"坐席全忙，自助查询不用排队，我们将尽快为您接通。":                                                            "waiting",
	} {
		kind, key := queuePrompt(text)
		if kind+key != want {
			t.Errorf("queuePrompt(%q) = %q %q, want %q", text, kind, key, want)
		}
	}
}

func TestQueueRepeats(t *testing.T) {
	var q queuePrompts
	for _, tc := range []struct{ id, digit, want string }{
		{"one", "1", "press1"},
		{"two", "1", "press1"},   // new prompt, same key
		{"three", "2", "press2"}, // new prompt, changed key
		{"one", "1", ""},         // delayed redelivery
		{"four", "1", "press1"},
		{"five", "2", "press2"},
	} {
		kind, key := q.final(tc.id, "继续等待请按"+tc.digit)
		if kind+key != tc.want {
			t.Errorf("item %s got %q %q, want %q", tc.id, kind, key, tc.want)
		}
	}
}

func queueAgent(raw string) *Agent {
	return &Agent{
		Config: func(context.Context) (Config, error) { return Config{URL: raw, APIKey: "test-key"}, nil },
		LLM:    func(context.Context) (classify.Config, error) { return classify.Config{}, nil },
	}
}

func TestQueueConfig(t *testing.T) {
	a := queueAgent("")
	cfg := classify.Config{Provider: classify.ProviderOpenAI, BaseURL: "https://elsewhere.example/compatible-mode/v1"}
	a.LLM = func(context.Context) (classify.Config, error) { return cfg, nil }
	if err := a.QueueReady(t.Context()); err == nil {
		t.Fatal("would auto-send audio to unrelated classifier")
	}
	cfg.BaseURL = "https://ws-test.cn-beijing.maas.aliyuncs.com/compatible-mode/v1"
	a.Config = func(context.Context) (Config, error) { return Config{}, nil }
	if err := a.QueueReady(t.Context()); err == nil {
		t.Fatal("missing credentials")
	}
	cfg.APIKey = "test-fallback"
	got, key, err := a.queueConfig(t.Context())
	if err != nil || got != "wss://ws-test.cn-beijing.maas.aliyuncs.com/api-ws/v1/realtime?model=qwen3-asr-flash-realtime" || key != cfg.APIKey {
		t.Error("wrong derived config", err)
	}
	if err := queueAgent("wss://{WorkspaceId}.example.com/rt").QueueReady(t.Context()); err == nil {
		t.Error("accepted workspace placeholder")
	}
}

func TestQueueDoesNotRedirect(t *testing.T) {
	var followed atomic.Bool
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/other" {
			followed.Store(true)
		}
		http.Redirect(w, r, "/other", http.StatusTemporaryRedirect)
	}))
	defer s.Close()
	a := queueAgent("ws" + s.URL[4:])
	err := a.ListenQueue(t.Context(), 8000, make(chan []byte), func(service.QueueEvent) { t.Error("unexpected callback") })
	if followed.Load() || err != errQueueConnect {
		t.Error("followed redirect or unexpected error", err)
	}
}

func TestQueueWebsocket(t *testing.T) {
	for _, tc := range []struct {
		rate int
		mode string
		want []string
		err  error
	}{
		{8000, "agent", []string{"ready", "waiting", "press1", "human"}, nil},
		{16000, "agent", []string{"ready", "waiting", "press1", "human"}, nil},
		{16000, "fragment", []string{"ready", "press1", "human"}, nil},
		{16000, "cost", []string{"ready", "attention"}, nil},
		{16000, "notice", []string{"ready", "speech", "speech", "waiting", "human"}, nil},
		{16000, "rounds", []string{"ready", "press1", "press1", "press2", "human"}, nil},
		{16000, "out-of-order", []string{"ready", "attention"}, nil},
		{16000, "missing-id", []string{"ready", "attention"}, nil},
		{16000, "menu", []string{"ready", "attention"}, nil},
		{16000, "setup", nil, errQueueConnect},
		{16000, "error", []string{"ready"}, errQueueStream},
		{16000, "dropped", []string{"ready"}, errQueueStream},
		{16000, "cancel", []string{"ready"}, context.Canceled},
		{16000, "audio", []string{"ready"}, errQueueAudio},
	} {
		t.Run(fmt.Sprint(tc.rate, tc.mode), func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 6*time.Second)
			defer cancel()
			audio := sine(tc.rate, 300, 100*time.Millisecond, 500)
			done := make(chan struct{})
			pressed := make(chan struct{}, 4)
			awaitPress := func() {
				select {
				case <-pressed:
				case <-ctx.Done():
					t.Error("no confirmed key for independent prompt")
				}
			}
			s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				defer close(done)
				if r.URL.Query().Get("model") != "qwen3-asr-flash-realtime" || r.URL.Query().Get("workspace") != "foo" || r.Header.Get("Authorization") != "Bearer test-key" {
					t.Error("wrong model, workspace or credentials")
				}
				ws, err := websocket.Accept(w, r, nil)
				if err != nil {
					t.Error(err)
					return
				}
				defer ws.CloseNow()
				var req struct {
					Type    string
					Session struct {
						SampleRate int `json:"sample_rate"`
						Modalities []string
						Input      string                `json:"input_audio_format"`
						VAD        struct{ Type string } `json:"turn_detection"`
					}
				}
				if err := wsjson.Read(ctx, ws, &req); err != nil || req.Type != "session.update" || req.Session.SampleRate != tc.rate || req.Session.Input != "pcm" || !slices.Equal(req.Session.Modalities, []string{"text"}) || req.Session.VAD.Type != "server_vad" {
					t.Error("bad session setup", err)
					return
				}
				send := func(kind, id, text string) {
					wsjson.Write(ctx, ws, map[string]any{"type": kind, "item_id": id, "transcript": text, "text": text, "error": map[string]string{"message": "private test error"}})
				}
				if tc.mode == "setup" {
					send("error", "", "")
					return
				}
				send("session.updated", "", "")
				if tc.mode == "cancel" || tc.mode == "audio" {
					ws.Read(ctx)
					return
				}
				var appendEvent struct{ Type, Audio string }
				if err := wsjson.Read(ctx, ws, &appendEvent); err != nil || appendEvent.Type != "input_audio_buffer.append" {
					t.Error("not audio", err)
					return
				}
				if b, err := base64.StdEncoding.DecodeString(appendEvent.Audio); err != nil || !bytes.Equal(b, audio) {
					t.Error("bad audio frame")
				}
				const final = "conversation.item.input_audio_transcription.completed"
				switch tc.mode {
				case "agent":
					send("conversation.item.input_audio_transcription.text", "A", "请按2继续等待")
					send("response.function_call_arguments.done", "", "end_call")
					send("input_audio_buffer.committed", "A", "")
					send(final, "A", "请稍候")
					send(final, "B", "如需继续等待请按1")
					send(final, "B", "如需继续等待请按1")
					awaitPress()
					send(final, "C", "Hello, how may I help you?")
				case "rounds":
					const committed = "input_audio_buffer.committed"
					send(committed, "A", "")
					send(final, "A", "继续等待请按1")
					awaitPress()
					send(committed, "B", "")
					send(committed, "B", "")
					send(final, "A", "继续等待请按1")
					send(final, "B", "继续等待请按1")
					awaitPress()
					send(committed, "C", "")
					send(committed, "A", "")
					send(final, "C", "继续等待请按2")
					awaitPress()
					send(final, "D", "您好，请问有什么可以帮您？")
				case "fragment":
					send(final, "a", "如需继续等候，")
					send(final, "b", "请按一。")
					awaitPress()
					send(final, "c", "您好，这里是人工客服，我是工号三五七，请问有什么可以帮您？")
				case "cost":
					send(final, "a", "继续等待请按1。")
					send("input_audio_buffer.speech_started", "b", "")
					time.Sleep(queueTail + 80*time.Millisecond)
					send(final, "b", "按1视为同意扣费。")
				case "notice":
					send(final, "a", "您好。")
					send(final, "b", "按照来电顺序接听，请耐心等待。")
					send(final, "c", "我姓陈，您说。")
				case "out-of-order":
					send("input_audio_buffer.committed", "A", "")
					send("input_audio_buffer.committed", "B", "")
					send(final, "B", "继续等待请按1")
				case "missing-id":
					send(final, "", "继续等待请按1")
				case "menu":
					send(final, "A", "请输入您的身份证号码")
				case "error":
					send("error", "", "")
				}
			}))
			defer s.Close()
			a := queueAgent("ws" + s.URL[4:] + "/api-ws/v1/realtime?model=omni&workspace=foo")
			frames := make(chan []byte, 5)
			if tc.mode == "audio" {
				close(frames)
			} else if tc.mode != "cancel" {
				for i := 0; i < len(audio); i += pcm.FrameBytes(tc.rate) {
					frames <- audio[i : i+pcm.FrameBytes(tc.rate)]
				}
			}
			var got []string
			err := a.ListenQueue(ctx, tc.rate, frames, func(event service.QueueEvent) {
				got = append(got, event.Kind+event.Key)
				if event.Kind == "press" {
					if event.ItemID == "" {
						t.Error("key without a prompt")
					}
					pressed <- struct{}{}
				}
				if tc.mode == "fragment" && event.Kind == "human" && (!event.Confident || event.Text == "") {
					t.Error("strong human introduction was lost")
				}
				if tc.mode == "cancel" {
					cancel()
				}
			})
			if !slices.Equal(got, tc.want) || !errors.Is(err, tc.err) {
				t.Errorf("events %q, %v want %q, %v", got, err, tc.want, tc.err)
			}
			if err != nil && strings.Contains(err.Error(), "private") {
				t.Error("leaked model details")
			}
			select {
			case <-done:
			case <-time.After(time.Second):
				t.Error("websocket not closed")
			}
		})
	}
}
