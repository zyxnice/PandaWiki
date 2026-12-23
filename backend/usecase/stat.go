package usecase

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/jinzhu/copier"
	"github.com/samber/lo"

	v1 "github.com/chaitin/panda-wiki/api/stat/v1"
	"github.com/chaitin/panda-wiki/consts"
	"github.com/chaitin/panda-wiki/domain"
	"github.com/chaitin/panda-wiki/log"
	"github.com/chaitin/panda-wiki/repo/cache"
	"github.com/chaitin/panda-wiki/repo/ipdb"
	"github.com/chaitin/panda-wiki/repo/pg"
	"github.com/chaitin/panda-wiki/utils"
)

type StatUseCase struct {
	repo             *pg.StatRepository
	nodeRepo         *pg.NodeRepository
	conversationRepo *pg.ConversationRepository
	kbRepo           *pg.KnowledgeBaseRepository
	appRepo          *pg.AppRepository
	ipRepo           *ipdb.IPAddressRepo
	logger           *log.Logger
	geoCacheRepo     *cache.GeoRepo
	authRepo         *pg.AuthRepo
	scans            *statScans
}

func NewStatUseCase(repo *pg.StatRepository, nodeRepo *pg.NodeRepository, conversationRepo *pg.ConversationRepository, appRepo *pg.AppRepository, ipRepo *ipdb.IPAddressRepo, geoCacheRepo *cache.GeoRepo, authRepo *pg.AuthRepo, kbRepo *pg.KnowledgeBaseRepository, logger *log.Logger) *StatUseCase {
	return &StatUseCase{
		repo:             repo,
		nodeRepo:         nodeRepo,
		conversationRepo: conversationRepo,
		appRepo:          appRepo,
		ipRepo:           ipRepo,
		geoCacheRepo:     geoCacheRepo,
		authRepo:         authRepo,
		kbRepo:           kbRepo,
		logger:           logger.WithModule("usecase.stats"),
		scans:            newStatScans(),
	}
}

func (u *StatUseCase) RecordPage(ctx context.Context, stat *domain.StatPage) error {
	if err := u.repo.CreateStatPage(ctx, stat); err != nil {
		return err
	}
	remoteIP := stat.IP
	ipAddress, err := u.ipRepo.GetIPAddress(ctx, remoteIP)
	if err != nil {
		u.logger.Warn("get ip address failed", log.Error(err), log.String("ip", remoteIP), log.Int64("stat_id", stat.ID))
	} else {
		location := fmt.Sprintf("%s|%s|%s", ipAddress.Country, ipAddress.Province, ipAddress.City)
		if err := u.geoCacheRepo.SetGeo(ctx, stat.KBID, location); err != nil {
			u.logger.Warn("set geo cache failed", log.Error(err), log.Int64("stat_id", stat.ID), log.String("ip", remoteIP))
		}
	}
	return nil
}

func (u *StatUseCase) ValidateStatDay(statDay consts.StatDay) error {
	switch statDay {
	case consts.StatDay1, consts.StatDay7, consts.StatDay30, consts.StatDay90:
		return nil
	default:
		u.logger.Error("stat day is invalid")
		return domain.ErrPermissionDenied
	}
}

// What the statistics call a document without a title to show. The id of a
// visit is the one in the address the visitor opened, so one that is not
// among the documents of the knowledge base was deleted, or never was one (a
// mistyped or foreign link). Which of the two is not known: nothing is kept
// for good of a deleted document. Its former title is not shown.
const (
	statDocGone     = "已删除或不存在的文档"
	statDocUntitled = "（无标题）"
)

// statDocName: names are the titles of the existing documents by id
// (GetNodeNameByNodeIDs).
func statDocName(names map[string]string, id string) string {
	name, ok := names[id]
	switch {
	case !ok:
		return statDocGone
	case strings.TrimSpace(name) == "":
		return statDocUntitled
	}
	return name
}

func (u *StatUseCase) GetHotPages(ctx context.Context, kbID string, day consts.StatDay) ([]*domain.HotPage, error) {
	counts, err := u.periodCounts(ctx, kbID, day,
		func(r *domain.StatRecent) map[string]int64 { return r.Pages },
		func(h *domain.StatHours) map[string]int64 { return h.Pages })
	if err != nil {
		return nil, err
	}
	nodeIDs := lo.Map(counts, func(c domain.BrowserCount, _ int) string { return c.Name })
	docNames, err := u.nodeRepo.GetNodeNameByNodeIDs(ctx, kbID, nodeIDs)
	if err != nil {
		return nil, err
	}
	return lo.Map(counts, func(c domain.BrowserCount, _ int) *domain.HotPage {
		return &domain.HotPage{NodeID: c.Name, NodeName: statDocName(docNames, c.Name), Count: c.Count}
	}), nil
}

func (u *StatUseCase) GetHotRefererHosts(ctx context.Context, kbID string, day consts.StatDay) ([]*domain.HotRefererHost, error) {
	counts, err := u.periodCounts(ctx, kbID, day,
		func(r *domain.StatRecent) map[string]int64 { return r.RefererHosts },
		func(h *domain.StatHours) map[string]int64 { return h.RefererHosts })
	if err != nil {
		return nil, err
	}
	return lo.Map(counts, func(c domain.BrowserCount, _ int) *domain.HotRefererHost {
		return &domain.HotRefererHost{RefererHost: c.Name, Count: c.Count}
	}), nil
}

func (u *StatUseCase) GetHotBrowsers(ctx context.Context, kbID string, day consts.StatDay) (*domain.HotBrowser, error) {
	browsers, err := u.periodCounts(ctx, kbID, day,
		func(r *domain.StatRecent) map[string]int64 { return r.Browsers },
		func(h *domain.StatHours) map[string]int64 { return h.Browsers })
	if err != nil {
		return nil, err
	}
	systems, err := u.periodCounts(ctx, kbID, day,
		func(r *domain.StatRecent) map[string]int64 { return r.OS },
		func(h *domain.StatHours) map[string]int64 { return h.OS })
	if err != nil {
		return nil, err
	}
	return &domain.HotBrowser{OS: systems, Browser: browsers}, nil
}

func (u *StatUseCase) GetStatCount(ctx context.Context, kbID string, day consts.StatDay) (*v1.StatCountResp, error) {
	recent, err := u.recentVisits(ctx, kbID)
	if err != nil {
		return nil, err
	}
	conversationCount, err := u.conversationRepo.GetConversationCount(ctx, kbID)
	if err != nil {
		return nil, err
	}
	count := &v1.StatCountResp{
		IPCount:           recent.IPCount,
		SessionCount:      recent.SessionCount,
		PageVisitCount:    recent.PageVisitCount,
		ConversationCount: conversationCount,
		Truncated:         recent.Truncated,
	}

	if day > consts.StatDay1 {
		hours, err := u.statHours(ctx, kbID, day)
		if err != nil {
			return nil, err
		}
		count.IPCount += hours.IPCount
		count.ConversationCount += hours.ConversationCount
		count.SessionCount += hours.SessionCount
		count.PageVisitCount += hours.PageVisitCount
	}

	return count, nil
}

func (u *StatUseCase) GetInstantCount(ctx context.Context, kbID string) ([]*domain.InstantCountResp, error) {
	instantCount, err := u.repo.GetInstantCount(ctx, kbID)
	if err != nil {
		return nil, err
	}
	return instantCount, nil
}

func (u *StatUseCase) GetInstantPages(ctx context.Context, kbID string) ([]*domain.InstantPageResp, error) {
	pages, err := u.repo.GetInstantPages(ctx, kbID)
	if err != nil {
		return nil, err
	}
	ips := lo.Map(pages, func(page *domain.InstantPageResp, _ int) string {
		return page.IP
	})
	ipAddresses, err := u.ipRepo.GetIPAddresses(ctx, ips)
	if err != nil {
		return nil, err
	}
	authIDs := make([]uint, 0, 10)
	for _, page := range pages {
		ipAddress, ok := ipAddresses[page.IP]
		if !ok {
			ipAddress = &domain.IPAddress{
				IP:       page.IP,
				Country:  "未知",
				Province: "未知",
				City:     "未知",
			}
		}
		page.IPAddress = *ipAddress
		if page.UserID != 0 {
			authIDs = append(authIDs, page.UserID)
		}
	}
	authMap, err := u.authRepo.GetAuthUserinfoByIDs(ctx, authIDs)
	if err != nil {
		u.logger.Error("get user info failed", log.Error(err))
	}
	nodeIDs := lo.Uniq(lo.Map(pages, func(page *domain.InstantPageResp, _ int) string {
		return page.NodeID
	}))
	docNames, err := u.nodeRepo.GetNodeNameByNodeIDs(ctx, kbID, nodeIDs)
	if err != nil {
		return nil, err
	}
	for _, page := range pages {
		switch page.Scene {
		case domain.StatPageSceneNodeDetail:
			if page.NodeID != "" { // /node without a document
				page.NodeName = statDocName(docNames, page.NodeID)
			}
		case domain.StatPageSceneWelcome:
			page.NodeName = "欢迎页"
		case domain.StatPageSceneChat:
			page.NodeName = "问答页"
		case domain.StatPageSceneLogin:
			page.NodeName = "登录页"
		default:
			page.NodeName = "未知"
		}
		if _, ok := authMap[page.UserID]; ok {
			page.Info = &domain.AuthUserInfo{
				Username:  authMap[page.UserID].AuthUserInfo.Username,
				Email:     authMap[page.UserID].AuthUserInfo.Email,
				AvatarUrl: authMap[page.UserID].AuthUserInfo.AvatarUrl,
			}
		}
	}
	return pages, nil
}

func (u *StatUseCase) GetGeoCount(ctx context.Context, kbID string, day consts.StatDay) (map[string]int64, error) {
	geoCount, err := u.geoCacheRepo.GetLast24HourGeo(ctx, kbID)
	if err != nil {
		return nil, err
	}

	if day > consts.StatDay1 {
		hours, err := u.statHours(ctx, kbID, day)
		if err != nil {
			return nil, err
		}
		for k, v := range hours.Geo {
			geoCount[k] += v
		}
	}
	return geoCount, nil

}

func (u *StatUseCase) GetConversationDistribution(ctx context.Context, kbID string, day consts.StatDay) ([]v1.StatConversationDistributionResp, error) {
	appMap, err := u.appRepo.GetAppList(ctx, kbID)
	if err != nil {
		return nil, err
	}

	distributions, err := u.conversationRepo.GetConversationDistribution(ctx, kbID)
	if err != nil {
		return nil, err
	}

	mergedDistributions := make(map[domain.AppType]*domain.ConversationDistribution)
	for _, dist := range distributions {
		if app, ok := appMap[dist.AppID]; ok {
			mergedDistributions[app.Type] = &domain.ConversationDistribution{
				AppType: app.Type,
				Count:   dist.Count,
			}
		}
	}

	if day > consts.StatDay1 {
		hours, err := u.statHours(ctx, kbID, day)
		if err != nil {
			return nil, err
		}

		for k, v := range hours.Conversations {
			n, err := strconv.Atoi(k)
			if err != nil {
				continue
			}
			appType := domain.AppType(n)
			if existDist, ok := mergedDistributions[appType]; ok {
				existDist.Count += v
			} else {
				mergedDistributions[appType] = &domain.ConversationDistribution{
					AppType: appType,
					Count:   v,
				}
			}
		}
	}

	// 转换回slice
	distributions = make([]domain.ConversationDistribution, 0, len(mergedDistributions))
	for _, dist := range mergedDistributions {
		distributions = append(distributions, *dist)
	}

	var resp []v1.StatConversationDistributionResp
	if err := copier.Copy(&resp, distributions); err != nil {
		return nil, fmt.Errorf("copy distributions to resp failed: %w", err)
	}

	return resp, nil
}

// AggregateHourlyStats 聚合上一小时的统计数据到stat_page_hours表
func (u *StatUseCase) AggregateHourlyStats(ctx context.Context) error {
	kbIds, err := u.kbRepo.GetKnowledgeBaseIds(ctx)
	if err != nil {
		return err
	}

	// 获取上一小时的时间点
	lastHour := utils.GetTimeHourOffset(-1)

	for _, kbId := range kbIds {
		exists, err := u.repo.CheckStatPageHourExists(ctx, kbId, lastHour)
		if err != nil {
			return err
		}

		if exists {
			continue
		}

		statPageHour, err := u.repo.GetStatPageOneHour(ctx, kbId)
		if err != nil {
			return err
		}

		conversationCount, err := u.repo.GetConversationCountOneHour(ctx, kbId)
		if err != nil {
			return err
		}

		geoCount, err := u.repo.GetGeCountOneHour(ctx, kbId)
		if err != nil {
			return err
		}

		distributions, err := u.repo.GetConversationDistributionOneHour(ctx, kbId)
		if err != nil {
			return err
		}

		hotRefererHosts, err := u.repo.GetHotRefererHostOneHour(ctx, kbId)
		if err != nil {
			return err
		}

		hotPages, err := u.repo.GetHotPagesOneHour(ctx, kbId)
		if err != nil {
			return err
		}

		hotBrowsers, err := u.repo.GetHotBrowsersOneHour(ctx, kbId)
		if err != nil {
			return err
		}

		hotOS, err := u.repo.GetHotOSOneHour(ctx, kbId)
		if err != nil {
			return err
		}

		statPageHour.KbID = kbId
		statPageHour.Hour = lastHour
		statPageHour.ConversationCount = conversationCount

		statPageHour.GeoCount = geoCount
		statPageHour.ConversationDistribution = distributions
		statPageHour.HotRefererHost = hotRefererHosts
		statPageHour.HotPage = hotPages
		statPageHour.HotBrowser = hotBrowsers
		statPageHour.HotOS = hotOS

		if err := u.repo.CreateStatPageHour(ctx, statPageHour); err != nil {
			return err
		}
	}

	return nil
}

// CleanupOldHourlyStats 清理90天前的小时统计数据
func (u *StatUseCase) CleanupOldHourlyStats(ctx context.Context) error {
	return u.repo.CleanupOldHourlyStats(ctx)
}

// MigrateYesterdayPVToNodeStats 将昨天的PV数据从stat_page迁移到node_stats
func (u *StatUseCase) MigrateYesterdayPVToNodeStats(ctx context.Context) error {
	// 获取昨天的PV数据，按node_id分组
	pvMap, err := u.repo.GetYesterdayPVByNode(ctx)
	if err != nil {
		u.logger.Error("failed to get yesterday PV data", log.Error(err))
		return err
	}

	// 遍历并插入/更新到node_stats表
	for nodeID, pvCount := range pvMap {
		if err := u.repo.UpsertNodeStats(ctx, nodeID, pvCount); err != nil {
			u.logger.Error("failed to upsert node stats",
				log.Error(err),
				log.String("node_id", nodeID),
				log.Int64("pv_count", pvCount))
			return err
		}
	}

	u.logger.Info("successfully migrated yesterday PV data to node_stats",
		log.Int("node_count", len(pvMap)))
	return nil
}
