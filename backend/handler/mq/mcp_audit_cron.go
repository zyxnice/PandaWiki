package mq

import (
	"context"
	"time"

	"github.com/robfig/cron/v3"

	"github.com/chaitin/panda-wiki/domain"
	"github.com/chaitin/panda-wiki/log"
	"github.com/chaitin/panda-wiki/repo/pg"
)

// MCP audit rows older than domain.MCPAuditRetention are deleted daily, at
// most mcpAuditCleanupBatches DELETEs of 500 rows by primary key per run,
// mcpAuditCleanupPause apart; a backlog is worked off over the next days.
const (
	mcpAuditCleanupBatches = 2000
	mcpAuditCleanupPause   = 100 * time.Millisecond
)

// MCPAuditCronHandler runs the retention of the MCP audit log.
type MCPAuditCronHandler struct {
	logger *log.Logger
	repo   *pg.MCPAuditRepo
}

func NewMCPAuditCronHandler(logger *log.Logger, repo *pg.MCPAuditRepo) (*MCPAuditCronHandler, error) {
	h := &MCPAuditCronHandler{logger: logger.WithModule("handler.mq.mcp_audit_cron"), repo: repo}
	c := cron.New()
	// 每天 2 点 20 分清理 180 天前的 MCP 审计记录（小批按主键删除）
	if _, err := c.AddFunc("20 2 * * *", h.CleanupExpiredMCPAuditLogs); err != nil {
		h.logger.Error("failed to add cron job for cleaning up mcp audit logs", log.Error(err))
		return nil, err
	}
	h.logger.Info("add cron job", log.String("cron_id", "cleanup_expired_mcp_audit_logs"))
	c.Start()
	return h, nil
}

func (h *MCPAuditCronHandler) CleanupExpiredMCPAuditLogs() {
	before := time.Now().Add(-domain.MCPAuditRetention)
	n, err := h.repo.DeleteExpiredMCPAuditLogs(context.Background(), before, mcpAuditCleanupBatches, mcpAuditCleanupPause)
	if err != nil {
		h.logger.Error("cleanup expired mcp audit logs failed", log.Int64("deleted", n), log.Error(err))
		return
	}
	h.logger.Info("cleanup expired mcp audit logs successful", log.Int64("deleted", n))
}
