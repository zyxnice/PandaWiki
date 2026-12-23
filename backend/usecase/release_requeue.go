package usecase

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/chaitin/panda-wiki/domain"
)

const (
	// a version not indexed this long after it was published may never have
	// been sent to the consumer
	unsentVersionAfter = 10 * time.Minute
	// older ones are left to RequeueUnfinishedVectors at the next start
	unsentVersionWindow = 24 * time.Hour
)

// resentVersions are the versions RequeueUnsentVersions sent again.
type resentVersions struct {
	mu  sync.Mutex
	ids map[string]bool
}

// RequeueUnsentVersions sends the versions of the live releases that never
// reached the consumer: a release is made first and its documents are sent
// after that, which fails when the message queue is down or the api stops
// in between. Until they are indexed, search and answers use the versions
// before them. Returns how many were sent.
//
// The database does not tell a version that was not sent from one waiting
// in a long queue, so each is sent once more at most (the consumer skips
// the second message of a version it has indexed); if that one gets lost
// too, the queue has lost its state and the consumer starts again, see
// RequeueUnfinishedVectors.
func (u *NodeUsecase) RequeueUnsentVersions(ctx context.Context) (int, error) {
	u.resent.mu.Lock()
	defer u.resent.mu.Unlock()
	now := time.Now()
	versions, err := u.nodeRepo.ListUnindexedVersions(ctx, now.Add(-unsentVersionWindow), now.Add(-unsentVersionAfter))
	if err != nil {
		return 0, fmt.Errorf("list unindexed versions: %w", err)
	}
	resent := make(map[string]bool, len(versions))
	for _, v := range versions {
		if u.resent.ids[v.ID] {
			resent[v.ID] = true
		}
	}
	u.resent.ids = resent // without those indexed or replaced since
	n := 0
	for _, v := range versions {
		// the consumer has it: learning it, or failed to (then it is for
		// the user to try again)
		if resent[v.ID] || v.RagInfo.SyncedAt.After(v.UpdatedAt) {
			continue
		}
		if err := u.ragRepo.AsyncUpdateNodeReleaseVector(ctx, []*domain.NodeReleaseVectorRequest{
			{KBID: v.KBID, NodeReleaseID: v.ID, Action: "upsert"},
		}); err != nil {
			return n, fmt.Errorf("enqueue version %s: %w", v.ID, err)
		}
		resent[v.ID] = true
		n++
	}
	return n, nil
}
