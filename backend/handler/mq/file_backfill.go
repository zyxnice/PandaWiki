package mq

import (
	"context"
	"time"

	"github.com/chaitin/panda-wiki/log"
	"github.com/chaitin/panda-wiki/repo/pg"
)

const (
	// fileBackfillInterval: later passes only look for content an older
	// image saved meanwhile (a rollback)
	fileBackfillInterval = time.Hour
	// fileBackfillMinPause and fileBackfillDuty keep the shared database
	// mostly free: after each page the task rests at least twice as long as
	// the page took
	fileBackfillMinPause   = 100 * time.Millisecond
	fileBackfillDuty       = 2
	fileBackfillErrorPause = 30 * time.Second
)

// FileBackfillHandler registers, in the background, the files of content
// that was saved without it (see pg.FileAccessRepository.BackfillStep). It
// goes on where the last process stopped.
type FileBackfillHandler struct {
	logger *log.Logger
	repo   *pg.FileAccessRepository
}

func NewFileBackfillHandler(logger *log.Logger, repo *pg.FileAccessRepository) *FileBackfillHandler {
	h := &FileBackfillHandler{logger: logger.WithModule("handler.mq.file_backfill"), repo: repo}
	go h.run(context.Background())
	return h
}

func (h *FileBackfillHandler) run(ctx context.Context) {
	for {
		h.cleanup(ctx)
		h.pass(ctx)
		if !sleep(ctx, fileBackfillInterval) {
			return
		}
	}
}

// cleanup deletes what is left of deleted knowledge bases. It counts for
// nothing, so what cannot be deleted now is deleted an hour later.
func (h *FileBackfillHandler) cleanup(ctx context.Context) {
	if err := h.repo.DeleteOrphanFileRows(ctx); err != nil {
		h.logger.Error("delete files of deleted knowledge bases failed", log.Error(err))
	}
}

// pass works through one pass. Errors (a lock wait, the database being
// away) are retried after a pause: the position only moves with a page.
func (h *FileBackfillHandler) pass(ctx context.Context) {
	start := time.Now()
	for {
		err := h.repo.StartBackfillPass(ctx)
		if err == nil {
			break
		}
		h.logger.Error("start file registration pass failed", log.Error(err))
		if !sleep(ctx, fileBackfillErrorPause) {
			return
		}
	}
	for {
		pageStart := time.Now()
		more, err := h.repo.BackfillStep(ctx)
		pause := max(fileBackfillMinPause, fileBackfillDuty*time.Since(pageStart))
		if err != nil {
			h.logger.Error("register files of existing content failed", log.Error(err))
			pause = fileBackfillErrorPause
		} else if !more {
			h.logger.Info("files of existing content registered", log.Any("took", time.Since(start).Round(time.Millisecond)))
			return
		}
		if !sleep(ctx, pause) {
			return
		}
	}
}

func sleep(ctx context.Context, d time.Duration) bool {
	select {
	case <-ctx.Done():
		return false
	case <-time.After(d):
		return true
	}
}
