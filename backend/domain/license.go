package domain

import (
	"context"
	"encoding/json"
	"math"
)

const ContextKeyEditionLimitation contextKey = "edition_limitation"

type BaseEditionLimitation struct {
	MaxKb                  int   `json:"max_kb"`                     // 知识库站点数量
	MaxNode                int   `json:"max_node"`                   // 单个知识库下文档数量
	MaxSSOUser             int   `json:"max_sso_users"`              // SSO认证用户数量
	MaxAdmin               int64 `json:"max_admin"`                  // 后台管理员数量
	AllowAdminPerm         bool  `json:"allow_admin_perm"`           // 支持管理员分权控制
	AllowCustomCopyright   bool  `json:"allow_custom_copyright"`     // 支持自定义版权信息
	AllowCommentAudit      bool  `json:"allow_comment_audit"`        // 支持评论审核
	AllowAdvancedBot       bool  `json:"allow_advanced_bot"`         // 支持高级机器人配置
	AllowWatermark         bool  `json:"allow_watermark"`            // 支持水印
	AllowCopyProtection    bool  `json:"allow_copy_protection"`      // 支持内容复制保护
	AllowOpenAIBotSettings bool  `json:"allow_open_ai_bot_settings"` // 支持问答机器人
	AllowMCPServer         bool  `json:"allow_mcp_server"`           // 支持创建MCP Server
	AllowNodeStats         bool  `json:"allow_node_stats"`           // 支持文档统计
	AllowCustomDisclaimer  bool  `json:"allow_custom_disclaimer"`    // 支持自定义 AI 问答的免责声明（不含版权信息）
}

// baseEditionLimitationDefault applies when no license limitation is injected
// into the context, i.e. always in this open-source build (the closed-source
// pro module that injects ContextKeyEditionLimitation is not part of it).
//
// This fork drops the community-edition quantity caps (upstream: 1 knowledge
// base, 300 documents per knowledge base, 1 admin, no visitor of an
// enterprise login): these features are fully implemented in the open-source
// code. MaxSSOUser only concerns GitHub login, the one enterprise login of
// this repository that counts its visitors (WeCom login does not).
//
// Allow* switches are turned on one by one, each once this repository
// implements the feature itself (license.edition stays the open-source
// edition). The admin console enables the matching entry from its own list,
// IMPLEMENTED_FEATURES in web/admin/src/constant/version.ts.
//
//   - AllowAdminPerm: the "document management" and "data operation"
//     permissions of knowledge base members (checked by the middleware and
//     handlers of this repository).
//   - AllowWatermark, AllowCopyProtection: the web app's watermark and copy
//     settings (stored in the app settings, applied by web/app). Only full
//     control may save them (PUT /api/v1/app), and only known values.
//   - AllowCommentAudit: comments wait for approval when the knowledge base
//     turns moderation on; readers only see approved ones.
//   - AllowNodeStats: the page views shown on a document in the web app, once
//     turned on in the app settings (counted by this repository).
//   - AllowOpenAIBotSettings: the question-answering API of a knowledge base
//     (POST /share/v1/chat/completions), off until switched on, with a
//     generated key (usecase/openai_bot.go).
//   - AllowCustomDisclaimer: the text under every AI answer of the web app
//     and of the answer page the WeCom bots link to.
//   - AllowAdvancedBot: the WeCom app bot (answers as a card or as text, its
//     own prompt, rating of answers, disclaimer) and the keywords and card
//     logo of the WeCom customer service bot.
//
// AllowCustomCopyright stays off on purpose: "本网站由 PandaWiki 提供技术支持"
// and the other notices of the upstream project are always shown, and the
// admin console has no setting for them.
var baseEditionLimitationDefault = BaseEditionLimitation{
	MaxKb:               math.MaxInt,
	MaxAdmin:            math.MaxInt64,
	MaxNode:             math.MaxInt,
	AllowAdminPerm:      true,
	AllowCommentAudit:   true,
	AllowWatermark:      true,
	AllowCopyProtection: true,
	AllowNodeStats:      true,

	AllowOpenAIBotSettings: true,
	MaxSSOUser:             math.MaxInt,
	AllowCustomDisclaimer:  true,
	AllowAdvancedBot:       true,
}

func GetBaseEditionLimitation(c context.Context) BaseEditionLimitation {

	edition, ok := c.Value(ContextKeyEditionLimitation).([]byte)
	if !ok {
		return baseEditionLimitationDefault
	}

	var editionLimitation BaseEditionLimitation
	if err := json.Unmarshal(edition, &editionLimitation); err != nil {
		return baseEditionLimitationDefault
	}

	return editionLimitation
}
