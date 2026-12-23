//go:build integration

package http_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"

	nodev1 "github.com/chaitin/panda-wiki/api/node/v1"
	"github.com/chaitin/panda-wiki/consts"
	"github.com/chaitin/panda-wiki/domain"
	pgrepo "github.com/chaitin/panda-wiki/repo/pg"
)

// attachments is what is registered about the files of the knowledge bases
// of an environment.
type attachments struct {
	env  *deptEnv
	repo *pgrepo.FileAccessRepository
	// names of the files, for messages
	names map[string]string
}

func newAttachments(env *deptEnv) *attachments {
	kbs := []string{env.kbA, env.kbB}
	env.t.Cleanup(func() {
		for _, m := range []any{&domain.FileRef{}, &domain.FileOwner{}, &domain.NodeDraftSnapshot{}} {
			env.db.Where("kb_id IN ?", kbs).Delete(m)
		}
	})
	return &attachments{env: env, repo: pgrepo.NewFileAccessRepository(env.db, env.logger), names: map[string]string{}}
}

// upload is a file somebody uploaded to kb.
func (a *attachments) upload(kb, name string) string {
	a.env.t.Helper()
	key := kb + "/" + uuid.NewString() + ".png"
	a.env.must(a.repo.RegisterUpload(context.Background(), key, kb, domain.FileOwnerUpload, domain.ConsoleUploader(uuid.NewString())))
	a.names[key] = name
	return key
}

func (a *attachments) named(keys []string) string {
	names := make([]string, len(keys))
	for i, k := range keys {
		names[i] = a.names[k]
	}
	slices.Sort(names)
	return strings.Join(names, " ")
}

// wantDraft checks which files are registered for the draft of doc: those
// its body links to.
func (a *attachments) wantDraft(what, doc string, keys ...string) {
	a.env.t.Helper()
	var hashes []string
	a.env.must(a.env.db.Model(&domain.FileRef{}).Where("ref_type = ? AND ref_id = ?", domain.FileRefDraft, doc).Pluck("key_hash", &hashes).Error)
	var got []string
	for k := range a.names {
		if slices.Contains(hashes, domain.FileKeyHash(k)) {
			got = append(got, k)
		}
	}
	if a.named(got) != a.named(keys) || len(hashes) != len(keys) {
		a.env.t.Fatalf("%s: the draft has %q registered (%d in all), want %q", what, a.named(got), len(hashes), a.named(keys))
	}
	var n domain.Node
	a.env.must(a.env.db.Where("id = ?", doc).First(&n).Error)
	if linked := domain.ExtractFileKeys(n.Content); a.named(linked) != a.named(keys) {
		a.env.t.Fatalf("%s: the body links to %q, want %q", what, a.named(linked), a.named(keys))
	}
}

// wantSite checks which of all files the site of kb shows in a document.
func (a *attachments) wantSite(what, kb string, keys ...string) {
	a.env.t.Helper()
	ctx := context.Background()
	release, err := pgrepo.NewKnowledgeBaseRepository(a.env.db, a.env.cfg, a.env.logger, nil).GetLatestRelease(ctx, kb)
	a.env.must(err)
	var got []string
	for k := range a.names {
		refs, err := a.repo.GetPublishedRefs(ctx, kb, release.ID, domain.FileKeyHash(k), "", 10)
		a.env.must(err)
		if len(refs) > 0 {
			got = append(got, k)
		}
	}
	if a.named(got) != a.named(keys) {
		a.env.t.Fatalf("%s: the site shows %q, want %q", what, a.named(got), a.named(keys))
	}
}

// published counts the files registered for any published version of docs.
func (a *attachments) published(docs ...string) (n int64) {
	a.env.t.Helper()
	a.env.must(a.env.db.Model(&domain.FileRef{}).Where("ref_type = ? AND node_id IN ?", domain.FileRefRelease, docs).Count(&n).Error)
	return n
}

func pictures(keys ...string) string {
	body := "<p>text</p>"
	for _, k := range keys {
		body += fmt.Sprintf(`<img src="/static-file/%s">`, k)
	}
	return body
}

// The files of documents through the console's routes, by a member and with
// an API token: every way a draft is written registers them; a release
// registers those of the documents that were ticked, a refused one none,
// and what stays out of it, a nav or a draft, is not on the site.
func TestIntegrationReleaseNavFiles(t *testing.T) {
	env, _ := newReleaseEnv(t)
	files := newAttachments(env)
	nav := map[string]string{}
	for i, name := range []string{"A", "N"} {
		nav[name] = uuid.NewString()
		env.must(env.db.Create(&domain.Nav{ID: nav[name], KbID: env.kbA, Name: name, Position: float64(i + 1)}).Error)
	}
	member, token := env.jwt(roleDoc), env.apiToken(roleDoc, env.kbA, consts.UserKBPermissionDocManage, false)
	call := func(bearer, method, target string, body map[string]any) deptResp {
		t.Helper()
		body["kb_id"] = env.kbA
		b, _ := json.Marshal(body)
		return env.doBearer(bearer, method, target, string(b))
	}
	ok := func(r deptResp) json.RawMessage {
		t.Helper()
		if !r.Success {
			t.Fatalf("refused: %s", r.Body)
		}
		return r.Data
	}
	create := func(bearer, in, content string) string {
		t.Helper()
		var res struct {
			ID string `json:"id"`
		}
		env.must(json.Unmarshal(ok(call(bearer, http.MethodPost, "/api/v1/node", map[string]any{"nav_id": nav[in], "type": domain.NodeTypeDocument, "name": "doc", "content": content})), &res))
		return res.ID
	}
	version := func(doc string) string {
		t.Helper()
		var d nodev1.NodeDetailResp
		env.must(json.Unmarshal(ok(env.doBearer(member, http.MethodGet, "/api/v1/node/detail?kb_id="+env.kbA+"&id="+doc, "")), &d))
		return d.Version
	}
	save := func(bearer, doc string, keys ...string) {
		t.Helper()
		ok(call(bearer, http.MethodPut, "/api/v1/node/detail", map[string]any{"id": doc, "content": pictures(keys...), "base_version": version(doc)}))
	}
	release := func(navs []string, docs ...string) deptResp {
		t.Helper()
		return call(member, http.MethodPost, "/api/v1/knowledge_base/release", map[string]any{"tag": "v", "message": "m", "nav_ids": navs, "node_ids": docs})
	}

	one, one2 := files.upload(env.kbA, "one"), files.upload(env.kbA, "one2")
	two, two2, held := files.upload(env.kbA, "two"), files.upload(env.kbA, "two2"), files.upload(env.kbA, "held")
	doc1, doc2, docN := create(member, "A", pictures(one)), create(token, "A", pictures(two)), create(member, "N", pictures(held))
	files.wantDraft("created", doc1, one)
	files.wantDraft("created with an API token", doc2, two)
	files.wantDraft("created in the new nav", docN, held)

	// refused as a whole: the nav of docN is not ticked
	if r := release([]string{nav["A"]}, doc1, doc2, docN); r.Success || !strings.Contains(r.Message, "「N」") {
		t.Fatalf("want a refusal: %s", r.Body)
	}
	if n := files.published(doc1, doc2, docN); n != 0 {
		t.Fatalf("a refused release registered %d files as published", n)
	}
	ok(release([]string{nav["A"]}, doc1, doc2))
	files.wantSite("nav not ticked", env.kbA, one, two)
	if n := files.published(docN); n != 0 {
		t.Fatalf("%d files of an unreleased nav are registered as published", n)
	}

	// only the ticked document is published anew
	save(member, doc1, one2)
	save(token, doc2, two, two2)
	files.wantDraft("saved", doc1, one2)
	files.wantDraft("saved with an API token", doc2, two, two2)
	ok(release([]string{}, doc1))
	files.wantSite("the other document not ticked", env.kbA, one2, two)
	// who wrote the draft with the token is the member it belongs to
	save(env.jwt(roleFull), doc2, two2)
	var records []domain.NodeDraftSnapshotListItem
	env.must(json.Unmarshal(ok(env.doBearer(member, http.MethodGet, "/api/v1/node/draft/snapshot/list?kb_id="+env.kbA+"&node_id="+doc2, "")), &records))
	if len(records) != 2 || records[0].EditorID != env.users[roleDoc] || records[0].OperatorID != env.users[roleFull] || records[0].EditedAt == nil ||
		records[0].ContentSource != domain.NodeDraftSourceAdmin || records[1].ContentSource != domain.NodeDraftSourceImport {
		t.Fatalf("draft records %+v", records)
	}
	files.wantDraft("saved by another member", doc2, two2)

	// back to an earlier draft, and to an earlier published version: the
	// draft has its files again, the site changes with the next release
	ok(call(member, http.MethodPost, "/api/v1/node/draft/snapshot/restore", map[string]any{"node_id": doc2, "snapshot_id": records[0].ID, "base_version": version(doc2)}))
	files.wantDraft("draft restored", doc2, two, two2)
	var first domain.NodeRelease
	env.must(env.db.Where("node_id = ?", doc1).Order("updated_at").First(&first).Error)
	ok(call(member, http.MethodPost, "/api/v1/node/draft/release/restore", map[string]any{"node_id": doc1, "release_id": first.ID, "base_version": version(doc1)}))
	files.wantDraft("version restored", doc1, one)
	files.wantSite("restored, not released", env.kbA, one2, two)
	ok(release([]string{}, doc1))
	files.wantSite("restored version released", env.kbA, one, two)

	// moved into the nav that is not on the site: stays there as it is
	env.must(env.db.Model(&domain.Node{}).Where("id = ?", doc2).Update("nav_id", nav["N"]).Error)
	if r := release([]string{}, doc2); r.Success {
		t.Fatalf("published into an unreleased nav: %s", r.Body)
	}
	ok(release([]string{}))
	files.wantSite("moved into the new nav", env.kbA, one, two)
	ok(release([]string{nav["N"]}, doc2, docN))
	files.wantSite("nav ticked", env.kbA, one, two, two2, held)
}

// The files of a document that MCP writes: registered with every draft it
// saves or restores, and never with a write that was refused. The key works
// for one knowledge base, so a file of another one stays there, whatever
// its owner may do.
func TestIntegrationMCPServiceFiles(t *testing.T) {
	env := newSvcEnv(t)
	files := newAttachments(env.deptEnv)
	env.must(env.db.Create(&domain.KBUsers{KBId: env.kbB, UserId: env.users[roleDoc], Perm: consts.UserKBPermissionFullControl}).Error)
	tok := env.mustCreate(roleDoc, env.kbA, consts.UserKBPermissionDocManage).Token
	a, b, c, foreign := files.upload(env.kbA, "a"), files.upload(env.kbA, "b"), files.upload(env.kbA, "c"), files.upload(env.kbB, "foreign")
	link := func(key string) string { return "![图](/static-file/" + key + ")\n" }

	id := env.ok(tok, "create_doc", map[string]any{"title": "带图的文档", "nav_id": env.navA, "content": "# 标题\n\n" + link(a)}).str("id")
	files.wantDraft("create_doc", id, a)
	first := env.version(id)
	env.ok(tok, "update_doc", map[string]any{"doc_id": id, "base_version": first, "edits": []map[string]string{{"old_text": a, "new_text": b}}})
	files.wantDraft("update_doc, a part", id, b)
	env.refused(tok, "update_doc", map[string]any{"doc_id": id, "base_version": first, "content": link(c)}, domain.MCPAuditReasonConflict)
	files.wantDraft("update_doc refused", id, b)
	env.ok(tok, "update_doc", map[string]any{"doc_id": id, "base_version": env.version(id), "title": "只改标题"})
	files.wantDraft("update_doc, only the title", id, b)
	env.ok(tok, "update_doc", map[string]any{"doc_id": id, "base_version": env.version(id), "content": link(c) + link(foreign)})
	files.wantDraft("update_doc, all of it", id, c, foreign)
	for key, want := range map[string]bool{c: true, foreign: false} {
		own, err := files.repo.GetOwnership(context.Background(), key)
		env.must(err)
		if own.BelongsTo(env.kbA) != want {
			t.Fatalf("%s belongs to the knowledge base: %v, want %v", files.names[key], !want, want)
		}
	}

	// the first draft again, from its record
	items := env.ok(tok, "list_drafts", map[string]any{"doc_id": id}).JSON["items"].([]any)
	record := items[len(items)-1].(map[string]any)
	if record["version"] != first || record["content_source"] != string(domain.NodeDraftSourceMCP) || record["edited_at"] == nil {
		t.Fatalf("first draft record %v", record)
	}
	env.ok(tok, "restore_draft", map[string]any{"doc_id": id, "draft_id": record["draft_id"], "base_version": env.version(id)})
	files.wantDraft("restore_draft", id, a)
	env.ok(tok, "move_doc", map[string]any{"doc_id": id, "parent_id": ""})
	files.wantDraft("move_doc", id, a)
	if n := files.published(id); n != 0 {
		t.Fatalf("%d files of a draft are registered as published", n)
	}
}
