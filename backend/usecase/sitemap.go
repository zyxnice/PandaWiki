package usecase

import (
	"context"
	"encoding/xml"
	"fmt"
	"strings"
	"time"

	"github.com/chaitin/panda-wiki/domain"
	"github.com/chaitin/panda-wiki/log"
	"github.com/chaitin/panda-wiki/repo/pg"
)

type SitemapUsecase struct {
	nodeUsecase *pg.NodeRepository
	appUsecase  *pg.KnowledgeBaseRepository
	access      *ShareAccessUsecase
	logger      *log.Logger
}

func NewSitemapUsecase(nodeUsecase *pg.NodeRepository, appUsecase *pg.KnowledgeBaseRepository, access *ShareAccessUsecase, logger *log.Logger) *SitemapUsecase {
	return &SitemapUsecase{nodeUsecase: nodeUsecase, appUsecase: appUsecase, access: access, logger: logger.WithModule("usecase.sitemap")}
}

// GetSitemap lists the documents an anonymous crawler may find and open:
// none for a knowledge base that requires login (or is closed), otherwise
// the documents that are visible and visitable for everyone.
func (u *SitemapUsecase) GetSitemap(ctx context.Context, kbID string) (string, error) {
	kb, err := u.appUsecase.GetKnowledgeBaseByID(ctx, kbID)
	if err != nil {
		return "", fmt.Errorf("failed to get knowledge base: %w", err)
	}

	var nodes []*domain.ShareNodeListItemResp
	as := kb.AccessSettings
	if !as.IsForbidden && !as.EnterpriseAuth.Enabled && !as.SimpleAuth.Enabled {
		nodes, err = u.nodeUsecase.GetNodeReleaseListByKBID(ctx, kbID)
		if err != nil {
			return "", fmt.Errorf("failed to get node release list: %w", err)
		}
	}
	e, err := u.access.Evaluator(ctx, kbID, domain.ShareVisitor{})
	if err != nil {
		return "", err
	}

	sb := strings.Builder{}
	sb.WriteString(`<?xml version="1.0" encoding="UTF-8"?>`)
	sb.WriteString(`<urlset xmlns="http://www.sitemaps.org/schemas/sitemap/0.9">`)

	// add welcome
	writeSitemapURL(&sb, kb.AccessSettings.BaseURL+"/welcome", time.Now())

	// add nodes
	for _, node := range nodes {
		access := e.Access(node.ID, node.Permissions)
		if node.Type == domain.NodeTypeDocument && access.Visible && access.Visitable {
			writeSitemapURL(&sb, node.GetURL(kb.AccessSettings.BaseURL), node.UpdatedAt)
		}
	}

	sb.WriteString(`</urlset>`)

	return sb.String(), nil
}

func writeSitemapURL(sb *strings.Builder, location string, updatedAt time.Time) {
	escapedLocation := escapeSitemapLocation(location)
	fmt.Fprintf(sb, `<url><loc>%s</loc><lastmod>%s</lastmod></url>`, escapedLocation, updatedAt.Format(time.DateOnly))
}

func escapeSitemapLocation(location string) string {
	var escaped strings.Builder
	_ = xml.EscapeText(&escaped, []byte(location))
	return escaped.String()
}
