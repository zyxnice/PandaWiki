package pg

import (
	"context"
	"fmt"
	"time"

	"github.com/chaitin/panda-wiki/domain"
	"github.com/chaitin/panda-wiki/log"
	"github.com/chaitin/panda-wiki/store/pg"
)

// MCPAuditRepo stores the MCP audit log (table mcp_audit_logs).
type MCPAuditRepo struct {
	db     *pg.DB
	logger *log.Logger
}

func NewMCPAuditRepo(db *pg.DB, logger *log.Logger) *MCPAuditRepo {
	return &MCPAuditRepo{db: db, logger: logger.WithModule("repo.pg.mcp_audit")}
}

// mcpAuditDeleteRows: rows per DELETE of the retention cleanup
const mcpAuditDeleteRows = 500

// InsertMCPAuditLog stores row and sets row.ID.
func (r *MCPAuditRepo) InsertMCPAuditLog(ctx context.Context, row *domain.MCPAuditLog) error {
	if row.CreatedAt.IsZero() {
		row.CreatedAt = time.Now()
	}
	return r.db.WithContext(ctx).Create(row).Error
}

// FinishMCPAuditLog sets the result of the pending row id (written before a
// write started). A row that is no longer pending is not changed; that is
// an error, since every pending row is finished exactly once.
func (r *MCPAuditRepo) FinishMCPAuditLog(ctx context.Context, id int64, f domain.MCPAuditFinish) error {
	updates := map[string]any{"result": f.Result, "reason": f.Reason, "new_version": f.NewVersion}
	if f.NodeID != "" {
		updates["node_id"] = f.NodeID
	}
	res := r.db.WithContext(ctx).Model(&domain.MCPAuditLog{}).
		Where("id = ?", id).
		Where("result = ?", domain.MCPAuditPending).
		Updates(updates)
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected != 1 {
		return fmt.Errorf("mcp audit log %d is not pending", id)
	}
	return nil
}

// DeleteExpiredMCPAuditLogs deletes the rows created before before, at most
// maxBatches DELETEs of mcpAuditDeleteRows rows by primary key, pausing
// pause between two, so the shared database never sees a long statement.
// It walks the created_at index, never the whole table, and returns how
// many rows were deleted; rows left over go the next day.
func (r *MCPAuditRepo) DeleteExpiredMCPAuditLogs(ctx context.Context, before time.Time, maxBatches int, pause time.Duration) (int64, error) {
	var deleted int64
	for batch := 0; maxBatches <= 0 || batch < maxBatches; batch++ {
		var ids []int64
		if err := r.db.WithContext(ctx).Model(&domain.MCPAuditLog{}).
			Where("created_at < ?", before).
			Order("created_at, id").
			Limit(mcpAuditDeleteRows).
			Pluck("id", &ids).Error; err != nil {
			return deleted, err
		}
		if len(ids) == 0 {
			return deleted, nil
		}
		res := r.db.WithContext(ctx).Where("id IN ?", ids).Delete(&domain.MCPAuditLog{})
		if res.Error != nil {
			return deleted, res.Error
		}
		deleted += res.RowsAffected
		if pause > 0 {
			select {
			case <-ctx.Done():
				return deleted, ctx.Err()
			case <-time.After(pause):
			}
		}
	}
	return deleted, nil
}
