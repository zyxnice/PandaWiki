package pg

import (
	"context"
	"errors"
	"time"

	"gorm.io/gorm"

	"github.com/chaitin/panda-wiki/domain"
	"github.com/chaitin/panda-wiki/utils"
)

// GetNodeStatsByNodeId returns the page views of a document of kbID:
// node_stats has the days up to yesterday (the consumer adds the day that
// ended at midnight), today's are counted from the single visits.
func (r *NodeRepository) GetNodeStatsByNodeId(ctx context.Context, kbID, nodeId string) (*domain.NodeStats, error) {
	var nodeStats *domain.NodeStats
	if err := r.db.WithContext(ctx).
		Model(&domain.NodeStats{}).
		Where("node_id = ?", nodeId).
		First(&nodeStats).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			nodeStats = &domain.NodeStats{
				ID:     0,
				NodeID: nodeId,
				PV:     0,
			}
		} else {
			return nil, err
		}
	}

	now := utils.Now()
	midnight := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	var todayStats int64
	if err := r.db.WithContext(ctx).Model(&domain.StatPage{}).
		Where("kb_id = ? AND node_id = ?", kbID, nodeId). // indexed
		Where("created_at >= ?", midnight).
		Count(&todayStats).Error; err != nil {
		return nil, err
	}
	nodeStats.PV += todayStats

	return nodeStats, nil
}
