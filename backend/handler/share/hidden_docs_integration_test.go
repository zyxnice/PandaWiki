//go:build integration

package share

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"github.com/chaitin/panda-wiki/domain"
	cacherepo "github.com/chaitin/panda-wiki/repo/cache"
	mqrepo "github.com/chaitin/panda-wiki/repo/mq"
	pgrepo "github.com/chaitin/panda-wiki/repo/pg"
	"github.com/chaitin/panda-wiki/usecase"
)

// different in every answer: the trace id of an error, and the id and time of
// an answer of the question-answering API
var perAnswer = regexp.MustCompile(`trace_id: [0-9a-f-]+|"id":"chatcmpl-[0-9a-f]+"|"created":\d+`)

// answerText is everything a client can see of an answer that could tell
// it something.
func answerText(rec *httptest.ResponseRecorder) string {
	return fmt.Sprintf("%d %v %s", rec.Code, rec.Header(), perAnswer.ReplaceAllString(rec.Body.String(), ""))
}

// request asks for the file key like a browser of who on the site of kb.
func (env *fileEnv) request(kb *domain.KnowledgeBase, who, method, key string, header http.Header) string {
	env.t.Helper()
	req := httptest.NewRequest(method, "/static-file/"+key, nil)
	req.Header = header.Clone()
	req.Header.Set("X-KB-ID", kb.ID)
	for _, c := range env.cookies[who] {
		req.AddCookie(c)
	}
	rec := httptest.NewRecorder()
	env.e.ServeHTTP(rec, req)
	return answerText(rec)
}

// wantLikeMissing checks that who gets the same answer for key as for a file
// that never existed, however it is asked for.
func (env *fileEnv) wantLikeMissing(what string, kb *domain.KnowledgeBase, who, key string) {
	env.t.Helper()
	missing := kb.ID + "/" + uuid.NewString() + ".png"
	for _, method := range []string{http.MethodGet, http.MethodHead} {
		for name, header := range map[string]http.Header{
			"plain": {}, "part": {"Range": {"bytes=0-3"}}, "impossible part": {"Range": {"bytes=999-"}},
			"cached": {"If-None-Match": {`"etag"`}}, "cached by time": {"If-Modified-Since": {time.Now().UTC().Format(http.TimeFormat)}},
		} {
			got, want := env.request(kb, who, method, key, header), env.request(kb, who, method, missing, header)
			if got != want || !strings.HasPrefix(want, "404 ") {
				env.t.Errorf("%s, %q, %s %s: %s\nwant what a missing file gets: %s", what, who, method, name, got, want)
			}
		}
	}
}

// What a release leaves out, a nav or the new draft of a document, stays
// closed with its pictures, exactly as if the files did not exist; what the
// site shows keeps its own.
func TestIntegrationFileAccessReleaseNavs(t *testing.T) {
	env := newFileEnv(t)
	kb := env.k1
	nav := &domain.Nav{ID: uuid.NewString(), KbID: kb.ID, Name: "没弄好的栏目", CreatedAt: time.Now(), UpdatedAt: time.Now()}
	env.must(pgrepo.NewNavRepository(env.db, env.logger).Create(env.ctx, nav, nil))
	id, err := env.nodes.Create(env.ctx, &domain.CreateNodeReq{KBID: kb.ID, NavId: nav.ID, Type: domain.NodeTypeDocument, Name: mk(env.tag, "N", "title"), MaxNode: 1 << 20}, env.users[consoleDoc])
	env.must(err)
	env.node["N"] = id
	t.Cleanup(func() { env.db.Exec("DELETE FROM node_acl_inherits WHERE node_id = ?", id) })
	// release is what the publish dialog does
	release := func(ticked []string, labels ...string) error {
		t.Helper()
		ids := make([]string, len(labels))
		for i, l := range labels {
			ids[i] = env.node[l]
		}
		if err := env.kbs.CheckReleaseNavs(env.ctx, kb.ID, ticked, ids); err != nil {
			return err
		}
		_, err := env.nodes.CreateNodeReleases(env.ctx, kb.ID, env.users[consoleDoc], ids)
		env.must(err)
		env.must(env.kbs.CreateKBReleaseWithNavs(env.ctx, &domain.KBRelease{ID: uuid.NewString(), KBID: kb.ID, Tag: "v", Message: "m", CreatedAt: time.Now()}, ticked))
		return nil
	}
	// refusals are reused for 2 seconds
	settle := func() { time.Sleep(2500 * time.Millisecond) }

	onD, laterD, onFD, onN := env.file(kb), env.file(kb), env.file(kb), env.file(kb)
	env.draft(kb, "D", onD)
	env.draft(kb, "FD", onFD)
	env.draft(kb, "N", onN)
	env.mode(kb, domain.FileAccessEnforce)
	manager := env.openConsole(consoleDoc)
	env.must(release([]string{}, "D", "FD"))
	check := func(what string, open, closed []string) {
		t.Helper()
		settle()
		for _, key := range open {
			env.want(what, kb, "yi", key, true)
			env.want(what, nil, manager, key, true)
		}
		for _, key := range closed {
			for _, who := range []string{"yi", "jia", ""} {
				env.wantLikeMissing(what, kb, who, key)
			}
			env.want(what, nil, manager, key, true)
		}
	}
	check("nav not ticked", []string{onD, onFD}, []string{onN})

	env.draft(kb, "D", laterD)
	env.must(release([]string{}, "FD"))
	check("document not ticked", []string{onD, onFD}, []string{laterD, onN})

	var refused *domain.ReleaseNavError
	if err := release([]string{}, "N"); !errors.As(err, &refused) {
		t.Fatalf("a document of an unreleased nav published: %v", err)
	}
	// published, but its release failed halfway; the next one leaves the
	// nav out again
	_, err = env.nodes.CreateNodeReleases(env.ctx, kb.ID, env.users[consoleDoc], []string{id})
	env.must(err)
	check("release failed halfway", []string{onD, onFD}, []string{laterD, onN})
	env.must(release([]string{}, "FD"))
	check("left out again", []string{onD, onFD}, []string{laterD, onN})
	env.node["missing"] = uuid.NewString()
	comment := func(label string) string { return perAnswer.ReplaceAllString(env.comment(kb, "yi", label), "") }
	if msg, missing := comment("N"), comment("missing"); msg == "" || msg != missing {
		t.Errorf("comment on a document of an unreleased nav: %q, on a missing one: %q", msg, missing)
	}

	// D moves into the new nav: on the site it stays where and as it is
	env.must(env.db.Model(&domain.Node{}).Where("id = ?", env.node["D"]).Update("nav_id", nav.ID).Error)
	env.must(release([]string{}))
	check("moved into the unreleased nav", []string{onD, onFD}, []string{laterD, onN})

	env.must(release([]string{nav.ID}, "D", "N"))
	env.eventually("replaced", kb, "yi", onD, false, 13*time.Second)
	check("nav ticked", []string{laterD, onFD, onN}, []string{onD})
}

// Neither the files of a document, nor its comments, nor the
// question-answering API tell a document the asker may not even know about
// from one that does not exist.
func TestIntegrationHiddenLooksMissing(t *testing.T) {
	env := newFileEnv(t)
	kb := env.k1
	// closed for everybody, for other groups only, for no group at all
	hidden := []string{"C", "R", "BE", "P"}
	files := map[string]string{}
	for _, l := range hidden {
		files[l] = env.file(kb)
		env.draft(kb, l, files[l])
	}
	env.publish(kb, hidden...)
	env.node["missing"] = uuid.NewString()

	detail := func(who, label string) string {
		return answerText(env.do(http.MethodGet, "/share/v1/node/detail?id="+env.node[label], kb.ID, who, ""))
	}
	comments := func(who, label string) string {
		return answerText(env.do(http.MethodGet, "/share/v1/comment/list?id="+env.node[label], kb.ID, who, ""))
	}
	own, foreign := env.upload(kb, "yi"), env.upload(kb, "jia")
	var before int64
	env.must(env.db.Model(&domain.FileRef{}).Where("kb_id = ? AND ref_type = ?", kb.ID, domain.FileRefComment).Count(&before).Error)
	for _, mode := range fileModes {
		env.mode(kb, mode)
		for _, l := range hidden {
			if got, want := detail("yi", l), detail("yi", "missing"); got != want {
				t.Errorf("%s, %s: %s, missing: %s", mode, l, got, want)
			}
			if got, want := comments("yi", l), comments("yi", "missing"); got != want {
				t.Errorf("%s, comments of %s: %s, missing: %s", mode, l, got, want)
			}
			for what, pics := range map[string][]string{
				"no picture": nil, "the own picture": {own}, "somebody else's picture": {foreign}, "a picture of the document": {files[l]},
			} {
				paths := make([]string, len(pics))
				for i, p := range pics {
					paths[i] = "/static-file/" + p
				}
				got, want := env.comment(kb, "yi", l, paths...), env.comment(kb, "yi", "missing", paths...)
				if got == "" || perAnswer.ReplaceAllString(got, "") != perAnswer.ReplaceAllString(want, "") {
					t.Errorf("%s, comment on %s with %s: %q, missing: %q", mode, l, what, got, want)
				}
			}
			if mode == domain.FileAccessEnforce {
				env.wantLikeMissing("file of "+l, kb, "yi", files[l])
				env.wantLikeMissing("file of "+l, kb, "", files[l])
			}
		}
	}
	var after int64
	env.must(env.db.Model(&domain.FileRef{}).Where("kb_id = ? AND ref_type = ?", kb.ID, domain.FileRefComment).Count(&after).Error)
	if after != before {
		t.Errorf("refused comments registered %d files", after-before)
	}

	// the retrieval index may be behind the permissions: what it returns of
	// a hidden document counts as nothing found
	key := env.enableBot(kb)
	env.llm.answer("没有找到相关内容")
	env.rag.mu.Lock()
	env.rag.stale = true
	env.rag.mu.Unlock()
	for _, stream := range []bool{false, true} {
		for _, l := range hidden {
			question := fmt.Sprintf(`{"model":"m","stream":%t,"messages":[{"role":"user","content":"%s 里写了什么？/node/%s /static-file/%s"}]}`,
				stream, mk(env.tag, l, "title"), env.node[l], files[l])
			ask := func(label string) (answer, prompt string) {
				t.Helper()
				env.rag.retrieveOnly(env.node[label])
				calls := env.llm.count()
				rec := env.complete(kb.ID, key, question)
				env.waitIdle()
				if rec.Code != http.StatusOK || env.llm.count() != calls+1 {
					t.Fatalf("%d %s", rec.Code, rec.Body)
				}
				return answerText(rec), env.llm.last()
			}
			got, prompt := ask(l)
			want, wantPrompt := ask("missing")
			if got != want {
				t.Errorf("stream %t, asked about %s: %s\nmissing: %s", stream, l, got, want)
			}
			if prompt != wantPrompt {
				t.Errorf("stream %t, prompt about %s:\n%s\nmissing:\n%s", stream, l, prompt, wantPrompt)
			}
			env.assertNone("answer", got, l)
			if strings.Contains(prompt, mk(env.tag, l, "content")) {
				t.Errorf("the prompt has the body of %s", l)
			}
		}
	}
	// the premise: a document open to everybody is found this way
	env.rag.retrieveOnly(env.node["D"])
	if env.complete(kb.ID, key, askHi); !strings.Contains(env.llm.last(), mk(env.tag, "D", "content")) {
		t.Error("an open document is not used for an answer")
	}
}

// vectorQueue is a message queue that keeps what is sent to index documents.
type vectorQueue struct {
	requests []domain.NodeReleaseVectorRequest
}

func (q *vectorQueue) Produce(_ context.Context, _, _ string, value []byte) error {
	var r domain.NodeReleaseVectorRequest
	if err := json.Unmarshal(value, &r); err != nil {
		return err
	}
	q.requests = append(q.requests, r)
	return nil
}

// A release that fails halfway leaves the version made of a new document in
// the retrieval index, but the document is in no release: until one has it,
// neither answers nor search results use it, exactly as if it did not
// exist, and earlier answers built on it are hidden.
func TestIntegrationHalfReleasedNotAnswered(t *testing.T) {
	env := newFileEnv(t)
	kb := env.k1
	nav := &domain.Nav{ID: uuid.NewString(), KbID: kb.ID, Name: "没弄好的栏目", CreatedAt: time.Now(), UpdatedAt: time.Now()}
	env.must(pgrepo.NewNavRepository(env.db, env.logger).Create(env.ctx, nav, nil))
	id, err := env.nodes.Create(env.ctx, &domain.CreateNodeReq{KBID: kb.ID, NavId: nav.ID, Type: domain.NodeTypeDocument, Name: mk(env.tag, "N", "title"), MaxNode: 1 << 20}, env.users[consoleDoc])
	env.must(err)
	env.node["N"], env.node["missing"] = id, uuid.NewString()
	t.Cleanup(func() { env.db.Exec("DELETE FROM node_acl_inherits WHERE node_id = ?", id) })
	env.must(env.db.Model(&domain.Node{}).Where("id = ?", id).Update("permissions", perms(pOpen, pOpen, pOpen)).Error)
	env.draft(kb, "N")

	// writing the release fails when the new version is on its way to the
	// index
	queue := &vectorQueue{}
	kbUC, err := usecase.NewKnowledgeBaseUsecase(env.kbs, env.nodes, pgrepo.NewNavRepository(env.db, env.logger), mqrepo.NewRAGRepository(queue),
		pgrepo.NewUserRepository(env.db, env.logger), env.rag, cacherepo.NewKBRepo(env.rdb), env.logger, env.cfg)
	env.must(err)
	release := func(ticked []string, nodeIDs ...string) error {
		_, err := kbUC.CreateKBRelease(env.ctx, &domain.CreateKBReleaseReq{KBID: kb.ID, Message: "m", Tag: "v", NodeIDs: nodeIDs, NavIDs: ticked}, env.users[consoleDoc])
		return err
	}
	const hook = "it:broken_release"
	broken := errors.New("the database is gone")
	env.must(env.db.Callback().Create().Before("gorm:create").Register(hook, func(tx *gorm.DB) {
		if tx.Statement.Table == "kb_releases" {
			_ = tx.AddError(broken)
		}
	}))
	err = release([]string{nav.ID}, id)
	env.must(env.db.Callback().Create().Remove(hook))
	if !errors.Is(err, broken) || len(queue.requests) != 1 {
		t.Fatalf("release: %v, %d documents to index", err, len(queue.requests))
	}
	// what the consumer does with it
	docID := "doc-" + id
	env.must(env.nodes.UpdateNodeReleaseDocID(env.ctx, queue.requests[0].NodeReleaseID, docID))
	env.must(env.nodes.UpdateNodeDocID(env.ctx, id, docID))
	env.rag.mu.Lock()
	env.rag.docs[kb.DatasetID] = append(env.rag.docs[kb.DatasetID], &domain.NodeContentChunk{
		ID: uuid.NewString(), KBID: kb.ID, DocID: docID, Name: mk(env.tag, "N", "title"), Content: mk(env.tag, "N", "content")})
	env.rag.mu.Unlock()

	// an answer built on it by a version that did not check this
	const oldAnswer = "用了半途失败文档的旧回答"
	env.llm.answer(oldAnswer)
	env.rag.retrieveOnly(env.node["missing"])
	req := &domain.ChatRequest{KBID: kb.ID, AppType: domain.AppTypeWeb, Message: "q", RemoteIP: "203.0.113.7"}
	req.Info.UserInfo.AuthUserID = env.auth["yi"]
	conversation := eventOf(env.chat(req), "conversation_id")
	env.waitIdle()
	sources := env.db.Exec("UPDATE conversation_message_sources SET node_id = ?, title_shown = ? WHERE message_id IN (SELECT id FROM conversation_messages WHERE conversation_id = ?)", id, true, conversation)
	env.must(sources.Error)
	if sources.RowsAffected != 1 {
		t.Fatalf("%d sources of the old answer", sources.RowsAffected)
	}

	key := env.enableBot(kb)
	env.llm.answer("没有找到相关内容")
	// what the client gets from, and what goes into, every way to ask
	asked := map[string]func() string{
		"answer": func() string {
			calls := env.llm.count()
			rec := env.complete(kb.ID, key, askHi)
			env.waitIdle()
			if rec.Code != http.StatusOK || env.llm.count() != calls+1 {
				t.Fatalf("%d %s", rec.Code, rec.Body)
			}
			return answerText(rec) + env.llm.last()
		},
		"search": func() string {
			resp, err := env.chatUC.Search(env.ctx, &domain.ChatSearchReq{KBID: kb.ID, Message: "q", AuthUserID: env.auth["yi"]})
			env.must(err)
			return fmt.Sprintf("%+v", resp.NodeResult)
		},
		"documents only": func() string {
			events, err := env.chatUC.ChatRagOnly(env.ctx, &domain.ChatRagOnlyRequest{KBID: kb.ID, AppType: domain.AppTypeWeb, Message: "q", UserInfo: domain.UserInfo{AuthUserID: env.auth["yi"]}})
			env.must(err)
			out := ""
			for e := range events {
				out += e.Type + ":" + e.Content + "\n"
			}
			return out
		},
	}
	check := func(what string, released bool) {
		t.Helper()
		history := env.do(http.MethodGet, "/share/v1/conversation/detail?id="+conversation, kb.ID, "yi", "").Body.String()
		if strings.Contains(history, oldAnswer) != released || strings.Contains(history, domain.UnavailableAnswerContent) == released {
			t.Errorf("%s, the old answer: %s", what, history)
		}
		for name, ask := range asked {
			env.rag.retrieveOnly(id)
			got := ask()
			env.rag.retrieveOnly(env.node["missing"])
			missing := ask()
			if !released && got != missing {
				t.Errorf("%s, %s: %s\nmissing: %s", what, name, got, missing)
			}
			if released && !strings.Contains(got, mk(env.tag, "N", "title")) {
				t.Errorf("%s, %s: the document is not used: %s", what, name, got)
			}
		}
	}
	check("release failed halfway", false)
	env.must(release([]string{}))
	check("left out again", false)
	env.must(release([]string{nav.ID}))
	check("released", true)
}
