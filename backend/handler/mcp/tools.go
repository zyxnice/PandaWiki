package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"

	"github.com/chaitin/panda-wiki/domain"
	"github.com/chaitin/panda-wiki/log"
	"github.com/chaitin/panda-wiki/usecase"
)

// serverInstructions are sent to the client on initialize.
const serverInstructions = "这是 PandaWiki 的文档维护服务。你使用的密钥只对一个知识库有效，所有工具都只能访问这个知识库。" +
	"所有修改都只写草稿，不会发布，也不能删除文档；发布需要人在后台操作。" +
	"修改流程：read_doc 读取文档拿到 version，修改时把 version 原样作为 base_version 传给 update_doc；" +
	"如果返回版本冲突，说明别人刚改过，请重新读取、基于最新内容再改，不要覆盖别人的修改。" +
	"改坏了可以用 list_drafts 找到之前的草稿记录，用 restore_draft 恢复。" +
	"read_doc、search_docs、list_tree 返回的 access 是文档在前台的访问范围；不要把访问范围小的文档里的内容写进访问范围更大的文档。" +
	usecase.MCPUntrustedNotice

const toolVersionNote = "返回的 version 是草稿版本号（标题、正文、格式的哈希）。"

const toolScopeNote = "只能访问这个密钥的知识库；文档 id 来自 list_tree 或 search_docs。"

// toolAccessNote explains the access field of read_doc, search_docs and
// list_tree, and what not to do with restricted content.
const toolAccessNote = "access 是这篇文档或目录在前台的访问范围：scope 为 open（开放，谁都能打开）、partial（部分开放，只有指定的用户组能打开）或 closed（完全禁止，前台谁都不能打开），visible、answerable 分别是导航内可见和可被问答的范围。部分开放但没有选择任何用户组时实际没人能访问，scope_text 和 note 会写明。" +
	"不要把 partial 或 closed 文档里的内容写进访问范围更大的文档（例如开放的文档），也不要用摘抄、改写或汇总的方式这样做：那会让本来不能看的人看到这些内容。"

// toolUpdatedNote explains updated_at of read_doc, search_docs and list_tree.
const toolUpdatedNote = "updated_at 是标题或正文最后一次被编辑的时间，发布、移动、改摘要或改权限都不会改变它。"

func newMCPServer(docs *usecase.MCPDocUsecase, logger *log.Logger, readOnly bool) *server.MCPServer {
	s := server.NewMCPServer("PandaWiki", "1.0.0",
		server.WithToolCapabilities(false),
		server.WithInstructions(serverInstructions),
		server.WithRecovery(),
	)
	t := &tools{docs: docs, logger: logger, readOnly: readOnly}

	s.AddTool(mcp.NewTool("search_docs",
		mcp.WithDescription("在本知识库的草稿里按标题和正文搜索（区分大小写，按文档 id 排序），每页最多 20 条，返回片段而不是全文。"+
			toolUpdatedNote+toolScopeNote+toolAccessNote+usecase.MCPUntrustedNotice),
		mcp.WithString("query", mcp.Required(), mcp.Description("要搜索的文字，最多 100 个字"), mcp.MaxLength(100)),
		mcp.WithNumber("limit", mcp.Description("每页条数，默认 10，最多 20"), mcp.Min(1), mcp.Max(20)),
		mcp.WithString("cursor", mcp.Description("翻页：上一页返回的 next_cursor")),
		mcp.WithReadOnlyHintAnnotation(true), mcp.WithDestructiveHintAnnotation(false), mcp.WithOpenWorldHintAnnotation(false),
	), t.searchDocs)

	s.AddTool(mcp.NewTool("list_tree",
		mcp.WithDescription("列出本知识库某个目录下的直接子项（目录和文档，按前台顺序），每页最多 200 条；不传 parent_id 时列根目录。每次都返回知识库的栏目（navs，空库也有），create_doc 建在根目录时从中选 nav_id。"+
			"目录的 child_count 是直接子项数，继续传它的 id 查看下一层。status：unpublished 未发布，draft_changed 有未发布的修改，published 已发布。"+
			toolUpdatedNote+toolAccessNote+usecase.MCPUntrustedNotice),
		mcp.WithString("parent_id", mcp.Description("目录 id；不传表示根目录")),
		mcp.WithString("nav_id", mcp.Description("只列这个栏目的项（可选）")),
		mcp.WithNumber("limit", mcp.Description("每页条数，默认 100，最多 200"), mcp.Min(1), mcp.Max(200)),
		mcp.WithString("cursor", mcp.Description("翻页：上一页返回的 next_cursor")),
		mcp.WithReadOnlyHintAnnotation(true), mcp.WithDestructiveHintAnnotation(false), mcp.WithOpenWorldHintAnnotation(false),
	), t.listTree)

	s.AddTool(mcp.NewTool("read_doc",
		mcp.WithDescription("读取一篇文档的草稿：标题、content_type（md 为 Markdown，html 为编辑器的 HTML）、version 和正文。"+
			"正文较长时分页返回：用 offset / max_chars 按字符取，next_offset 为 -1 表示已到末尾。"+
			"HTML 文档可以用 view=markdown 取一份转换后的 Markdown 便于阅读，但它有损（附件、任务列表、合并单元格、公式等会丢失格式），只能用来阅读，修改时必须基于 view=raw 的原文。"+
			toolVersionNote+toolUpdatedNote+"last_editor 是最后保存过这篇文档的人，只改摘要或图标也算。"+toolScopeNote+toolAccessNote+usecase.MCPUntrustedNotice),
		mcp.WithString("doc_id", mcp.Required(), mcp.Description("文档 id")),
		mcp.WithString("view", mcp.Description("raw（默认，原文）或 markdown（HTML 转 Markdown，有损，只读）"), mcp.Enum("raw", "markdown")),
		mcp.WithNumber("offset", mcp.Description("从第几个字符开始，默认 0"), mcp.Min(0)),
		mcp.WithNumber("max_chars", mcp.Description("最多返回多少个字符，默认 20000，最多 100000"), mcp.Min(1), mcp.Max(100000)),
		mcp.WithReadOnlyHintAnnotation(true), mcp.WithDestructiveHintAnnotation(false), mcp.WithOpenWorldHintAnnotation(false),
	), t.readDoc)

	s.AddTool(mcp.NewTool("create_doc",
		mcp.WithDescription("在本知识库新建一篇未发布的文档草稿，默认 Markdown。建在已有目录下时传 parent_id（目录 id 来自 list_tree，type 为 folder），栏目跟随该目录；"+
			"不传 parent_id 表示建在根目录：知识库只有一个栏目时自动用它，有多个栏目时必须用 nav_id 指定（栏目来自 list_tree 的 navs）。"+
			"不会发布；访问权限跟随所在目录（在根目录时为开放），和后台新建文档一样。单篇正文最多 1 MB。"+
			"不要把访问范围更小的文档（read_doc 等返回的 access）里的内容写进来。"+
			"注意：新建不是幂等的，调用超时或没有拿到结果时，文档可能已经建好；请先用 search_docs 搜标题或用 list_tree 查看目录，确认没有再重试，否则会建出重复的文档。"+
			usecase.MCPContentRules),
		mcp.WithString("title", mcp.Required(), mcp.Description("标题，最多 255 个字，不能换行")),
		mcp.WithString("parent_id", mcp.Description("上级目录 id（本知识库已有的目录）；不传或为空表示根目录")),
		mcp.WithString("nav_id", mcp.Description("栏目 id：建在根目录且知识库有多个栏目时必填；传了 parent_id 时可不传，传了必须与该目录的栏目一致")),
		mcp.WithString("content", mcp.Description("正文，默认空")),
		mcp.WithString("content_type", mcp.Description("md（默认）或 html；新建后不能再改"), mcp.Enum("md", "html")),
		mcp.WithReadOnlyHintAnnotation(false), mcp.WithDestructiveHintAnnotation(false), mcp.WithIdempotentHintAnnotation(false), mcp.WithOpenWorldHintAnnotation(false),
	), t.createDoc)

	s.AddTool(mcp.NewTool("update_doc",
		mcp.WithDescription("修改一篇文档的草稿（不会发布）。必须带上 read_doc 返回的 version 作为 base_version；文档在你读取后被别人改过时返回版本冲突（含当前版本、最后编辑人和时间），这时要重新读取再改。"+
			"content 整篇替换正文；edits 按原文局部替换：每处 old_text 必须与当前正文逐字一致且只出现一次（没找到或出现多次都会整次拒绝，不会猜），多处按顺序依次替换。content 和 edits 只能选一个，可以同时改 title。"+
			"不改摘要、栏目、权限，不发布；正文里已有的图片和附件引用请原样保留。单篇正文最多 1 MB。写入前会保存一份被覆盖的草稿，可用 list_drafts / restore_draft 找回。"+
			"不要把访问范围更小的文档（read_doc 等返回的 access）里的内容写进这篇文档。"+
			usecase.MCPContentRules),
		mcp.WithString("doc_id", mcp.Required(), mcp.Description("文档 id")),
		mcp.WithString("base_version", mcp.Required(), mcp.Description("read_doc 返回的 version")),
		mcp.WithString("title", mcp.Description("新标题（可选）")),
		mcp.WithString("content", mcp.Description("新的完整正文（整篇替换，格式与文档的 content_type 一致）")),
		mcp.WithArray("edits", mcp.Description("局部替换，最多 20 处"), mcp.MaxItems(20),
			mcp.Items(map[string]any{
				"type": "object",
				"properties": map[string]any{
					"old_text": map[string]any{"type": "string", "description": "要替换的原文，必须在正文中恰好出现一次"},
					"new_text": map[string]any{"type": "string", "description": "替换成的文字"},
				},
				"required": []string{"old_text", "new_text"},
			})),
		mcp.WithReadOnlyHintAnnotation(false), mcp.WithDestructiveHintAnnotation(true), mcp.WithIdempotentHintAnnotation(false), mcp.WithOpenWorldHintAnnotation(false),
	), t.updateDoc)

	s.AddTool(mcp.NewTool("move_doc",
		mcp.WithDescription("移动本知识库的一篇文档或一个目录：换到同一栏目下的另一个目录或根目录，或调整它在目录里的顺序。"+
			"注意：同一目录内的排序会立即影响前台目录的显示顺序（不需要发布）；换上级目录在下次发布后才在前台生效。"+
			"不能移到别的知识库、别的栏目，也不能移到它自己或它的子目录下。不传 after_id / before_id 时放到目录末尾。"+
			"跟随上级目录权限的文档和目录会改用新目录的权限；会让访问范围变大（更多人能看到、打开或问答）的移动一律拒绝，需要人到后台操作并确认。"),
		mcp.WithString("doc_id", mcp.Required(), mcp.Description("要移动的文档或目录 id")),
		mcp.WithString("parent_id", mcp.Description("目标目录 id；空字符串表示根目录；不传表示留在原目录（只调整顺序）")),
		mcp.WithString("after_id", mcp.Description("放在目标目录里这个项之后（可选）")),
		mcp.WithString("before_id", mcp.Description("放在目标目录里这个项之前（可选，与 after_id 二选一）")),
		mcp.WithReadOnlyHintAnnotation(false), mcp.WithDestructiveHintAnnotation(false), mcp.WithIdempotentHintAnnotation(false), mcp.WithOpenWorldHintAnnotation(false),
	), t.moveDoc)

	s.AddTool(mcp.NewTool("list_drafts",
		mcp.WithDescription("列出一篇文档的草稿记录（每次覆盖草稿前自动保存的旧草稿），从新到旧，不含正文，每页最多 50 条。每篇保留最近 50 份、30 天。"+
			"editor、edited_at、content_source 是这份内容自己的编辑人、保存时间和来源（admin 后台编辑，mcp，restore 恢复，import 导入，contribution 采纳读者的贡献），为空表示没有记录；replaced_by、created_at、source 是后来替换它的那次操作的人、时间和方式。"+
			"draft_id 用于 restore_draft。"+toolScopeNote),
		mcp.WithString("doc_id", mcp.Required(), mcp.Description("文档 id")),
		mcp.WithNumber("limit", mcp.Description("每页条数，默认 20，最多 50"), mcp.Min(1), mcp.Max(50)),
		mcp.WithString("cursor", mcp.Description("翻页：上一页返回的 next_cursor")),
		mcp.WithReadOnlyHintAnnotation(true), mcp.WithDestructiveHintAnnotation(false), mcp.WithOpenWorldHintAnnotation(false),
	), t.listDrafts)

	s.AddTool(mcp.NewTool("restore_draft",
		mcp.WithDescription("把文档的草稿恢复成某条草稿记录（标题、正文和格式），不会发布。和 update_doc 一样必须带当前的 version 作为 base_version，冲突时不会覆盖；恢复前的草稿会另存为一条新的草稿记录。"+
			usecase.MCPRestoreUncheckedNote),
		mcp.WithString("doc_id", mcp.Required(), mcp.Description("文档 id")),
		mcp.WithNumber("draft_id", mcp.Required(), mcp.Description("list_drafts 返回的 draft_id")),
		mcp.WithString("base_version", mcp.Required(), mcp.Description("read_doc 返回的当前 version")),
		mcp.WithReadOnlyHintAnnotation(false), mcp.WithDestructiveHintAnnotation(true), mcp.WithIdempotentHintAnnotation(false), mcp.WithOpenWorldHintAnnotation(false),
	), t.restoreDraft)
	return s
}

type tools struct {
	docs     *usecase.MCPDocUsecase
	logger   *log.Logger
	readOnly bool
}

// toolErrorText is the body of a refused tool call: the message and what a
// client may act on, as JSON.
func toolErrorText(msg, reason string, retryAfter time.Duration, conflict *domain.NodeDraftConflict) string {
	out := map[string]any{"error": msg}
	if reason != "" {
		out["reason"] = reason
	}
	if retryAfter > 0 {
		out["retry_after_seconds"] = int(retryAfter / time.Second)
	}
	if conflict != nil {
		out["current_version"] = conflict.CurrentVersion
		out["last_editor"] = conflict.EditorAccount
		out["last_edited_at"] = conflict.UpdatedAt
	}
	b, _ := json.Marshal(out)
	return string(b)
}

// result turns a usecase answer into a tool result: JSON text on success,
// a tool error (isError) the model can read otherwise. Internal errors are
// logged and not shown.
func (t *tools) result(ctx context.Context, tool string, v any, err error) (*mcp.CallToolResult, error) {
	if err != nil {
		var te *usecase.MCPToolError
		if errors.As(err, &te) {
			return mcp.NewToolResultError(toolErrorText(te.Msg, te.Reason, te.RetryAfter, te.Conflict)), nil
		}
		c := callerFrom(ctx)
		attrs := []any{log.String("tool", tool), log.Error(err)}
		if c != nil {
			attrs = append(attrs, log.String("token_id", c.TokenID), log.String("kb_id", c.KBID))
		}
		t.logger.Error("mcp tool failed", attrs...)
		return mcp.NewToolResultError(toolErrorText("服务器内部错误，请稍后再试", "server_error", 0, nil)), nil
	}
	b, merr := json.Marshal(v)
	if merr != nil {
		return nil, merr
	}
	return mcp.NewToolResultText(string(b)), nil
}

// call binds the arguments into args and runs fn for the request's caller.
func call[A any, R any](t *tools, tool string, write bool, fn func(ctx context.Context, c *domain.MCPCaller, args *A) (R, error)) server.ToolHandlerFunc {
	return func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		c := callerFrom(ctx)
		if c == nil {
			return mcp.NewToolResultError(toolErrorText("需要 MCP 密钥", "unauthorized", 0, nil)), nil
		}
		if write && t.readOnly {
			const msg = "服务处于只读模式，暂时不能修改"
			t.docs.AuditRefusal(ctx, c, tool, "read_only", msg)
			return mcp.NewToolResultError(toolErrorText(msg, "read_only", 0, nil)), nil
		}
		var args A
		if err := req.BindArguments(&args); err != nil {
			msg := "参数格式不对：" + err.Error()
			t.docs.AuditRefusal(ctx, c, tool, domain.MCPAuditReasonInvalid, msg)
			return mcp.NewToolResultError(toolErrorText(msg, domain.MCPAuditReasonInvalid, 0, nil)), nil
		}
		v, err := fn(ctx, c, &args)
		return t.result(ctx, tool, v, err)
	}
}

type searchArgs struct {
	Query  string `json:"query"`
	Limit  int    `json:"limit"`
	Cursor string `json:"cursor"`
}

func (t *tools) searchDocs(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	return call(t, "search_docs", false, func(ctx context.Context, c *domain.MCPCaller, a *searchArgs) (*usecase.MCPSearchResp, error) {
		return t.docs.SearchDocs(ctx, c, &domain.MCPSearchDocsReq{Query: a.Query, Limit: a.Limit, Cursor: a.Cursor})
	})(ctx, req)
}

type treeArgs struct {
	ParentID string `json:"parent_id"`
	NavID    string `json:"nav_id"`
	Limit    int    `json:"limit"`
	Cursor   string `json:"cursor"`
}

func (t *tools) listTree(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	return call(t, "list_tree", false, func(ctx context.Context, c *domain.MCPCaller, a *treeArgs) (*usecase.MCPListTreeResp, error) {
		return t.docs.ListTree(ctx, c, &domain.MCPListTreeReq{ParentID: a.ParentID, NavID: a.NavID, Limit: a.Limit, Cursor: a.Cursor})
	})(ctx, req)
}

type readArgs struct {
	DocID    string `json:"doc_id"`
	View     string `json:"view"`
	Offset   int    `json:"offset"`
	MaxChars int    `json:"max_chars"`
}

func (t *tools) readDoc(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	return call(t, "read_doc", false, func(ctx context.Context, c *domain.MCPCaller, a *readArgs) (*usecase.MCPReadResp, error) {
		return t.docs.ReadDoc(ctx, c, &domain.MCPReadDocReq{DocID: a.DocID, View: a.View, Offset: a.Offset, MaxChars: a.MaxChars})
	})(ctx, req)
}

type createArgs struct {
	Title       string `json:"title"`
	ParentID    string `json:"parent_id"`
	NavID       string `json:"nav_id"`
	Content     string `json:"content"`
	ContentType string `json:"content_type"`
}

func (t *tools) createDoc(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	return call(t, "create_doc", true, func(ctx context.Context, c *domain.MCPCaller, a *createArgs) (*usecase.MCPWriteResp, error) {
		return t.docs.CreateDoc(ctx, c, &domain.MCPCreateDocReq{Title: a.Title, ParentID: a.ParentID, NavID: a.NavID, Content: a.Content, ContentType: a.ContentType})
	})(ctx, req)
}

type updateArgs struct {
	DocID       string           `json:"doc_id"`
	BaseVersion string           `json:"base_version"`
	Title       *string          `json:"title"`
	Content     *string          `json:"content"`
	Edits       []domain.MCPEdit `json:"edits"`
}

func (t *tools) updateDoc(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	return call(t, "update_doc", true, func(ctx context.Context, c *domain.MCPCaller, a *updateArgs) (*usecase.MCPWriteResp, error) {
		return t.docs.UpdateDoc(ctx, c, &domain.MCPUpdateDocReq{DocID: a.DocID, BaseVersion: a.BaseVersion, Title: a.Title, Content: a.Content, Edits: a.Edits})
	})(ctx, req)
}

type moveArgs struct {
	DocID    string  `json:"doc_id"`
	ParentID *string `json:"parent_id"`
	AfterID  string  `json:"after_id"`
	BeforeID string  `json:"before_id"`
}

func (t *tools) moveDoc(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	return call(t, "move_doc", true, func(ctx context.Context, c *domain.MCPCaller, a *moveArgs) (*usecase.MCPWriteResp, error) {
		return t.docs.MoveDoc(ctx, c, &domain.MCPMoveDocReq{DocID: a.DocID, ParentID: a.ParentID, AfterID: a.AfterID, BeforeID: a.BeforeID})
	})(ctx, req)
}

type draftsArgs struct {
	DocID  string `json:"doc_id"`
	Limit  int    `json:"limit"`
	Cursor string `json:"cursor"`
}

func (t *tools) listDrafts(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	return call(t, "list_drafts", false, func(ctx context.Context, c *domain.MCPCaller, a *draftsArgs) (*usecase.MCPListDraftsResp, error) {
		return t.docs.ListDrafts(ctx, c, &domain.MCPListDraftsReq{DocID: a.DocID, Limit: a.Limit, Cursor: a.Cursor})
	})(ctx, req)
}

type restoreArgs struct {
	DocID       string `json:"doc_id"`
	DraftID     int64  `json:"draft_id"`
	BaseVersion string `json:"base_version"`
}

func (t *tools) restoreDraft(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	return call(t, "restore_draft", true, func(ctx context.Context, c *domain.MCPCaller, a *restoreArgs) (*usecase.MCPWriteResp, error) {
		return t.docs.RestoreDraft(ctx, c, &domain.MCPRestoreDraftReq{DocID: a.DocID, DraftID: a.DraftID, BaseVersion: a.BaseVersion})
	})(ctx, req)
}
