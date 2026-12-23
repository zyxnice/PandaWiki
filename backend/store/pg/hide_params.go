package pg

import (
	"context"

	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// paramHider logs statements without their parameters.
type paramHider struct{ logger.Interface }

// ParamsFilter implements gorm.ParamsFilter.
func (paramHider) ParamsFilter(_ context.Context, sql string, _ ...any) (string, []any) {
	return sql, nil
}

// HideParams returns tx logging slow and failed statements without their
// parameters, for statements that carry a secret (an unhashed API token,
// the settings of a bot). gorm's Scan ignores it: use Find.
func HideParams(tx *gorm.DB) *gorm.DB {
	return tx.Session(&gorm.Session{Logger: paramHider{tx.Logger}})
}
