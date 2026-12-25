package usecase

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	shareV1 "github.com/chaitin/panda-wiki/api/share/v1"
	"github.com/chaitin/panda-wiki/domain"
	"github.com/chaitin/panda-wiki/log"
	"github.com/chaitin/panda-wiki/pkg/ratelimit"
	"github.com/chaitin/panda-wiki/repo/pg"
	"github.com/chaitin/panda-wiki/store/cache"
	"github.com/chaitin/panda-wiki/store/rag"
	"github.com/chaitin/panda-wiki/utils"
)

const (
	mcpReaderSearchDefault = 5
	mcpReaderSnippetChars  = 300
	mcpReaderListPage      = 50
	// characters of a document per call: Claude Code warns about results over
	// 10,000 tokens and refuses those over 25,000
	mcpReaderReadDefault, mcpReaderReadMax = 20000, 40000
)

// errMCPReaderNotFound is the answer for documents that do not exist and for
// those the reader may not know of.
var errMCPReaderNotFound = &MCPToolError{Reason: domain.MCPAuditReasonNotFound, Msg: "文档不存在，或你没有权限查看"}

const mcpReaderNotForAI = "管理员没有把这篇文档开放给 AI 使用，请在网页上查看"

// MCPReaderDocUsecase is what the tools of the readers' MCP service return:
// the published documents of one knowledge base as its site shows them to the
// same reader (same access rules, read on every call), except that documents
// that may not be used for AI answers (not answerable) show their title only.
// Every call is audited, without what was searched for.
type MCPReaderDocUsecase struct {
	nodes   *NodeUsecase
	chat    *ChatUsecase
	repo    *pg.NodeRepository
	audit   *MCPDocUsecase
	limiter *ratelimit.MCPLimiter
	md      mcpReaderMarkdown
}

func NewMCPReaderDocUsecase(nodes *NodeUsecase, chat *ChatUsecase, repo *pg.NodeRepository, audit *MCPDocUsecase, c *cache.Cache, logger *log.Logger) *MCPReaderDocUsecase {
	return &MCPReaderDocUsecase{nodes: nodes, chat: chat, repo: repo, audit: audit,
		limiter: ratelimit.NewMCPLimiter(c, ratelimit.DefaultMCPLimits, logger), md: newMCPReaderMarkdown()}
}

// ---- catalog ----

type mcpReaderEntry struct {
	id, title, kind string // kind: section, folder or doc
	access          domain.NodeAccess
	parent          *mcpReaderEntry
	children        []*mcpReaderEntry
}

// catalog returns what the site lists for the reader, by id, below a root (id
// ""): sections, folders, documents in the order of the site. Like there,
// folders and sections with no document the reader can see are left out.
func (u *MCPReaderDocUsecase) catalog(ctx context.Context, c *domain.MCPReaderCaller, e *NodeAccessEvaluator) (map[string]*mcpReaderEntry, error) {
	navs, err := u.nodes.shareNodeList(ctx, c.KBID, e)
	if err != nil {
		return nil, err
	}
	slices.SortStableFunc(navs, func(a, b *shareV1.NodeListGroupNavResp) int {
		return comparePosition(a.Position, b.Position, a.NavID, b.NavID)
	})
	root := &mcpReaderEntry{}
	kept := map[string]*mcpReaderEntry{"": root}
	for _, nav := range navs {
		slices.SortFunc(nav.List, func(a, b domain.ShareNodeListItemResp) int {
			return comparePosition(a.Position, b.Position, a.ID, b.ID)
		})
		section := &mcpReaderEntry{id: nav.NavID, title: nav.NavName, kind: "section", parent: root}
		all := make(map[string]*mcpReaderEntry, len(nav.List))
		for _, n := range nav.List {
			all[n.ID] = &mcpReaderEntry{id: n.ID, title: n.Name, kind: mcpNodeType(n.Type), access: e.Access(n.ID, n.Permissions)}
		}
		for _, n := range nav.List {
			if all[n.ID].parent = all[n.ParentID]; all[n.ID].parent == nil {
				all[n.ID].parent = section
			}
		}
		// a document keeps the folders above it (the bound: folders that
		// contain each other in stored data)
		for _, n := range nav.List {
			if all[n.ID].kind != "doc" {
				continue
			}
			for x, i := all[n.ID], 0; x != root && kept[x.id] == nil && i <= len(nav.List); x, i = x.parent, i+1 {
				kept[x.id] = x
			}
		}
		if kept[section.id] == section {
			root.children = append(root.children, section)
		}
		for _, n := range nav.List {
			if x := kept[n.ID]; x != nil {
				x.parent.children = append(x.parent.children, x)
			}
		}
	}
	return kept, nil
}

func comparePosition(a, b float64, aID, bID string) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	}
	return strings.Compare(aID, bID)
}

// path is the titles above x, joined.
func (x *mcpReaderEntry) path() string {
	var titles []string
	for p, i := x.parent, 0; p != nil && p.id != "" && i < 100; p, i = p.parent, i+1 {
		titles = append(titles, p.title)
	}
	slices.Reverse(titles)
	return strings.Join(titles, " / ")
}

func nodeURL(c *domain.MCPReaderCaller, id string) string {
	return (&domain.RankedNodeChunks{NodeID: id}).GetURL(strings.TrimSuffix(c.BaseURL, "/"))
}

func (u *MCPReaderDocUsecase) evaluator(ctx context.Context, c *domain.MCPReaderCaller) (*NodeAccessEvaluator, error) {
	return u.nodes.access.Evaluator(ctx, c.KBID, domain.ShareVisitor{AuthID: c.AuthID})
}

// ---- list_docs ----

// MCPReaderListItem is one entry of the catalog.
type MCPReaderListItem struct {
	ID    string `json:"id"`
	Title string `json:"title"`
	// Type: section, folder or doc
	Type string `json:"type"`
	// CanRead, Note, URL: of documents; Note says why not
	CanRead *bool  `json:"can_read,omitempty"`
	Note    string `json:"note,omitempty"`
	URL     string `json:"url,omitempty"`
}

// MCPReaderListResp is one page of a level of the catalog.
type MCPReaderListResp struct {
	Items      []MCPReaderListItem `json:"items"`
	NextCursor string              `json:"next_cursor,omitempty"`
	Notice     string              `json:"notice"`
}

// ListDocs lists what is directly below parentID (a section or folder; "" the
// sections).
func (u *MCPReaderDocUsecase) ListDocs(ctx context.Context, c *domain.MCPReaderCaller, parentID, cursor string) (resp *MCPReaderListResp, err error) {
	row := u.audit.row(&c.MCPCaller, "list_docs", "")
	defer func() { u.audit.auditDone(ctx, row, err) }()
	offset := 0
	if cursor != "" {
		if offset, err = strconv.Atoi(cursor); err != nil || offset < 0 {
			return nil, refuse(domain.MCPAuditReasonInvalid, "cursor 无效，请使用上一页返回的 next_cursor")
		}
	}
	e, err := u.evaluator(ctx, c)
	if err != nil {
		return nil, err
	}
	entries, err := u.catalog(ctx, c, e)
	if err != nil {
		return nil, err
	}
	parent := entries[parentID]
	if parent == nil {
		return nil, errMCPReaderNotFound
	}
	row.NodeID = parent.id
	if parent.kind == "doc" {
		return nil, refuse(domain.MCPAuditReasonInvalid, "这是一篇文档，请用 read_doc 读取")
	}
	resp = &MCPReaderListResp{Items: []MCPReaderListItem{}, Notice: MCPUntrustedNotice}
	page := parent.children[min(offset, len(parent.children)):]
	if len(page) > mcpReaderListPage {
		page = page[:mcpReaderListPage]
		resp.NextCursor = strconv.Itoa(offset + mcpReaderListPage)
	}
	for _, x := range page {
		it := MCPReaderListItem{ID: x.id, Title: x.title, Type: x.kind}
		if x.kind == "doc" {
			readable := x.access.Visitable && x.access.Answerable
			it.CanRead, it.URL = &readable, nodeURL(c, x.id)
			switch {
			case !x.access.Visitable:
				it.Note = "你没有权限打开这篇文档"
			case !readable:
				it.Note = mcpReaderNotForAI
			}
		}
		resp.Items = append(resp.Items, it)
	}
	return resp, nil
}

// ---- search_docs ----

// MCPReaderSearchItem is a document found.
type MCPReaderSearchItem struct {
	ID    string `json:"id"`
	Title string `json:"title"`
	Path  string `json:"path,omitempty"`
	URL   string `json:"url"`
	// Match: see domain.NodeContentChunk
	Match   string `json:"match,omitempty"`
	Snippet string `json:"snippet,omitempty"`
	Note    string `json:"note,omitempty"`
}

type MCPReaderSearchResp struct {
	Items  []MCPReaderSearchItem `json:"items"`
	Notice string                `json:"notice"`
}

// SearchDocs is the search of the site.
func (u *MCPReaderDocUsecase) SearchDocs(ctx context.Context, c *domain.MCPReaderCaller, query string, limit int) (resp *MCPReaderSearchResp, err error) {
	row := u.audit.row(&c.MCPCaller, "search_docs", "")
	defer func() { u.audit.auditBeforeWrite(ctx, row, err) }() // (over the limit: once a minute)
	query = strings.TrimSpace(query)
	if query == "" {
		return nil, refuse(domain.MCPAuditReasonInvalid, "缺少搜索内容 query")
	}
	if utf8.RuneCountInString(query) > mcpMaxQueryChars {
		return nil, refuse(domain.MCPAuditReasonInvalid, "搜索内容最多 %d 个字", mcpMaxQueryChars)
	}
	if d := u.limiter.AllowReaderSearch(ctx, c.UserID, c.KBID); !d.Allowed {
		e := refuse(domain.MCPAuditReasonRateLimited, "搜索太频繁，请 %d 秒后再试", int(d.RetryAfter/time.Second))
		e.RetryAfter = d.RetryAfter
		return nil, e
	}
	found, err := u.chat.searchDocs(ctx, &domain.ChatSearchReq{KBID: c.KBID, Message: query, AuthUserID: c.AuthID})
	if err != nil {
		// logged: some services repeat what they were asked in their errors
		return nil, errors.New("search: " + utils.ErrorSummary(err))
	}
	found = found[:min(len(found), pageSize(limit, mcpReaderSearchDefault, searchMaxDocs))]
	ids := make([]string, 0, len(found))
	for _, n := range found {
		ids = append(ids, n.NodeID)
	}
	published, err := u.repo.GetNodeReleaseParentsByIDs(ctx, c.KBID, ids)
	if err != nil {
		return nil, fmt.Errorf("search: get published documents: %w", err)
	}
	e, err := u.evaluator(ctx, c)
	if err != nil {
		return nil, fmt.Errorf("search: check access: %w", err)
	}
	entries, err := u.catalog(ctx, c, e)
	if err != nil {
		return nil, fmt.Errorf("search: get catalog: %w", err)
	}
	resp = &MCPReaderSearchResp{Items: []MCPReaderSearchItem{}, Notice: MCPUntrustedNotice}
	for _, n := range found {
		p, ok := published[n.NodeID]
		if !ok {
			continue // unpublished while searching
		}
		if a := e.Access(n.NodeID, p.Permissions); !a.Visitable || !a.Answerable {
			continue // closed to the reader while searching
		}
		it := MCPReaderSearchItem{ID: n.NodeID, Title: p.Name, URL: nodeURL(c, n.NodeID), Match: n.Match}
		if x := entries[n.NodeID]; x != nil {
			it.Path = x.path()
		}
		// the index may still have the version published before
		if p.DocID != "" && n.Chunks[0].DocID == p.DocID {
			it.Snippet = mcpReaderSnippet(n.Chunks[0].Content)
		} else {
			it.Note = "内容刚更新，搜索结果里还没有新的片段，请用 read_doc 读原文"
		}
		resp.Items = append(resp.Items, it)
	}
	return resp, nil
}

var (
	mdLinkTarget = regexp.MustCompile(`!?\[([^\]]*)\]\([^)]*\)`)
	htmlTag      = regexp.MustCompile(`</?[a-zA-Z][^<>]*>`)
)

// mcpReaderSnippet is the start of an indexed part, without links and tags.
func mcpReaderSnippet(s string) string {
	r := []rune(oneLine(htmlTag.ReplaceAllString(mdLinkTarget.ReplaceAllString(s, "$1"), " ")))
	if len(r) > mcpReaderSnippetChars {
		return string(r[:mcpReaderSnippetChars]) + "…"
	}
	return string(r)
}

// ---- read_doc ----

// MCPReaderReadResp is a part of a document.
type MCPReaderReadResp struct {
	ID        string    `json:"id"`
	Title     string    `json:"title"`
	URL       string    `json:"url"`
	UpdatedAt time.Time `json:"updated_at"`
	// Content: Markdown
	Content string `json:"content"`
	// NextCursor: "" at the end of the document
	NextCursor string `json:"next_cursor,omitempty"`
	FilesNote  string `json:"files_note,omitempty"`
	// LossNote: what of the document is not in the Markdown
	LossNote string `json:"loss_note,omitempty"`
	Notice   string `json:"notice"`
}

// mcpReadCursor is where to go on in which text of a document.
type mcpReadCursor struct {
	Text   string `json:"t"`
	Offset int    `json:"o"`
}

// ReadDoc returns the published document id as Markdown, a part at a time.
func (u *MCPReaderDocUsecase) ReadDoc(ctx context.Context, c *domain.MCPReaderCaller, id, cursor string, maxChars int) (resp *MCPReaderReadResp, err error) {
	row := u.audit.row(&c.MCPCaller, "read_doc", "")
	defer func() { u.audit.auditDone(ctx, row, err) }()
	if err := checkID("id", id, true); err != nil {
		return nil, err
	}
	var from mcpReadCursor
	if cursor != "" {
		if err := decodeCursor(cursor, &from); err != nil {
			return nil, err
		}
	}
	e, err := u.evaluator(ctx, c)
	if err != nil {
		return nil, err
	}
	p, access, err := u.nodes.shareNodeAccess(ctx, c.KBID, id, e)
	if err != nil {
		return nil, err
	}
	if p != nil {
		row.NodeID = id
	}
	readable := access.Visitable && access.Answerable
	switch {
	case p == nil || (!access.Visible && !readable):
		return nil, errMCPReaderNotFound
	case p.Type == domain.NodeTypeFolder:
		entries, err := u.catalog(ctx, c, e)
		if err != nil {
			return nil, err
		}
		if entries[id] == nil { // nothing in it the reader can see
			return nil, errMCPReaderNotFound
		}
		return nil, refuse(domain.MCPAuditReasonFolder, "这是一个文件夹，请用 list_docs 查看里面的文档")
	case !access.Visitable:
		return nil, refuse(domain.MCPAuditReasonNoPermission, "你没有权限打开这篇文档")
	case !readable:
		return nil, refuse(domain.MCPAuditReasonNotForAI, mcpReaderNotForAI)
	}
	node, err := u.repo.GetNodeReleaseDetailByKBIDAndID(ctx, c.KBID, id)
	if err != nil {
		return nil, err
	}
	md, lost, err := u.md.convert(ctx, node.Content, node.Meta.ContentType, c.BaseURL)
	if errors.Is(err, rag.ErrTooComplex) {
		return nil, refuse(domain.MCPAuditReasonTooLarge, "这篇文档结构太复杂，请在网页上查看：%s", nodeURL(c, id))
	}
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256([]byte(md))
	text := hex.EncodeToString(sum[:8])
	runes := []rune(md)
	if cursor != "" && (from.Text != text || from.Offset < 0 || from.Offset > len(runes)) {
		return nil, refuse(domain.MCPAuditReasonConflict, "这篇文档刚更新过，请不带 cursor 从头读")
	}
	resp = &MCPReaderReadResp{ID: id, Title: node.Name, URL: nodeURL(c, id), UpdatedAt: node.UpdatedAt, Notice: MCPUntrustedNotice}
	end := min(from.Offset+pageSize(maxChars, mcpReaderReadDefault, mcpReaderReadMax), len(runes))
	if end < len(runes) {
		resp.NextCursor = encodeCursor(mcpReadCursor{Text: text, Offset: end})
	}
	resp.Content = string(runes[from.Offset:end])
	if len(lost) > 0 {
		resp.LossNote = "这篇文档有 Markdown 表达不了的内容：" + strings.Join(lost, "、") + "。它们可能有含义，要看原样请打开网页。"
	}
	if strings.Contains(resp.Content, "/static-file/") {
		resp.FilesNote = "图片和附件需要在已登录的浏览器里打开，AI 工具看不到图片里的内容。"
	}
	return resp, nil
}
