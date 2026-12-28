package assistant

import (
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/f0rmatting/haobot/internal/agent/service"
)

// announcements are varied ones the app's tests read as well.
type announcements struct {
	Waiting []string          // the queue goes on, nothing to do
	Press   map[string]string // the only key there is means to wait
	Never   []string          // the key of another choice comes first
	Human   []string          // somebody picked up
}

func queueAnnouncements(t *testing.T) (all announcements) {
	t.Helper()
	data, err := os.ReadFile("../../../handoff-ios/HandoffKit/Tests/HandoffKitTests/Fixtures/queue.json")
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, &all); err != nil {
		t.Fatal(err)
	}
	return all
}

// cutAt returns the text whole and cut at one, at two and at all of the places.
func cutAt(text string, places []int) (all [][]string) {
	cut := func(at ...int) {
		var parts []string
		from := 0
		for _, to := range append(at, len(text)) {
			if part := strings.TrimSpace(text[from:to]); part != "" {
				parts = append(parts, part)
			}
			from = to
		}
		all = append(all, parts)
	}
	cut()
	for i, first := range places {
		cut(first)
		for _, second := range places[i+1:] {
			cut(first, second)
		}
	}
	if len(places) > 2 {
		cut(places...)
	}
	return all
}

func characters(text string) (at []int) {
	for i := range text {
		if i > 0 {
			at = append(at, i)
		}
	}
	return at
}

func punctuation(text string) (at []int) {
	for i, r := range text {
		if end := i + utf8.RuneLen(r); unicode.IsPunct(r) && r != '\'' && end < len(text) {
			at = append(at, end)
		}
	}
	return at
}

// speak lays the parts out in time. The recognizer cuts after 400 ms of quiet.
func speak(parts []string, pause int) (out []spoken) {
	at := 0
	for _, part := range parts {
		length := utf8.RuneCountInString(part) * 200
		if part[0] < utf8.RuneSelf {
			length = len(part) * 60
		}
		out = append(out, spoken{at, at + length + 400, at + length + 500, part})
		at += length + pause
	}
	return out
}

// decisions leaves out what only opens or mutes the sound.
func decisions(events []service.QueueEvent) (got []string) {
	for _, e := range events {
		if e.Kind != "speech" {
			got = append(got, e.Kind+e.Key)
		}
	}
	return slices.Compact(got)
}

func pressed(got []string) bool {
	return slices.ContainsFunc(got, func(e string) bool { return strings.HasPrefix(e, "press") })
}

func TestQueueAnnouncements(t *testing.T) {
	all := queueAnnouncements(t)
	check := func(text string, alsoAt []int, want string, ok func(got []string) bool) {
		places := punctuation(text)
		cuts := cutAt(text, places)
		for _, at := range alsoAt {
			if !slices.Contains(places, at) {
				cuts = append(cuts, []string{text[:at], text[at:]})
			}
		}
		t.Run(text, func(t *testing.T) {
			t.Parallel()
			for _, parts := range cuts {
				for _, pause := range []int{440, 800, 1400} {
					if got := decisions(hearQueue(t, speak(parts, pause))); !ok(got) {
						t.Errorf("%q, pauses of %d ms: %v, want %s", parts, pause, got, want)
					}
					if len(parts) == 1 {
						break
					}
				}
			}
		})
	}
	for _, text := range all.Waiting {
		check(text, nil, "waiting only", func(got []string) bool { return slices.Equal(got, []string{"waiting"}) })
	}
	for text, key := range all.Press {
		check(text, nil, "press"+key, func(got []string) bool {
			got = slices.DeleteFunc(slices.Clone(got), func(e string) bool { return e == "waiting" })
			return slices.Equal(got, []string{"press" + key})
		})
	}
	for _, text := range all.Never {
		// The service may also cut within a sentence or a word.
		check(text, characters(text), "no key", func(got []string) bool { return !pressed(got) })
	}
	for _, text := range all.Human {
		check(text, nil, "the owner to be told", func(got []string) bool {
			return !pressed(got) && len(got) > 0 && (got[len(got)-1] == "human" || got[len(got)-1] == "attention")
		})
	}
}

// The owner may ask for the listener at any moment of an announcement. What
// was said until then may be the refusal to which the first key belongs.
func TestQueueListenerStartsInMidAnnouncement(t *testing.T) {
	all := queueAnnouncements(t)
	for _, text := range all.Never {
		t.Run(text, func(t *testing.T) {
			t.Parallel()
			for _, at := range append(characters(text), 0) {
				rest := strings.TrimSpace(text[at:])
				for _, parts := range cutAt(rest, punctuation(rest)) {
					if got := decisions(hearQueueAfter(t, 20, speak(parts, 800))); pressed(got) {
						t.Errorf("%q: %v", parts, got)
					}
				}
			}
		})
	}
	for heard, want := range map[string]string{
		"继续等待，请按1。":                                                 "attention", // 如果您不想 |
		"继续排队请按井号键，":                                                "attention", // 取消 |
		"continue holding, press 1.":                                "attention", // If you do not wish to |
		"stay on the line, press 1.":                                "attention",
		"请按1，继续等待，":                                                 "attention", // 结束等待，|
		"请稍候，请按1，继续等待，":                                             "attention", // 转人工客服，|
		"如需继续等待，请按1。":                                               "press1",    // a condition of its own
		"所有坐席均忙，继续等待请按1。":                                           "press1",
		"To stay on the line, press 1.":                             "attention", // If you do not want |
		"If you'd like to continue holding, press 1.":               "press1",
		"All our agents are busy. To continue holding, press 1.":    "press1",
		"Welcome to Acme Support. To continue holding, press pound": "attention",
	} {
		if got := decisions(hearQueueAfter(t, 20, speak([]string{heard}, 0))); !slices.Equal(got, []string{want}) {
			t.Errorf("%q first: %v, want %s", heard, got, want)
		}
	}
	// Nor can a key said more than three seconds after the start.
	for _, parts := range [][]string{
		{"坐席全忙。", "您前面还有3位客户。", "按1继续等待。"},
		{"正在为您转接人工客服。", "坐席全忙。", "按1继续等待。"},
		{"All agents are busy.", "You are number 3 in the queue.", "Press 1 to continue holding."},
	} {
		if got := decisions(hearQueueAfter(t, 20, speak(parts, 800))); !slices.Equal(got, []string{"waiting", "press1"}) {
			t.Errorf("%q: %v", parts, got)
		}
	}
	// After four seconds of music it cannot belong to anything else.
	if got := decisions(hearQueueAfter(t, 4000, speak([]string{"继续等待，请按1。"}, 0))); !slices.Equal(got, []string{"press1"}) {
		t.Errorf("after music: %v", got)
	}
}

func TestQueueKeyAfterOtherWords(t *testing.T) {
	for _, tc := range []struct {
		name       string
		statements []spoken
		want       string
	}{
		{"soon after a label", []spoken{{0, 1000, 1100, "所有坐席均忙，结束等待，"}, {3900, 5900, 6000, "请按1，继续等待，"}}, "attention"},
		{"long after a label", []spoken{{0, 1000, 1100, "所有坐席均忙，结束等待，"}, {4100, 6100, 6200, "请按1，继续等待，"}}, "press1"},
		{"with noise in between", []spoken{{0, 1000, 1100, "所有坐席均忙，结束等待，"}, {1200, 1400, 1500, ""}, {2000, 4000, 4100, "请按1，继续等待，"}}, "attention"},
		{"the label itself in two parts", []spoken{{0, 1500, 1600, "感谢您的等待，如果您不想"}, {2500, 3500, 3600, "继续等待，"}, {4900, 6900, 7000, "请按1，继续等待，"}}, "attention"},
		{"after music", []spoken{{0, 1000, 1100, "[音乐]"}, {1200, 4000, 4100, "如需继续等待，请按1。"}}, "press1"},
		{"after a condition that ends", []spoken{{0, 4000, 4100, "如果您继续等待，我们会尽快为您接通。"}, {12000, 14000, 14100, "继续等待请按1。"}}, "press1"},
	} {
		events := hearQueue(t, tc.statements)
		if last := events[len(events)-1]; last.Kind+last.Key != tc.want {
			t.Errorf("%s: %+v, want %s", tc.name, events, tc.want)
		}
	}
}

// A stalled connection delivers the events late, which must not make the
// pause between the two statements look longer.
func TestQueuePauseIsMeasuredInTheAudio(t *testing.T) {
	var got []string
	run := queueTurns{ctx: t.Context(), emit: func(e service.QueueEvent) { got = append(got, e.Kind+e.Key) }}
	start := time.Now()
	run.sentMS = 1500
	run.event(serverEvent{Type: "input_audio_buffer.speech_started", ItemID: "a"}, start)
	run.event(serverEvent{Type: queueFinalEvent, ItemID: "a", Transcript: "所有坐席均忙，结束等待，"}, start.Add(1500*time.Millisecond))
	// Said after one second of quiet, reported after four.
	now := start.Add(5500 * time.Millisecond)
	run.sentMS = 5500
	run.event(serverEvent{Type: "input_audio_buffer.speech_started", ItemID: "b", AudioStartMS: 2500}, now)
	run.event(serverEvent{Type: queueFinalEvent, ItemID: "b", Transcript: "请按1，继续等待，"}, now)
	if !slices.Equal(got, []string{"waiting", "attention"}) {
		t.Errorf("events %v", got)
	}
}
