package pg

import (
	"context"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/chaitin/panda-wiki/domain"
	"github.com/chaitin/panda-wiki/store/cache"
	"github.com/chaitin/panda-wiki/store/pg"
	"github.com/chaitin/panda-wiki/utils"
)

type StatRepository struct {
	db    *pg.DB
	cache *cache.Cache
}

func NewStatRepository(db *pg.DB, cahe *cache.Cache) *StatRepository {
	return &StatRepository{
		db:    db,
		cache: cahe,
	}
}

func (r *StatRepository) CreateStatPage(ctx context.Context, stat *domain.StatPage) error {
	return r.db.WithContext(ctx).Model(&domain.StatPage{}).Create(stat).Error
}

func (r *StatRepository) GetHotScene(ctx context.Context, kbID string) (map[domain.StatPageScene]int64, error) {
	var scenes map[domain.StatPageScene]int64
	if err := r.db.WithContext(ctx).Model(&domain.StatPage{}).
		Where("kb_id = ?", kbID).
		Group("scene").
		Select("scene, COUNT(*) as count").
		Order("count DESC").
		Limit(10).
		Find(&scenes).Error; err != nil {
		return nil, err
	}
	return scenes, nil
}

func (r *StatRepository) GetInstantCount(ctx context.Context, kbID string) ([]*domain.InstantCountResp, error) {
	var instantCount []*domain.InstantCountResp
	minute := "date_trunc('minute', created_at)"
	if r.db.IsMySQL() {
		minute = "CAST(DATE_FORMAT(created_at, '%Y-%m-%d %H:%i:00') AS DATETIME)"
	}
	if err := r.db.WithContext(ctx).Model(&domain.StatPage{}).
		Where("kb_id = ? AND created_at >= ?", kbID, utils.Now().Add(-time.Hour)).
		Select(minute + " as time, COUNT(*) as count").
		Group("time").
		Order("time ASC").
		Find(&instantCount).Error; err != nil {
		return nil, err
	}
	return instantCount, nil
}

func (r *StatRepository) GetInstantPages(ctx context.Context, kbID string) ([]*domain.InstantPageResp, error) {
	var instantPages []*domain.InstantPageResp
	if err := r.db.WithContext(ctx).Model(&domain.StatPage{}).
		Where("kb_id = ?", kbID).
		Select("node_id, ip, scene, created_at,user_id").
		Order("created_at DESC").
		Limit(10).
		Find(&instantPages).Error; err != nil {
		return nil, err
	}
	return instantPages, nil
}

func (r *StatRepository) RemoveOldData(ctx context.Context) error {
	if err := r.db.WithContext(ctx).Model(&domain.StatPage{}).
		Where("created_at < ?", utils.GetTimeHourOffset(-24)).
		Delete(&domain.StatPage{}).Error; err != nil {
		return err
	}
	return nil
}

// GetYesterdayPVByNode 获取昨天的PV数据，按node_id分组。node_id 和 kb_id 都来自访客上报，
// 只计入文档所属知识库的访问，与 GetNodeStatsByNodeId 当天的口径一致
func (r *StatRepository) GetYesterdayPVByNode(ctx context.Context) (map[string]int64, error) {
	type PVResult struct {
		NodeID string
		Count  int64
	}

	var results []PVResult
	if err := r.db.WithContext(ctx).Model(&domain.StatPage{}).
		Joins("JOIN nodes ON nodes.id = stat_pages.node_id AND nodes.kb_id = stat_pages.kb_id").
		Where("stat_pages.created_at < ?", utils.GetTimeHourOffset(0)).
		Where("stat_pages.created_at >= ?", utils.GetTimeHourOffset(-24)).
		Group("stat_pages.node_id").
		Select("stat_pages.node_id, COUNT(*) as count").
		Find(&results).Error; err != nil {
		return nil, err
	}

	pvMap := make(map[string]int64)
	for _, result := range results {
		pvMap[result.NodeID] = result.Count
	}
	return pvMap, nil
}

// UpsertNodeStats 插入或更新node_stats表
func (r *StatRepository) UpsertNodeStats(ctx context.Context, nodeID string, pvCount int64) error {
	nodeStats := &domain.NodeStats{
		NodeID: nodeID,
		PV:     pvCount,
	}

	// 使用GORM的Clauses进行upsert操作
	return r.db.WithContext(ctx).
		Clauses(clause.OnConflict{
			Columns: []clause.Column{{Name: "node_id"}},
			DoUpdates: clause.Assignments(map[string]interface{}{
				"pv": gorm.Expr("node_stats.pv + ?", pvCount),
			}),
		}).
		Create(nodeStats).Error
}
