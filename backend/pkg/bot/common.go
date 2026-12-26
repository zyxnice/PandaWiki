package bot

import (
	"context"

	"github.com/chaitin/panda-wiki/domain"
)

type GetQAFun func(ctx context.Context, msg string, info domain.ConversationInfo, ConversationID string) (chan string, error)

// DrainAnswer takes, in the background, what is left of an answer of a
// GetQAFun that its reader stopped reading (on an error): the answer gets to
// its end instead of waiting for a reader forever, and its question is no
// longer recorded as being answered. Nothing is taken from an answer read to
// its end.
func DrainAnswer(answer <-chan string) {
	go func() {
		for range answer {
		}
	}()
}
