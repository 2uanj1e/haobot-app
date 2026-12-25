package assistant

import (
	"strconv"
	"testing"
)

func TestQueueRoundBoundaries(t *testing.T) {
	// Deliberately use no sleeps. Distinct completed requests may arrive
	// back to back, for example after the network buffers several messages.
	var q queuePrompts
	for _, tc := range []struct{ id, words, want string }{
		{"a", "如需继续等待请按一", "press1"},
		{"a", "如需继续等待请按一", ""},
		{"b", "如需继续等待请按一", "press1"},
		{"c", "如需继续等待请按七", "press7"},
		{"a", "如需继续等待请按一", ""}, // late redelivery
		{"d", "重复一遍，请按7", ""},
		{"e", "为保持您的排队位置，请按3。", "press3"},
		{"f", "我再重复一遍。", ""},
		{"g", "请按三号键", ""},
		{"h", "继续等待请按井号键。", "press#"},
		{"i", "To remain on hold, press the star key.", "press*"},
		{"j", "I repeat, press star.", ""},
		{"k", "Press 1 to keep your place in the queue. I repeat:", "press1"},
		{"l", "Press one.", ""},
		{"m", "To continue waiting, press 0.", "press0"},
		{"n", "Again, to continue waiting, press 0.", ""},
		{"o", "To continue waiting, press 0.", "press0"},
	} {
		kind, key := q.final(tc.id, tc.words)
		if kind+key != tc.want {
			t.Errorf("%s %q: got %q, want %q", tc.id, tc.words, kind+key, tc.want)
		}
	}
}

func TestQueueRestatements(t *testing.T) {
	for text, want := range map[string]string{
		"如需继续等待，请按1。重复一遍，请按一。":                                                      "press1",
		"如需继续等待，请按井号键。我再说一遍，继续等待请按#。":                                               "press#",
		"如需继续等待，请按一。再重复一次，按2。":                                                      "attention",
		"如需继续等待，请按一。重复一遍，请按1同意授权。":                                                  "attention",
		"请按1，重复一遍，请按1。":                                                             "attention",
		"为保留您的排队位置，请按2；退出请按0。":                                                      "attention",
		"To remain on hold press one. I repeat, press 1.":                           "press1",
		"Press 2 to stay on the line. Once again, press two to remain on hold.":     "press2",
		"Press 3 to stay on the line. Again, press 4.":                              "attention",
		"To continue holding press one again.":                                      "attention",
		"To remain on hold press one. I repeat, press one to confirm your payment.": "attention",
		"Press one, again, press one.":                                              "attention",
	} {
		kind, key := queuePrompt(text)
		if kind+key != want {
			t.Errorf("%q: got %q, want %q", text, kind+key, want)
		}
	}
}

func TestQueueRestatementCannotAuthorize(t *testing.T) {
	for _, tc := range [][]string{
		{"请按一。"},
		{"继续等待请按一。", "请按一。"},
		{"继续等待请按一。", "重复一遍，请按二。"},
		{"继续等待请按一。", "重复一遍，按一确认付款。"},
		{"继续等待请按一。", "请耐心等候。", "重复一遍，请按一。"},
		{"To remain on hold press 1.", "I repeat.", "Press two."},
		{"To remain on hold press 1.", "I repeat, press one to subscribe."},
	} {
		var q queuePrompts
		for i, text := range tc {
			kind, key := q.final(strconv.Itoa(i), text)
			if i == len(tc)-1 && (kind != "attention" || key != "") {
				t.Errorf("%q: got %q %q, want attention", tc, kind, key)
			}
		}
	}
	for _, id := range []string{"", "  "} {
		var q queuePrompts
		kind, key := q.final(id, "如需继续等候，请按一。")
		if kind != "attention" || key != "" {
			t.Fatalf("item %q without identity could send %q %q", id, kind, key)
		}
	}
}
