package nats

import (
	"testing"

	"github.com/chaitin/panda-wiki/domain"
)

// Indexing a long document can take longer than the default bound.
func TestHandlerTimeoutPerTopic(t *testing.T) {
	if got := handlerTimeout(domain.VectorTaskTopic); got != vectorHandlerTimeout {
		t.Errorf("vector topic: %v", got)
	}
	if got := handlerTimeout("apps.other"); got != consumerHandlerTimeout {
		t.Errorf("other topic: %v", got)
	}
}
