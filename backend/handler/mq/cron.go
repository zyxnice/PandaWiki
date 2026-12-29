package mq

import (
	"context"
	"time"

	"github.com/robfig/cron/v3"

	"github.com/chaitin/panda-wiki/domain"
	"github.com/chaitin/panda-wiki/log"
	"github.com/chaitin/panda-wiki/repo/pg"
	"github.com/chaitin/panda-wiki/usecase"
)

type CronHandler struct {
	logger      *log.Logger
	statRepo    *pg.StatRepository
	nodeRepo    *pg.NodeRepository
	statUseCase *usecase.StatUseCase
	nodeUseCase *usecase.NodeUsecase
	shareLinks  *pg.ShareLinkRepo
}

func NewCronHandler(logger *log.Logger, statRepo *pg.StatRepository, nodeRepo *pg.NodeRepository, statUseCase *usecase.StatUseCase, nodeUseCase *usecase.NodeUsecase, shareLinks *pg.ShareLinkRepo) (*CronHandler, error) {
	h := &CronHandler{
		shareLinks:  shareLinks,
		statRepo:    statRepo,
		nodeRepo:    nodeRepo,
		statUseCase: statUseCase,
		nodeUseCase: nodeUseCase,
		logger:      logger.WithModule("handler.mq.cron"),
	}
	cron := cron.New()

	// 每小时 */10 分执行聚合统计数据任务
	if _, err := cron.AddFunc("*/10 */1 * * *", h.AggregateHourlyStats); err != nil {
		h.logger.Error("failed to add cron job for aggregating hourly stats", log.Error(err))
		return nil, err
	}
	h.logger.Info("add cron job", log.String("cron_id", "aggregate_hourly_stats"))

	// 每小时1分执行清理旧数据任务
	if _, err := cron.AddFunc("1 */1 * * *", h.RemoveOldStatData); err != nil {
		h.logger.Error("failed to add cron job for removing old data", log.Error(err))
		return nil, err
	}
	h.logger.Info("add cron job", log.String("cron_id", "remove_old_stat_data"))

	// 每天0点执行清理90天前的小时统计数据
	if _, err := cron.AddFunc("3 0 * * *", h.CleanupOldHourlyStats); err != nil {
		h.logger.Error("failed to add cron job for cleaning up old hourly stats", log.Error(err))
		return nil, err
	}
	h.logger.Info("add cron job", log.String("cron_id", "cleanup_old_hourly_stats"))

	// 启动时先异步跑一次
	go func() {
		if err := h.nodeUseCase.SyncRagNodeStatus(context.Background()); err != nil {
			h.logger.Error("initial sync rag node status failed", log.Error(err))
		}
	}()
	if _, err := cron.AddFunc("26 * * * *", h.SyncRagNodeStatus); err != nil {
		h.logger.Error("failed to sync rag node status", log.Error(err))
		return nil, err
	}
	h.logger.Info("add cron job", log.String("cron_id", "sync_rag_node_status"))

	// 每10分钟把已经发布、但没能发给向量化队列的文档版本补发一次
	if _, err := cron.AddFunc("5-59/10 * * * *", h.RequeueUnsentVersions); err != nil {
		h.logger.Error("failed to add cron job for requeueing unsent versions", log.Error(err))
		return nil, err
	}
	h.logger.Info("add cron job", log.String("cron_id", "requeue_unsent_versions"))

	// 每天2点执行清理30天前的node_release_backup数据
	if _, err := cron.AddFunc("0 2 * * *", h.CleanupOldNodeReleaseBackups); err != nil {
		h.logger.Error("failed to add cron job for cleaning up old node release backups", log.Error(err))
		return nil, err
	}
	h.logger.Info("add cron job", log.String("cron_id", "cleanup_old_node_release_backups"))

	// 每天2点10分清理30天前的草稿快照和已删除文档残留的草稿快照（小批按主键删除）
	if _, err := cron.AddFunc("10 2 * * *", h.CleanupExpiredNodeDraftSnapshots); err != nil {
		h.logger.Error("failed to add cron job for cleaning up expired node draft snapshots", log.Error(err))
		return nil, err
	}
	h.logger.Info("add cron job", log.String("cron_id", "cleanup_expired_node_draft_snapshots"))

	// 每天3点20分分批删除90天前的对外分享访问记录
	if _, err := cron.AddFunc("20 3 * * *", h.CleanupShareLinkVisits); err != nil {
		h.logger.Error("failed to add cron job for cleaning up share link visits", log.Error(err))
		return nil, err
	}
	h.logger.Info("add cron job", log.String("cron_id", "cleanup_share_link_visits"))

	cron.Start()
	h.logger.Info("start cron jobs")
	return h, nil
}

func (h *CronHandler) RemoveOldStatData() {
	h.logger.Info("remove old stat data start")

	// 零点时同步数据至node_stats持久化
	if time.Now().Hour() == 0 {
		if err := h.statUseCase.MigrateYesterdayPVToNodeStats(context.Background()); err != nil {
			h.logger.Error("migrate yesterday PV data to node_stats failed", log.Error(err))
		} else {
			h.logger.Info("migrate yesterday PV data to node_stats successful")
		}
	}

	err := h.statRepo.RemoveOldData(context.Background())
	if err != nil {
		h.logger.Error("remove old stat data failed", log.Error(err))
	}
	h.logger.Info("remove old stat data successful")
}

func (h *CronHandler) AggregateHourlyStats() {
	h.logger.Info("aggregate hourly stats start")
	err := h.statUseCase.AggregateHourlyStats(context.Background())
	if err != nil {
		h.logger.Error("aggregate hourly stats failed", log.Error(err))
		return
	}
	h.logger.Info("aggregate hourly stats successful")
}

func (h *CronHandler) CleanupOldHourlyStats() {
	h.logger.Info("cleanup old hourly stats start")
	err := h.statUseCase.CleanupOldHourlyStats(context.Background())
	if err != nil {
		h.logger.Error("cleanup old hourly stats failed", log.Error(err))
		return
	}
	h.logger.Info("cleanup old hourly stats successful")
}

func (h *CronHandler) SyncRagNodeStatus() {
	h.logger.Info("sync rag node status")
	err := h.nodeUseCase.SyncRagNodeStatus(context.Background())
	if err != nil {
		h.logger.Error("sync rag node status failed", log.Error(err))
		return
	}
	h.logger.Info("sync rag node status successful")
}

func (h *CronHandler) RequeueUnsentVersions() {
	n, err := h.nodeUseCase.RequeueUnsentVersions(context.Background())
	if err != nil {
		h.logger.Error("requeue unsent versions failed", log.Int("sent", n), log.Error(err))
		return
	}
	if n > 0 {
		h.logger.Warn("released documents had not been sent to the retrieval index, sent now", log.Int("documents", n))
	}
}

func (h *CronHandler) CleanupOldNodeReleaseBackups() {
	h.logger.Info("cleanup old node release backups start")
	before := time.Now().AddDate(0, 0, -30)
	if err := h.nodeRepo.DeleteOldNodeReleaseBackups(context.Background(), before); err != nil {
		h.logger.Error("cleanup old node release backups failed", log.Error(err))
		return
	}
	h.logger.Info("cleanup old node release backups successful")
}

// Expired draft snapshots are deleted at most draftSnapshotCleanupBatches
// small statements per run, draftSnapshotCleanupPause apart, so the shared
// database never sees a burst; a backlog is worked off over the next days.
const (
	draftSnapshotCleanupBatches = 2000
	draftSnapshotCleanupPause   = 100 * time.Millisecond
	// pages of the orphan scan (500 snapshots each) per run
	draftSnapshotOrphanPages = 10000
)

func (h *CronHandler) CleanupExpiredNodeDraftSnapshots() {
	h.logger.Info("cleanup expired node draft snapshots start")
	before := time.Now().Add(-domain.NodeDraftSnapshotRetention)
	n, err := h.nodeRepo.DeleteExpiredNodeDraftSnapshots(context.Background(), before, draftSnapshotCleanupBatches, draftSnapshotCleanupPause)
	if err != nil {
		h.logger.Error("cleanup expired node draft snapshots failed", log.Int64("deleted", n), log.Error(err))
		return
	}
	h.logger.Info("cleanup expired node draft snapshots successful", log.Int64("deleted", n))

	// snapshots of deleted nodes left over when the cleanup after the delete
	// did not finish
	n, err = h.nodeRepo.DeleteOrphanNodeDraftSnapshots(context.Background(), draftSnapshotOrphanPages, draftSnapshotCleanupPause)
	if err != nil {
		h.logger.Error("cleanup orphan node draft snapshots failed", log.Int64("deleted", n), log.Error(err))
		return
	}
	h.logger.Info("cleanup orphan node draft snapshots successful", log.Int64("deleted", n))
}

// Share link visits are deleted shareLinkVisitBatch rows per statement,
// shareLinkVisitPause apart, at most shareLinkVisitBatches statements a run.
const (
	shareLinkVisitBatch   = 5000
	shareLinkVisitBatches = 1000
	shareLinkVisitPause   = 100 * time.Millisecond
)

// CleanupShareLinkVisits deletes the visits of share links older than
// domain.ShareLinkVisitRetention.
func (h *CronHandler) CleanupShareLinkVisits() {
	n, err := cleanupShareLinkVisits(context.Background(), h.shareLinks, time.Now().Add(-domain.ShareLinkVisitRetention), shareLinkVisitPause)
	if err != nil {
		h.logger.Error("cleanup share link visits failed", log.Int64("deleted", n), log.Error(err))
		return
	}
	h.logger.Info("cleanup share link visits successful", log.Int64("deleted", n))
}

// shareLinkVisitDeleter is pg.ShareLinkRepo as the cleanup needs it.
type shareLinkVisitDeleter interface {
	DeleteVisitsBefore(ctx context.Context, before time.Time, batch int) (int64, error)
}

// cleanupShareLinkVisits deletes in batches with a pause between them, so
// the visits being recorded meanwhile are not held up; at most
// shareLinkVisitBatches batches a night.
func cleanupShareLinkVisits(ctx context.Context, repo shareLinkVisitDeleter, before time.Time, pause time.Duration) (int64, error) {
	var total int64
	for i := 0; i < shareLinkVisitBatches; i++ {
		n, err := repo.DeleteVisitsBefore(ctx, before, shareLinkVisitBatch)
		total += n
		if err != nil || n < shareLinkVisitBatch {
			return total, err
		}
		time.Sleep(pause)
	}
	return total, nil
}
