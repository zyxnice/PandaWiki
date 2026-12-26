package domain

import (
	"bytes"
	"sync"
)

// ConversationState is the answer to a question asked through a WeChat bot
// while it comes: the bot appends it piece by piece (Append, then Finish),
// and the answer pages opened meanwhile (share/v1/app/wechat/service/answer:
// any number, a refreshed page is a new one) each read it from where they
// are (Answer). Appending never waits for a page, so the answer is complete
// also when nobody reads it or a page stopped reading.
type ConversationState struct {
	// KBID is the knowledge base the question was asked in; the answer page
	// only serves it for that one.
	KBID     string
	Question string

	mu      sync.Mutex
	answer  bytes.Buffer  // the answer so far
	done    bool          // the answer is complete (or failed: no more comes)
	changed chan struct{} // closed when answer grows or done is set; nil: nobody waits
}

// Append adds content to the answer.
func (s *ConversationState) Append(content string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.answer.WriteString(content)
	s.notifyLocked()
}

// Finish marks the answer complete: nothing more comes.
func (s *ConversationState) Finish() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.done = true
	s.notifyLocked()
}

// Answer returns the answer from byte offset from on (what a reader that has
// the first from bytes has not seen yet), whether it is complete, and a
// channel closed at the next change. A reader that is not done passes
// from+len(content) next time, once the channel is closed.
func (s *ConversationState) Answer(from int) (content string, done bool, changed <-chan struct{}) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if b := s.answer.Bytes(); from < len(b) {
		content = string(b[from:])
	}
	if s.changed == nil {
		s.changed = make(chan struct{})
	}
	return content, s.done, s.changed
}

func (s *ConversationState) notifyLocked() {
	if s.changed != nil {
		close(s.changed)
		s.changed = nil
	}
}

// ConversationManager
var ConversationManager = sync.Map{}

type WechatStatic struct {
	BaseUrl   string `json:"base_url"`
	ImagePath string `json:"image_path"`
}
