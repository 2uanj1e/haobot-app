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
)

// An automated attendant can introduce itself and ask a direct question.
// It can trigger a handoff, but must never authorize a spoken response.
var syntheticAgent = regexp.MustCompile(`语音(?:客服|坐席|座席|导航|服务|系统|助理|应答)|机器客服|数字(?:客服|助理)|虚拟|人工智能|ai(?:客服|助手|坐席|座席|助理)|\b(?:ai|digital|voice|automatic) (?:agent|representative|assistant|service|support|customer service)\b`)

type voiceItem struct {
	started   time.Time
	committed time.Time
	endMS     int
}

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
	due, expires              time.Time
	fragment, greeting        string
	fragmentUntil, greetUntil time.Time
	greetExpires              time.Time
	review                    <-chan string
	reviewStop                context.CancelFunc
	reviewText, cachedWaiting string
	history                   []string
	nextReview                time.Time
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
		t.cachedWaiting = line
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
		t.items[id] = &voiceItem{started: now}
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
		t.item(id, now)
	case "conversation.item.input_audio_transcription.text":
		t.item(id, now)
		// Volatile results can make the remote voice audible, never send
		// digits, speak or decide a conversation is safe to ignore.
		s := normalPrompt(e.Text + e.Stash)
		if t.greeting != "" && queueVoice.MatchString(s) && !humanVoice.MatchString(s) {
			// A segmented long IVR may start with a single greeting. Give
			// it time to finish, still bounded by queueVoiceLimit.
			t.greetUntil = now.Add(queueGreeting)
		}
		if greetingOnly.MatchString(s) || humanVoice.MatchString(s) {
			t.early(true)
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
		if item != nil {
			if !item.committed.IsZero() {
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
	if t.review != nil || utf8.RuneCountInString(text) > 320 {
		t.alert("attention", text)
		return
	}
	s := normalPrompt(text)
	if t.fragment != "" {
		left := t.fragment
		t.fragment = ""
		// Join only if the completed *whole* statement is a whitelisted
		// wait command. Never splice arbitrary clauses around a key.
		joined := left + " " + text
		if now.Before(t.fragmentUntil) && id != "" && !quotedOrQuestion(joined) &&
			commandKey(normalPrompt(joined), false) != "" {
			// The second half cannot renew a stale first half, even when
			// the second transcript itself arrived with no delay.
			fresh = min(fresh, t.fragmentUntil.Sub(now))
			text = joined
			s = normalPrompt(text)
		} else if !waitLead.MatchString(normalPrompt(left)) {
			// An unmatched key still outstanding means a menu or ambiguity.
			t.alert("attention", text)
			return
		}
	}

	kind, key := t.prompts.final(id, text)
	if t.candidate.Key != "" {
		// A second selectable action, a conflicting digit or an unrecognized
		// follow-up cancels a pending choice. Explicit repetitions extend
		// quiet observation but never the maximum age of the first prompt.
		if kind == "" && (repeatCue.MatchString(s) || t.prompts.lastKey == t.candidate.Key && shortKey.MatchString(s)) ||
			(s != "" && timeoutTail.MatchString(s) && !quotedOrQuestion(text)) {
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
	switch {
	case kind == "press":
		if fresh <= queueTail {
			t.alert("attention", text)
			return
		}
		t.candidate = service.QueueEvent{Kind: "press", Key: key, ItemID: id}
		t.due = now.Add(queueTail)
		t.expires = now.Add(fresh)
		t.early(false)
	case greetingOnly.MatchString(s) && greeting == "":
		t.early(true)
		t.greeting = text
		t.greetUntil = now.Add(queueGreeting)
		t.greetExpires = now.Add(fresh)
	case kind == "human":
		if greeting != "" {
			fresh = min(fresh, t.greetExpires.Sub(now))
		}
		text = strings.TrimSpace(greeting + " " + text)
		s = normalPrompt(text)
		t.done = true
		t.emit(service.QueueEvent{Kind: "human", Text: queueExcerpt(text), Expires: now.Add(fresh),
			Confident: fresh > 0 && len(t.items) == 0 && !syntheticAgent.MatchString(s) && strongAgent(s)})
	case kind == "waiting" && !waitLead.MatchString(s):
		t.waiting(text)
	case id != "" && fresh > 0 && !quotedOrQuestion(text) && (waitLead.MatchString(s) || keyLead.MatchString(s) || keyOnly.MatchString(s)):
		t.fragment = text
		t.fragmentUntil = now.Add(min(queueFragment, fresh))
		t.early(false)
	case kind == "waiting":
		t.waiting(text)
	case interactivePrompt(s) || haltVoice.MatchString(s) || !t.reviewUnknown(text, now):
		t.alert("attention", text)
	}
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
			t.emit(t.candidate)
			t.candidate = service.QueueEvent{}
		}
	}
	if t.greeting != "" && !now.Before(t.greetUntil) && (len(t.items) == 0 || now.Sub(t.greetUntil) >= queueFragment) {
		t.alert("human", t.greeting)
		return nil
	}
	if t.fragment != "" && !now.Before(t.fragmentUntil) {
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
