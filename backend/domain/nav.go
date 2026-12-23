package domain

import (
	"slices"
	"time"
)

type Nav struct {
	ID        string    `json:"id" gorm:"primaryKey;type:text"`
	Name      string    `json:"name" gorm:"column:name;type:text;not null"`
	KbID      string    `json:"kb_id" gorm:"column:kb_id;type:text;not null"`
	Position  float64   `json:"position"`
	CreatedAt time.Time `gorm:"column:created_at;type:timestamptz;not null;default:now()"`
	UpdatedAt time.Time `gorm:"column:updated_at;type:timestamptz;not null;default:now()"`
}

func (Nav) TableName() string {
	return "navs"
}

// table: nav_releases
type NavRelease struct {
	ID        string    `json:"id" gorm:"primaryKey;type:text"`
	NavID     string    `json:"nav_id" gorm:"column:nav_id;type:text;not null"`
	ReleaseID string    `json:"release_id" gorm:"column:release_id;type:text;not null;index"`
	KbID      string    `json:"kb_id" gorm:"column:kb_id;type:text;not null;index"`
	Name      string    `json:"name" gorm:"column:name;type:text;not null"`
	Position  float64   `json:"position"`
	CreatedAt time.Time `gorm:"column:created_at;type:timestamptz;not null;default:now()"`
}

func (NavRelease) TableName() string {
	return "nav_releases"
}

// NavReleasePlan is what a new release of a knowledge base says about its
// navs.
type NavReleasePlan struct {
	// Navs: the navs in the release, with the name and position they have
	// there (NavID, Name and Position only)
	Navs []*NavRelease
	// Held: ids of the navs that stay out of it, i.e. unreleased
	Held map[string]bool
}

// PlanNavRelease decides which of navs (all current ones) the next release
// contains. ticked lists the navs to publish as they are now; nil means all
// of them. One that is not ticked keeps the name and position it has in the
// previous release (prev, its nav_releases), or stays out of the new one
// when it is not in the previous one either.
func PlanNavRelease(navs []*Nav, prev []*NavRelease, ticked []string) NavReleasePlan {
	plan := NavReleasePlan{Navs: make([]*NavRelease, 0, len(navs)), Held: map[string]bool{}}
	for _, nav := range navs {
		if ticked == nil || slices.Contains(ticked, nav.ID) {
			plan.Navs = append(plan.Navs, &NavRelease{NavID: nav.ID, Name: nav.Name, Position: nav.Position})
			continue
		}
		if i := slices.IndexFunc(prev, func(p *NavRelease) bool { return p.NavID == nav.ID }); i >= 0 {
			plan.Navs = append(plan.Navs, &NavRelease{NavID: nav.ID, Name: prev[i].Name, Position: prev[i].Position})
			continue
		}
		plan.Held[nav.ID] = true
	}
	return plan
}

// ReleaseNavError refuses a release because of the navs ticked for it. Msg
// is for the user.
type ReleaseNavError struct {
	Msg string
}

func (e *ReleaseNavError) Error() string { return e.Msg }
