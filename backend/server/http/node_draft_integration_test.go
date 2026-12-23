//go:build integration

package http_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"testing"
	"time"

	"github.com/google/uuid"

	nodev1 "github.com/chaitin/panda-wiki/api/node/v1"
	"github.com/chaitin/panda-wiki/domain"
	v1 "github.com/chaitin/panda-wiki/handler/v1"
	pgrepo "github.com/chaitin/panda-wiki/repo/pg"
	"github.com/chaitin/panda-wiki/usecase"
)

// The draft version check and the draft snapshot API through the real
// routes and permission checks of the admin console.
func TestIntegrationNodeDraftAPI(t *testing.T) {
	env := newDeptEnv(t)
	nodeRepo := pgrepo.NewNodeRepository(env.db, env.logger)
	nodeUsecase := usecase.NewNodeUsecase(nodeRepo, pgrepo.NewNavRepository(env.db, env.logger), nil, nil, nil, nil, nil, nil, env.logger, nil, nil, nil, nil, nil)
	v1.NewNodeHandler(env.base, env.e, nodeUsecase, env.auth, env.logger)

	doc := uuid.NewString()
	now := time.Now()
	env.must(env.db.Create(&domain.Node{ID: doc, KBID: env.kbA, Name: "标题", Content: "# v1", Type: domain.NodeTypeDocument,
		Meta: domain.NodeMeta{ContentType: domain.ContentTypeMD}, CreatorId: env.users[roleFull], EditorId: env.users[roleFull],
		EditTime: now, CreatedAt: now, UpdatedAt: now}).Error)
	t.Cleanup(func() {
		env.db.Where("node_id = ?", doc).Delete(&domain.NodeDraftSnapshot{})
		env.db.Where("id = ?", doc).Delete(&domain.Node{})
	})

	type conflictResp struct {
		Success bool                     `json:"success"`
		Code    int                      `json:"code"`
		Data    domain.NodeDraftConflict `json:"data"`
	}
	conflictOf := func(r deptResp) conflictResp {
		t.Helper()
		var c conflictResp
		if err := json.Unmarshal([]byte(r.Body), &c); err != nil {
			t.Fatal(err)
		}
		return c
	}
	account := func(role string) string { return "it-" + role + "-" + env.users[role][:8] }
	put := func(role string, body map[string]any) deptResp {
		t.Helper()
		body["kb_id"], body["id"] = env.kbA, doc
		b, _ := json.Marshal(body)
		return env.do(role, http.MethodPut, "/api/v1/node/detail", string(b))
	}
	version := func(r deptResp) string {
		t.Helper()
		var v struct {
			Version string `json:"version"`
		}
		if !r.Success || json.Unmarshal(r.Data, &v) != nil || v.Version == "" {
			t.Fatalf("no version in %d %s", r.Code, r.Body)
		}
		return v.Version
	}

	// the detail carries the version of the stored draft
	r := env.do(roleDoc, http.MethodGet, "/api/v1/node/detail?kb_id="+env.kbA+"&id="+doc, "")
	v1Version := version(r)
	if v1Version != domain.NodeDraftVersion("标题", "# v1", "md") {
		t.Fatalf("detail version %s", v1Version)
	}

	// a checked save returns the new version
	r = put(roleDoc, map[string]any{"content": "# v2", "base_version": v1Version})
	v2Version := version(r)
	if v2Version != domain.NodeDraftVersion("标题", "# v2", "md") {
		t.Fatalf("save version %s", v2Version)
	}

	// a save on the old version: code 40009 with who changed it and when
	r = put(roleFull, map[string]any{"content": "# mine", "base_version": v1Version})
	c := conflictOf(r)
	if c.Success || c.Code != domain.ErrCodeNodeDraftConflict.Code || c.Data.CurrentVersion != v2Version ||
		c.Data.EditorID != env.users[roleDoc] || c.Data.EditorAccount != account(roleDoc) || c.Data.UpdatedAt.IsZero() {
		t.Fatalf("conflict response %d %s", r.Code, r.Body)
	}
	// overwriting after seeing it: force with the current version
	r = put(roleFull, map[string]any{"content": "# mine", "base_version": c.Data.CurrentVersion, "force": true})
	mine := version(r)
	// an old console without base_version: not checked
	r = put(roleFull, map[string]any{"summary": "摘要"})
	if !r.Success {
		t.Fatalf("unchecked save: %s", r.Body)
	}

	// snapshots: the doc manager's v2 was kept when it was overwritten
	listURL := "/api/v1/node/draft/snapshot/list?kb_id=" + env.kbA + "&node_id=" + doc
	r = env.do(roleDoc, http.MethodGet, listURL, "")
	var list []domain.NodeDraftSnapshotListItem
	if !r.Success || json.Unmarshal(r.Data, &list) != nil || len(list) != 2 || list[0].Version != v2Version || list[1].Version != v1Version {
		t.Fatalf("list: %s", r.Body)
	}
	// each one names who wrote its own content, when and how; the document
	// was written before that was recorded
	if s := list[0]; s.EditorAccount != account(roleDoc) || s.ContentSource != domain.NodeDraftSourceAdmin || s.EditedAt == nil || s.EditedAt.After(s.CreatedAt) {
		t.Fatalf("newest record: %+v", s)
	}
	if s := list[1]; s.EditorID != "" || s.EditedAt != nil || s.ContentSource != "" || s.OperatorAccount != account(roleDoc) {
		t.Fatalf("oldest record: %+v", s)
	}
	var raw []map[string]any
	_ = json.Unmarshal(r.Data, &raw)
	if _, ok := raw[0]["content"]; ok {
		t.Fatal("the list carries bodies")
	}
	r = env.do(roleDoc, http.MethodGet, fmt.Sprintf("/api/v1/node/draft/snapshot/detail?kb_id=%s&node_id=%s&id=%d", env.kbA, doc, list[0].ID), "")
	var detail domain.NodeDraftSnapshotDetail
	if !r.Success || json.Unmarshal(r.Data, &detail) != nil || detail.Content != "# v2" || detail.Source != domain.NodeDraftSourceAdmin || detail.OperatorID != env.users[roleFull] {
		t.Fatalf("detail: %s", r.Body)
	}

	restore := func(role, kb, base string) deptResp {
		b, _ := json.Marshal(nodev1.NodeDraftSnapshotRestoreReq{KbID: kb, NodeID: doc, SnapshotID: list[0].ID, BaseVersion: base})
		return env.do(role, http.MethodPost, "/api/v1/node/draft/snapshot/restore", string(b))
	}
	if c := conflictOf(restore(roleDoc, env.kbA, v2Version)); c.Success || c.Code != domain.ErrCodeNodeDraftConflict.Code || c.Data.CurrentVersion != mine {
		t.Fatalf("restore on a stale version: %+v", c)
	}

	// who may: document management of this knowledge base only
	for _, tc := range []struct{ role, kb string }{{roleData, env.kbA}, {roleFullB, env.kbA}, {roleNoKB, env.kbA}} {
		for _, target := range []string{listURL, fmt.Sprintf("/api/v1/node/draft/snapshot/detail?kb_id=%s&node_id=%s&id=%d", tc.kb, doc, list[0].ID)} {
			if r := env.do(tc.role, http.MethodGet, target, ""); r.Code != http.StatusForbidden {
				t.Fatalf("%s GET %s: %d %s", tc.role, target, r.Code, r.Body)
			}
		}
		if r := restore(tc.role, tc.kb, mine); r.Code != http.StatusForbidden {
			t.Fatalf("%s restore: %d %s", tc.role, r.Code, r.Body)
		}
	}
	// a knowledge base one may manage does not reach another one's document
	for _, target := range []string{
		"/api/v1/node/draft/snapshot/list?kb_id=" + env.kbB + "&node_id=" + doc,
		fmt.Sprintf("/api/v1/node/draft/snapshot/detail?kb_id=%s&node_id=%s&id=%d", env.kbB, doc, list[0].ID),
	} {
		if r := env.do(roleFullB, http.MethodGet, target, ""); r.Success || r.Code != http.StatusOK {
			t.Fatalf("via B: %d %s", r.Code, r.Body)
		}
	}
	if r := restore(roleFullB, env.kbB, mine); r.Success {
		t.Fatalf("restore via B: %s", r.Body)
	}
	if r := env.do(roleDoc, http.MethodGet, "/api/v1/node/draft/snapshot/list?kb_id="+url.QueryEscape(env.kbA), ""); r.Success {
		t.Fatalf("list without node_id: %s", r.Body)
	}

	// restore on the current version: the draft is v2 again, not published
	r = restore(roleDoc, env.kbA, mine)
	var res nodev1.NodeDraftSnapshotRestoreResp
	if !r.Success || json.Unmarshal(r.Data, &res) != nil || res.Version != v2Version || res.SnapshotID == 0 {
		t.Fatalf("restore: %s", r.Body)
	}
	r = env.do(roleDoc, http.MethodGet, "/api/v1/node/detail?kb_id="+env.kbA+"&id="+doc, "")
	var after nodev1.NodeDetailResp
	if json.Unmarshal(r.Data, &after) != nil || after.Content != "# v2" || after.Version != v2Version || after.Status != domain.NodeStatusUnreleased || after.Meta.Summary != "摘要" {
		t.Fatalf("after restore: %s", r.Body)
	}
}

// The first record of a new document: written by whoever saved it, when and
// how. A document created with a body (and not as a copy) was imported.
func TestIntegrationNodeDraftFirstRecordAPI(t *testing.T) {
	env := newDeptEnv(t)
	nodeRepo := pgrepo.NewNodeRepository(env.db, env.logger)
	nodeUsecase := usecase.NewNodeUsecase(nodeRepo, pgrepo.NewNavRepository(env.db, env.logger), nil, nil, nil, nil, nil, nil, env.logger, nil, nil, nil, nil, nil)
	v1.NewNodeHandler(env.base, env.e, nodeUsecase, env.auth, env.logger)
	nav := uuid.NewString()
	env.must(env.db.Create(&domain.Nav{ID: nav, KbID: env.kbA, Name: "nav"}).Error)
	t.Cleanup(func() {
		env.db.Where("kb_id = ?", env.kbA).Delete(&domain.NodeDraftSnapshot{})
		env.db.Where("kb_id = ?", env.kbA).Delete(&domain.Node{})
		env.db.Where("id = ?", nav).Delete(&domain.Nav{})
	})
	call := func(role, method, target string, body map[string]any) json.RawMessage {
		t.Helper()
		b, _ := json.Marshal(body)
		r := env.do(role, method, target, string(b))
		if !r.Success {
			t.Fatalf("%s %s: %d %s", method, target, r.Code, r.Body)
		}
		return r.Data
	}
	create := func(body map[string]any) string {
		t.Helper()
		body["kb_id"], body["nav_id"], body["type"], body["name"] = env.kbA, nav, domain.NodeTypeDocument, "标题"
		var res struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal(call(roleDoc, http.MethodPost, "/api/v1/node", body), &res); err != nil || res.ID == "" {
			t.Fatalf("create: %v", err)
		}
		return res.ID
	}
	save := func(role, id, content string) {
		t.Helper()
		call(role, http.MethodPut, "/api/v1/node/detail", map[string]any{"kb_id": env.kbA, "id": id, "content": content})
	}
	first := func(what, id string, source domain.NodeDraftSource) {
		t.Helper()
		var list []domain.NodeDraftSnapshotListItem
		if err := json.Unmarshal(call(roleDoc, http.MethodGet, "/api/v1/node/draft/snapshot/list?kb_id="+env.kbA+"&node_id="+id, nil), &list); err != nil || len(list) != 1 {
			t.Fatalf("%s: %+v (%v)", what, list, err)
		}
		if s := list[0]; s.EditorID != env.users[roleDoc] || s.EditedAt == nil || s.ContentSource != source || s.OperatorID != env.users[roleFull] {
			t.Fatalf("%s: %+v", what, s)
		}
	}

	id := create(map[string]any{"content": ""})
	save(roleDoc, id, "一句")
	save(roleFull, id, "一句，再一句")
	first("written after the document was created", id, domain.NodeDraftSourceAdmin)

	imported := create(map[string]any{"content": "导入的正文"})
	save(roleFull, imported, "改过的正文")
	first("imported", imported, domain.NodeDraftSourceImport)

	duplicate := create(map[string]any{"content": "改过的正文", "copy_from": imported})
	save(roleFull, duplicate, "再改")
	first("copied", duplicate, domain.NodeDraftSourceAdmin)
}

// The version in the detail is the one of the stored draft: an html document
// whose stored body is still markdown is converted for the editor, and a
// save on that version must pass while a version of the converted body
// would never match.
func TestIntegrationNodeDraftVersionOfStoredDraft(t *testing.T) {
	env := newDeptEnv(t)
	nodeRepo := pgrepo.NewNodeRepository(env.db, env.logger)
	nodeUsecase := usecase.NewNodeUsecase(nodeRepo, pgrepo.NewNavRepository(env.db, env.logger), nil, nil, nil, nil, nil, nil, env.logger, nil, nil, nil, nil, nil)
	v1.NewNodeHandler(env.base, env.e, nodeUsecase, env.auth, env.logger)

	doc := uuid.NewString()
	now := time.Now()
	env.must(env.db.Create(&domain.Node{ID: doc, KBID: env.kbA, Name: "旧文档", Content: "# 标题\n\n正文", Type: domain.NodeTypeDocument,
		Meta: domain.NodeMeta{ContentType: domain.ContentTypeHTML}, CreatorId: env.users[roleFull], EditorId: env.users[roleFull],
		EditTime: now, CreatedAt: now, UpdatedAt: now}).Error)
	t.Cleanup(func() {
		env.db.Where("node_id = ?", doc).Delete(&domain.NodeDraftSnapshot{})
		env.db.Where("id = ?", doc).Delete(&domain.Node{})
	})

	r := env.do(roleDoc, http.MethodGet, "/api/v1/node/detail?kb_id="+env.kbA+"&id="+doc, "")
	var got nodev1.NodeDetailResp
	if !r.Success || json.Unmarshal(r.Data, &got) != nil {
		t.Fatalf("detail: %s", r.Body)
	}
	if got.Content == "# 标题\n\n正文" {
		t.Fatalf("the body was not converted for the editor: %q", got.Content)
	}
	if got.Version != domain.NodeDraftVersion("旧文档", "# 标题\n\n正文", domain.ContentTypeHTML) {
		t.Fatalf("version %s is not the one of the stored draft", got.Version)
	}
	b, _ := json.Marshal(map[string]any{"kb_id": env.kbA, "id": doc, "content": got.Content + "<p>补充</p>", "base_version": got.Version})
	if r := env.do(roleDoc, http.MethodPut, "/api/v1/node/detail", string(b)); !r.Success {
		t.Fatalf("save on the detail version: %s", r.Body)
	}
}

// A save whose answer never reached the editor (it timed out) may still be
// written later. The editor's retry on the same base then passes when the
// draft is exactly what it sent, and the late write, arriving after a newer
// save, is refused and changes nothing.
func TestIntegrationNodeDraftLateSave(t *testing.T) {
	env := newDeptEnv(t)
	nodeRepo := pgrepo.NewNodeRepository(env.db, env.logger)
	nodeUsecase := usecase.NewNodeUsecase(nodeRepo, pgrepo.NewNavRepository(env.db, env.logger), nil, nil, nil, nil, nil, nil, env.logger, nil, nil, nil, nil, nil)
	v1.NewNodeHandler(env.base, env.e, nodeUsecase, env.auth, env.logger)

	doc := uuid.NewString()
	now := time.Now()
	env.must(env.db.Create(&domain.Node{ID: doc, KBID: env.kbA, Name: "标题", Content: "<p>v0</p>", Type: domain.NodeTypeDocument,
		Meta: domain.NodeMeta{ContentType: domain.ContentTypeHTML}, CreatorId: env.users[roleDoc], EditorId: env.users[roleDoc],
		EditTime: now, CreatedAt: now, UpdatedAt: now}).Error)
	t.Cleanup(func() {
		env.db.Where("node_id = ?", doc).Delete(&domain.NodeDraftSnapshot{})
		env.db.Where("id = ?", doc).Delete(&domain.Node{})
	})
	type saveResp struct {
		Version string `json:"version"`
		Changed bool   `json:"changed"`
	}
	put := func(content, base string) (deptResp, saveResp) {
		t.Helper()
		b, _ := json.Marshal(map[string]any{"kb_id": env.kbA, "id": doc, "content": content, "base_version": base})
		r := env.do(roleDoc, http.MethodPut, "/api/v1/node/detail", string(b))
		var v saveResp
		if r.Success {
			_ = json.Unmarshal(r.Data, &v)
		}
		return r, v
	}
	stored := func() nodev1.NodeDetailResp {
		t.Helper()
		r := env.do(roleDoc, http.MethodGet, "/api/v1/node/detail?format=raw&kb_id="+env.kbA+"&id="+doc, "")
		var d nodev1.NodeDetailResp
		if !r.Success || json.Unmarshal(r.Data, &d) != nil {
			t.Fatalf("detail: %s", r.Body)
		}
		return d
	}
	v0 := domain.NodeDraftVersion("标题", "<p>v0</p>", domain.ContentTypeHTML)

	// the first save of X timed out in the editor; its retry (X on v0) is
	// written
	r, x := put("<p>X</p>", v0)
	if !r.Success || !x.Changed || x.Version != domain.NodeDraftVersion("标题", "<p>X</p>", domain.ContentTypeHTML) {
		t.Fatalf("retry: %s", r.Body)
	}
	// the first save arrives now: the same draft, nothing changes
	if r, late := put("<p>X</p>", v0); !r.Success || late.Changed || late.Version != x.Version {
		t.Fatalf("late identical save: %s", r.Body)
	}
	// the editor saves Y on X
	r, y := put("<p>Y</p>", x.Version)
	if !r.Success || !y.Changed {
		t.Fatalf("next save: %s", r.Body)
	}
	// the first save arrives only now, still based on v0: refused
	r, _ = put("<p>X</p>", v0)
	var refused struct {
		Code int `json:"code"`
	}
	if r.Success || r.Code != http.StatusOK || json.Unmarshal([]byte(r.Body), &refused) != nil || refused.Code != domain.ErrCodeNodeDraftConflict.Code {
		t.Fatalf("late save after a newer one: %d %s", r.Code, r.Body)
	}
	// Y stays; the stored draft as the editor reads it to recognise its own
	// late save (format=raw: title, body and content type as stored)
	if d := stored(); d.Content != "<p>Y</p>" || d.Name != "标题" || d.Meta.ContentType != domain.ContentTypeHTML || d.Version != y.Version {
		t.Fatalf("stored draft after the late save: %+v", d)
	}
}

// The release history's restore: version checked, the draft kept as a
// snapshot even when it is the restorer's own recent draft, only the draft
// changed (title, body, content type, emoji and summary of the version).
func TestIntegrationNodeDraftRestoreFromReleaseAPI(t *testing.T) {
	env := newDeptEnv(t)
	nodeRepo := pgrepo.NewNodeRepository(env.db, env.logger)
	nodeUsecase := usecase.NewNodeUsecase(nodeRepo, pgrepo.NewNavRepository(env.db, env.logger), nil, nil, nil, nil, nil, nil, env.logger, nil, nil, nil, nil, nil)
	v1.NewNodeHandler(env.base, env.e, nodeUsecase, env.auth, env.logger)

	doc := uuid.NewString()
	rel := uuid.NewString()
	now := time.Now()
	env.must(env.db.Create(&domain.Node{ID: doc, KBID: env.kbA, Name: "标题", Content: "# 草稿", Type: domain.NodeTypeDocument,
		Meta: domain.NodeMeta{ContentType: domain.ContentTypeMD, Summary: "摘要"}, CreatorId: env.users[roleDoc], EditorId: env.users[roleDoc],
		EditTime: now, CreatedAt: now, UpdatedAt: now}).Error)
	env.must(env.db.Create(&domain.NodeRelease{ID: rel, KBID: env.kbA, NodeID: doc, Type: domain.NodeTypeDocument, Name: "发布标题", Content: "# 发布版",
		Meta: domain.NodeMeta{ContentType: domain.ContentTypeMD, Emoji: "🚀", Summary: "发布时的摘要"}, CreatedAt: now, UpdatedAt: now}).Error)
	t.Cleanup(func() {
		env.db.Where("node_id = ?", doc).Delete(&domain.NodeDraftSnapshot{})
		env.db.Where("id = ?", rel).Delete(&domain.NodeRelease{})
		env.db.Where("id = ?", doc).Delete(&domain.Node{})
	})

	detail := func() nodev1.NodeDetailResp {
		t.Helper()
		r := env.do(roleDoc, http.MethodGet, "/api/v1/node/detail?kb_id="+env.kbA+"&id="+doc, "")
		var d nodev1.NodeDetailResp
		if !r.Success || json.Unmarshal(r.Data, &d) != nil {
			t.Fatalf("detail: %s", r.Body)
		}
		return d
	}
	restore := func(role, kb, base string) deptResp {
		b, _ := json.Marshal(nodev1.NodeDraftReleaseRestoreReq{KbID: kb, NodeID: doc, ReleaseID: rel, BaseVersion: base})
		return env.do(role, http.MethodPost, "/api/v1/node/draft/release/restore", string(b))
	}
	// the restorer's own draft, saved just now
	base := detail().Version
	b, _ := json.Marshal(map[string]any{"kb_id": env.kbA, "id": doc, "content": "# 我刚写的", "base_version": base})
	r := env.do(roleDoc, http.MethodPut, "/api/v1/node/detail", string(b))
	if !r.Success {
		t.Fatalf("save: %s", r.Body)
	}
	mine := detail().Version

	// without a version or on a stale one: refused
	if r := restore(roleDoc, env.kbA, ""); r.Success {
		t.Fatalf("restore without a version: %s", r.Body)
	}
	var c struct {
		Code int                      `json:"code"`
		Data domain.NodeDraftConflict `json:"data"`
	}
	r = restore(roleDoc, env.kbA, base)
	if json.Unmarshal([]byte(r.Body), &c) != nil || r.Success || c.Code != domain.ErrCodeNodeDraftConflict.Code || c.Data.CurrentVersion != mine {
		t.Fatalf("restore on a stale version: %s", r.Body)
	}
	// who may: document management of this knowledge base only
	for _, role := range []string{roleData, roleFullB, roleNoKB} {
		if r := restore(role, env.kbA, mine); r.Code != http.StatusForbidden {
			t.Fatalf("%s restore: %d %s", role, r.Code, r.Body)
		}
	}
	if r := restore(roleFullB, env.kbB, mine); r.Success {
		t.Fatalf("restore via B: %s", r.Body)
	}

	r = restore(roleDoc, env.kbA, mine)
	var res nodev1.NodeDraftSnapshotRestoreResp
	if !r.Success || json.Unmarshal(r.Data, &res) != nil || res.SnapshotID == 0 ||
		res.Version != domain.NodeDraftVersion("发布标题", "# 发布版", domain.ContentTypeMD) {
		t.Fatalf("restore: %s", r.Body)
	}
	after := detail()
	if after.Name != "发布标题" || after.Content != "# 发布版" || after.Status != domain.NodeStatusUnreleased ||
		after.Meta.Summary != "发布时的摘要" || after.Meta.Emoji != "🚀" {
		t.Fatalf("after restore: %+v", after)
	}
	var kept domain.NodeDraftSnapshot
	env.must(env.db.Where("id = ?", res.SnapshotID).First(&kept).Error)
	if kept.Content != "# 我刚写的" || kept.Version != mine {
		t.Fatalf("the replaced draft was not kept: %+v", kept)
	}
}
