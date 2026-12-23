package v1

import (
	"github.com/chaitin/panda-wiki/consts"
	"github.com/chaitin/panda-wiki/domain"
)

type StatInstantCountReq struct {
	KbID string `json:"kb_id" query:"kb_id" validate:"required"`
}

type StatInstantPagesReq struct {
	KbID string `json:"kb_id" query:"kb_id" validate:"required"`
}

type StatHotPagesReq struct {
	KbID string         `json:"kb_id" query:"kb_id" validate:"required"`
	Day  consts.StatDay `json:"day" query:"day" validate:"omitempty,oneof=1 7 30 90"`
}

type StatCountReq struct {
	Day  consts.StatDay `json:"day" query:"day" validate:"omitempty,oneof=1 7 30 90"`
	KbID string         `json:"kb_id" query:"kb_id" validate:"required"`
}

// StatCountResp: the last 24 hours are counted from single visits, earlier
// ones added up from hourly counts, where an address or a session seen in
// several hours counts several times.
type StatCountResp struct {
	IPCount           int64 `json:"ip_count"`
	SessionCount      int64 `json:"session_count"`
	PageVisitCount    int64 `json:"page_visit_count"`
	ConversationCount int64 `json:"conversation_count"`
	Truncated         bool  `json:"truncated"` // true：近 24 小时的访问记录太多，只统计了其中最新的一部分
}

type StatTrendReq struct {
	KbID     string         `json:"kb_id" query:"kb_id" validate:"required"`
	Day      consts.StatDay `json:"day" query:"day" validate:"required,oneof=7 30 90"`       // 天数，含今天
	TzOffset int            `json:"tz_offset" query:"tz_offset" validate:"min=-720,max=840"` // 划分日期的时区比 UTC 早多少分钟，东八区是 480；默认 0
}

// StatTrendDay are the figures of one calendar day, null when nothing was
// recorded that day.
type StatTrendDay struct {
	Date              string `json:"date"`               // 日期，2006-01-02
	Hours             int    `json:"hours"`              // 有数据的小时数
	ExpectedHours     int    `json:"expected_hours"`     // 应有的小时数：以前的日期是 24，今天是已经过完的小时数
	PageVisitCount    *int64 `json:"page_visit_count"`   // 访问次数，没有数据时为 null
	SessionCount      *int64 `json:"session_count"`      // 访问用户数，按小时去重后相加，没有数据时为 null
	IPCount           *int64 `json:"ip_count"`           // 独立 IP 数，按小时去重后相加，没有数据时为 null
	ConversationCount *int64 `json:"conversation_count"` // 问答次数，没有数据时为 null
}

type StatRefererHostsReq struct {
	KbID string         `json:"kb_id" query:"kb_id" validate:"required"`
	Day  consts.StatDay `json:"day" query:"day" validate:"omitempty,oneof=1 7 30 90"`
}

type StatBrowsersReq struct {
	KbID string         `json:"kb_id" query:"kb_id" validate:"required"`
	Day  consts.StatDay `json:"day" query:"day" validate:"omitempty,oneof=1 7 30 90"`
}

type StatGeoCountReq struct {
	KbID string         `json:"kb_id" query:"kb_id" validate:"required"`
	Day  consts.StatDay `json:"day" query:"day" validate:"omitempty,oneof=1 7 30 90"`
}

type StatConversationDistributionReq struct {
	KbID string         `json:"kb_id" query:"kb_id" validate:"required"`
	Day  consts.StatDay `json:"day" query:"day" validate:"omitempty,oneof=1 7 30 90"`
}

type StatConversationDistributionResp struct {
	AppType domain.AppType `json:"app_type"`
	Count   int64          `json:"count"`
}
