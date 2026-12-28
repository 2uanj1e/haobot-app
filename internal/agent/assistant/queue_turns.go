package assistant

import (
	"context"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/f0rmatting/haobot/internal/agent/service"
)

const (
	// VAD has already allowed 400 ms of quiet. Allow a short follow-up
	// explaining the action (charges, consent or menu alternatives).
	queueTail       = 700 * time.Millisecond
	queueGreeting   = 1200 * time.Millisecond
	queueFragment   = 3 * time.Second
	queueFresh      = 3 * time.Second
	queueFinalLimit = 8 * time.Second
	queueVoiceLimit = 12 * time.Second
	// A key said this soon after other words may belong to them.
	queueLabel = 3 * time.Second
	// With the 400 ms before it, the longest pause inside an announcement.
	queueBreath = 1100 * time.Millisecond
)

// An automated attendant can introduce itself and ask a direct question.
// It can trigger a handoff, but must never authorize a spoken response.
var syntheticAgent = regexp.MustCompile(`语音(?:客服|坐席|座席|导航|服务|系统|助理|应答)|机器客服|数字(?:客服|助理)|虚拟|人工智能|ai(?:客服|助手|坐席|座席|助理)|\b(?:ai|digital|voice|automatic) (?:agent|representative|assistant|service|support|customer service)\b`)

type voiceItem struct {
	started   time.Time
	began     time.Time // on the line, however late the event came
	committed time.Time
	endMS     int
}

type speechSpan struct{ began, ended time.Time }

// Turns are owned by the socket's event loop. The only retained text is a
// short, temporary clause, an opening greeting or the semantic review window.
type queueTurns struct {
	ctx                       context.Context
	emit                      func(service.QueueEvent)
	reviewer                  queueReview
	prompts                   queuePrompts
	items                     map[string]*voiceItem
	pending                   []string
	sentMS                    int
	audible, done             bool
	candidate                 service.QueueEvent
	keyLast                   bool // nothing but a new choice could follow the candidate
	due, expires, pressed     time.Time
	fragment, greeting        string
	fragmentUntil, greetUntil time.Time
	greetExpires              time.Time
	review                    <-chan string
	reviewStop                context.CancelFunc
	reviewText, reviewLast    string    // with and without the greeting before it
	cachedWaiting             [2]string // the last such pair that was a recording
	history                   []string
	nextReview                time.Time
	said                      speechSpan // the statement to be judged next
	// The end of the last words that may be the label of a key said next.
	// A complete announcement after queue talk clears open, not unclear.
	// Whatever was said before named may be a label, but no refusal to wait.
	open, unclear, named time.Time
	// Nobody knows what was said before the audio starts. That may be a label
	// too, also when known talk up to cut has followed.
	start, cut time.Time
	calmed     bool      // a complete announcement has followed
	recorded   time.Time // the end of the last words that only a queue says
	stay       string    // the last "请不要挂机" or "请稍候"
	stayed     time.Time // and the end of the queue talk with it
}

func (t *queueTurns) early(on bool) {
	if t.audible != on {
		t.audible = on
		t.emit(service.QueueEvent{Kind: "speech", Early: on})
	}
}

func (t *queueTurns) alert(kind, text string) {
	t.done = true
	t.emit(service.QueueEvent{Kind: kind, Text: queueExcerpt(text)})
}

func (t *queueTurns) waiting(text string) {
	t.early(false)
	t.recordWaiting(text)
	t.emit(service.QueueEvent{Kind: "waiting"})
}

func (t *queueTurns) reviewed(kind string) {
	line := t.reviewText
	t.review = nil
	t.reviewStop()
	if kind == "waiting" {
		t.cachedWaiting = [2]string{line, t.reviewLast}
		t.waiting(line)
		return
	}
	if kind != "human" {
		kind = "attention"
	}
	t.alert(kind, line)
}

func (t *queueTurns) item(id string, now time.Time) *voiceItem {
	if t.items == nil {
		t.items = make(map[string]*voiceItem)
	}
	if t.items[id] == nil {
		t.items[id] = &voiceItem{started: now, began: now}
	}
	return t.items[id]
}

func (t *queueTurns) event(e serverEvent, now time.Time) error {
	id := e.ItemID
	if e.Type == "error" || e.Type == "session.finished" || e.Type == "conversation.item.input_audio_transcription.failed" {
		return errQueueStream
	}
	if t.prompts.seen[id] {
		return nil
	}
	switch e.Type {
	case "input_audio_buffer.speech_started":
		first := t.items == nil && t.sentMS > 0
		item := t.item(id, now)
		if (first || e.AudioStartMS > 0) && t.sentMS > e.AudioStartMS {
			item.began = now.Add(-time.Duration(t.sentMS-e.AudioStartMS) * time.Millisecond)
		}
		if first {
			// The audio starts anywhere in an announcement: "如果您不想"
			// may have been said just before "继续等待，请按1".
			t.start = now.Add(-time.Duration(t.sentMS) * time.Millisecond)
			t.cut = t.start
		}
	case "conversation.item.input_audio_transcription.text":
		t.item(id, now)
		// Volatile results can make the remote voice audible, never send
		// digits, speak or decide a conversation is safe to ignore.
		s := normalPrompt(e.Text + e.Stash)
		if t.greeting != "" && (knownTalk.MatchString(s) || (soundsQueued(s) || queueFact.MatchString(s)) && !soundsHuman(s)) {
			// A segmented long IVR may start with a single greeting. Give
			// it time to finish, still bounded by queueVoiceLimit. The
			// complete statement decides.
			t.greetUntil = now.Add(queueGreeting)
		}
		if !t.audible && soundsHuman(s) {
			t.early(true)
		}
		if t.candidate.Key != "" && timeoutLead.MatchString(s) {
			// "否则系统将…": the choice stays open while this is being said.
			t.expires = later(t.expires, now.Add(2*queueTail))
		}
	case "input_audio_buffer.speech_stopped":
		t.item(id, now).endMS = e.AudioEndMS
	case "input_audio_buffer.committed":
		if id == "" {
			return errQueueStream
		}
		item := t.item(id, now)
		if item.committed.IsZero() {
			item.committed = now
			t.pending = append(t.pending, id)
		}
	case "conversation.item.input_audio_transcription.completed":
		if len(t.pending) > 0 {
			// Decisions after an unresolved menu must not overtake it.
			if id != t.pending[0] {
				t.alert("attention", "")
				return nil
			}
			t.pending = t.pending[1:]
		}
		item := t.items[id]
		delete(t.items, id)
		fresh := queueFresh
		t.said = speechSpan{now, now}
		if item != nil {
			t.said.began = item.began
			if !item.committed.IsZero() {
				t.said.ended = item.committed
				fresh -= now.Sub(item.committed)
				if now.Sub(item.committed) >= queueFinalLimit {
					return errQueueStream
				}
			}
			if item.endMS > 0 && t.sentMS >= item.endMS {
				fresh = min(fresh, queueFresh-time.Duration(t.sentMS-item.endMS)*time.Millisecond)
			}
		}
		t.final(id, strings.TrimSpace(e.Transcript), now, fresh)
		// A tentative human greeting may be retracted by an empty final.
		// Keep listening only while another decision is still outstanding.
		if !t.done && t.audible && normalPrompt(e.Transcript) == "" &&
			len(t.pending) == 0 && len(t.items) == 0 && t.greeting == "" && t.review == nil {
			t.early(false)
		}
	}
	return nil
}

func (t *queueTurns) final(id, text string, now time.Time, fresh time.Duration) {
	said := t.said
	t.said = speechSpan{}
	if said.began.IsZero() {
		said = speechSpan{now, now}
	}
	if normalPrompt(text) == "" {
		// Noise or music: nothing was said, so nothing is decided.
		t.prompts.finish(id)
		if t.candidate.Key != "" {
			t.due = now.Add(queueTail)
		}
		return
	}
	if t.review != nil || utf8.RuneCountInString(text) > 320 {
		t.alert("attention", text)
		return
	}
	s := normalPrompt(text)
	stay := said.began.Sub(t.stayed) < queueLabel
	if last := t.prompts.lastKey; stay && bareWait.MatchString(s) && (last == "" || commandKey(s, false) != last) {
		// Then "继续等待，" is no condition either, unless the same choice is
		// announced again: "继续等待请按1，请不要挂机。"
		text = t.stay + "，" + text
		s = normalPrompt(text)
	}
	if hold := toldToStay.FindString(s); hold != "" {
		t.stay, t.stayed = hold, said.ended
	} else if stay && knownTalk.MatchString(s) {
		t.stayed = said.ended
	}
	if t.fragment != "" {
		left := t.fragment
		t.fragment = ""
		// Join only if the completed *whole* statement is a whitelisted
		// wait command. Never splice arbitrary clauses around a key.
		joined := left + " " + text
		if said.began.Before(t.fragmentUntil) && id != "" && !quotedOrQuestion(joined) &&
			commandKey(normalPrompt(joined), false) != "" {
			// The second half cannot renew a stale first half, even when
			// the second transcript itself arrived with no delay. The time
			// it took to say it does not count.
			fresh = min(fresh, t.fragmentUntil.Sub(said.began))
			text = joined
			s = normalPrompt(text)
		} else if !waitLead.MatchString(normalPrompt(left)) || commandKey(s, false) != "" {
			// An unmatched key still outstanding means a menu or ambiguity.
			t.alert("attention", text)
			return
		}
	}

	if tail := timeoutTail.MatchString(s) && !quotedOrQuestion(text); tail && (t.candidate.Key != "" || said.began.Sub(t.pressed) < queueLabel) {
		// "否则系统将自动挂断": the system still waits for this very key, or
		// just got it.
		t.prompts.finish(id)
		t.due, t.expires = now.Add(queueTail), later(t.expires, now.Add(fresh))
		return
	}
	kind, key := t.prompts.final(id, text)
	if kind == "human" && pleaseWait.MatchString(s) && said.began.Sub(t.recorded) < queueBreath {
		kind = "waiting" // "客服正忙，" and then "麻烦您稍候。"
	}
	if kind == "press" || kind == "waiting" && queueFact.MatchString(s) {
		t.recorded = said.ended
	}
	if t.candidate.Key != "" {
		// A second selectable action, a conflicting digit or an unrecognized
		// follow-up cancels a pending choice. Explicit repetitions extend
		// quiet observation but never the maximum age of the first prompt.
		if kind == "" && (repeatCue.MatchString(s) || t.prompts.lastKey == t.candidate.Key && shortKey.MatchString(s)) ||
			kind == "waiting" && t.keyLast && (calm.MatchString(s) || music.MatchString(s)) {
			t.due = now.Add(queueTail)
			return
		}
		if kind != "human" {
			t.alert("attention", text)
			return
		}
		t.candidate = service.QueueEvent{}
	}
	if kind == "" {
		return
	}
	greeting := t.greeting
	t.greeting = ""
	full := strings.TrimSpace(greeting + " " + text)
	if t.mayBeLabelled(text, s, kind == "press", said) {
		t.alert("attention", full)
		return
	}
	opening := normalPrompt(full)
	if greeting != "" && kind == "waiting" {
		if soundsHuman(opening) {
			kind = "human" // "让您久等了，" and then "请您稍候。"
		} else if !soundsQueued(opening) {
			kind = "attention" // "您好，" and then "您的退款需要等待。"
		}
	}
	switch {
	case kind == "press":
		if fresh <= queueTail {
			t.alert("attention", full)
			return
		}
		t.candidate = service.QueueEvent{Kind: "press", Key: key, ItemID: id}
		t.keyLast = keyLast.MatchString(s)
		t.due = now.Add(queueTail)
		t.expires = now.Add(fresh)
		t.early(false)
	case kind == "human" && (opening == "喂" || knownTalk.MatchString(opening) && !ownWords(opening)):
		t.early(true)
		if greeting == "" {
			t.greetExpires = now.Add(fresh)
		}
		t.greeting = full
		t.greetUntil = now.Add(queueGreeting)
	case kind == "human":
		if greeting != "" {
			fresh = min(fresh, t.greetExpires.Sub(now))
		}
		t.done = true
		t.emit(service.QueueEvent{Kind: "human", Text: queueExcerpt(full), Expires: now.Add(fresh),
			Confident: fresh > 0 && len(t.items) == 0 && !syntheticAgent.MatchString(opening) && strongAgent(opening)})
	case kind == "waiting" && !waitLead.MatchString(s):
		t.waiting(text)
	case id != "" && fresh > 0 && !quotedOrQuestion(text) && (waitLead.MatchString(s) || keyLead.MatchString(s) || keyOnly.MatchString(s)):
		t.fragment = text
		t.fragmentUntil = now.Add(min(queueFragment, fresh))
		t.early(false)
	case kind == "waiting":
		t.waiting(text)
	case interactivePrompt(s) || queueEnds(s) || question(text) || !t.reviewUnknown(full, text, now):
		t.alert("attention", full)
	}
}

// mayBeLabelled reports whether s has a key that the words before it may name.
// The service cuts a statement at its pauses: "结束等待，" followed by
// "请按1，继续等待，" reads like a request to press 1 for waiting. Any other
// statement is only remembered, unless it is known to be harmless.
func (t *queueTurns) mayBeLabelled(text, s string, command bool, said speechSpan) bool {
	if calmStart.MatchString(s) {
		t.open, t.calmed = time.Time{}, true
	}
	soon := func(end time.Time) bool { return said.began.Sub(end) < queueLabel }
	doubt := soon(t.open) || soon(t.unclear)
	labelled := doubt || soon(t.named)
	doubt = doubt || !t.calmed && soon(t.start)
	switch {
	case keyLast.MatchString(s) || keyLead.MatchString(s):
		return doubt
	case command || keyOnly.MatchString(s):
		// "[转人工，]请稍候，请按1，继续等待，": a label comes before the key.
		// "按1继续等待" in one breath is a choice of its own.
		return doubt || labelled || soon(t.cut) && (soon(t.start) || !oneBreath.MatchString(text))
	case knownTalk.MatchString(s):
		if openTalk.MatchString(s) && !calm.MatchString(s) {
			t.open = said.ended
		}
		// "请稍候" or "坐席全忙" does not part a label from its key.
		if !nameless.MatchString(s) || labelled {
			t.named = said.ended
		}
		if soon(t.cut) {
			t.cut = said.ended
		}
	case doubt || !waitLead.MatchString(s) && !music.MatchString(s):
		t.unclear = said.ended
	}
	return false
}

func later(a, b time.Time) time.Time {
	if a.After(b) {
		return a
	}
	return b
}

// tick is evaluated only after draining ASR events that have already arrived.
// A delayed timer is never permission to act on stale input.
func (t *queueTurns) tick(now time.Time) error {
	for _, item := range t.items {
		if !item.committed.IsZero() {
			if now.Sub(item.committed) >= queueFinalLimit {
				return errQueueStream
			}
		} else if elapsed := now.Sub(item.started); elapsed >= queueVoiceLimit {
			t.alert("attention", "")
			return nil
		} else if elapsed >= queueVoiceLimit/2 {
			t.early(true)
		}
	}
	if t.candidate.Key != "" {
		if !now.Before(t.expires) {
			t.alert("attention", "")
			return nil
		}
		if len(t.items) == 0 && !now.Before(t.due) {
			t.candidate.Expires = t.expires
			t.pressed, t.recorded = now, time.Time{}
			t.emit(t.candidate)
			t.candidate = service.QueueEvent{}
		}
	}
	if t.greeting != "" && !now.Before(t.greetUntil) && (len(t.items) == 0 || now.Sub(t.greetUntil) >= queueFragment) {
		t.alert("human", t.greeting)
		return nil
	}
	if t.fragment != "" && !now.Before(t.fragmentUntil) && (len(t.items) == 0 || now.Sub(t.fragmentUntil) >= queueFragment) {
		fragment := t.fragment
		t.fragment = ""
		if !waitLead.MatchString(normalPrompt(fragment)) {
			t.alert("attention", fragment)
		} else {
			t.waiting(fragment)
		}
	}
	return nil
}
