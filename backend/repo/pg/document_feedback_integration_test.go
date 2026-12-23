//go:build integration

package pg

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/chaitin/panda-wiki/domain"
	"github.com/chaitin/panda-wiki/log"
)

// Readers' feedback on documents: stored as typed, listed newest first per
// knowledge base or document (also after the document was deleted), deleted
// only within the knowledge base, all of a batch or nothing.
func TestIntegrationDocumentFeedback(t *testing.T) {
	ctx := context.Background()
	db := newIntegrationDB(t)
	repo := NewDocumentFeedbackRepository(db, &log.Logger{Logger: slog.Default()})
	kbA, kbB := uuid.NewString(), uuid.NewString()
	doc, gone, docB := uuid.NewString(), uuid.NewString(), uuid.NewString()
	t.Cleanup(func() {
		db.Where("kb_id IN ?", []string{kbA, kbB}).Delete(&domain.DocumentFeedback{})
		db.Where("kb_id IN ?", []string{kbA, kbB}).Delete(&domain.Node{})
	})
	for id, kb := range map[string]string{doc: kbA, docB: kbB} {
		must(t, db.Create(&domain.Node{ID: id, KBID: kb, Name: "文档 " + kb, Type: domain.NodeTypeDocument, EditTime: time.Now()}).Error)
	}
	text := "<script>alert(1)</script>\n第二行 😀 " + strings.Repeat("长", 900)
	add := func(kb, node, content string) int64 {
		f := &domain.DocumentFeedback{KbID: kb, NodeID: node, Content: content, CorrectionSuggestion: "改成 3",
			Info: domain.DocumentFeedbackInfo{AuthUserID: 7, RemoteIP: "203.0.113.7", NodeName: "提交时标题"}, CreatedAt: time.Now()}
		must(t, repo.CreateDocumentFeedback(ctx, f))
		if f.ID == 0 {
			t.Fatal("no id")
		}
		return f.ID
	}
	f1 := add(kbA, doc, text)
	f2 := add(kbA, gone, "已删除文档的反馈")
	f3 := add(kbA, doc, "看不懂")
	fb := add(kbB, docB, "B")
	// a row that names a document of another knowledge base does not show its title
	f4 := add(kbA, docB, "x")

	list := func(kb, node string, page, size int) ([]*domain.DocumentFeedbackListItem, int64) {
		t.Helper()
		items, total, err := repo.ListDocumentFeedbacks(ctx, &domain.DocumentFeedbackListReq{KbID: kb, NodeID: node, Pager: domain.Pager{Page: page, PageSize: size}})
		must(t, err)
		return items, total
	}
	ids := func(items []*domain.DocumentFeedbackListItem) string {
		var out []int64
		for _, i := range items {
			out = append(out, i.ID)
		}
		return fmt.Sprint(out)
	}

	items, total := list(kbA, "", 1, 10)
	if total != 4 || ids(items) != fmt.Sprint([]int64{f4, f3, f2, f1}) {
		t.Fatalf("list: %d %s", total, ids(items))
	}
	if i := items[3]; i.Content != text || i.CorrectionSuggestion != "改成 3" || i.NodeName != "文档 "+kbA || i.NodeDeleted ||
		i.Info.AuthUserID != 7 || i.Info.RemoteIP != "203.0.113.7" || time.Since(i.CreatedAt).Abs() > time.Minute {
		t.Fatalf("stored feedback: %+v", i)
	}
	if i := items[2]; !i.NodeDeleted || i.NodeName != "" || i.Info.NodeName != "提交时标题" {
		t.Fatalf("feedback on a deleted document: %+v", i)
	}
	if i := items[0]; !i.NodeDeleted || i.NodeName != "" {
		t.Fatalf("another knowledge base's title is shown: %+v", i)
	}
	// pages
	if items, total := list(kbA, "", 2, 3); total != 4 || ids(items) != fmt.Sprint([]int64{f1}) {
		t.Fatalf("page 2: %d %s", total, ids(items))
	}
	// one document
	if items, total := list(kbA, doc, 1, 10); total != 2 || ids(items) != fmt.Sprint([]int64{f3, f1}) {
		t.Fatalf("one document: %d %s", total, ids(items))
	}
	if items, total := list(kbA, gone, 1, 10); total != 1 || ids(items) != fmt.Sprint([]int64{f2}) {
		t.Fatalf("one deleted document: %d %s", total, ids(items))
	}
	if _, total := list(kbB, doc, 1, 10); total != 0 {
		t.Fatalf("B lists %d of A's feedback", total)
	}

	// delete: nothing when one is of another knowledge base or missing
	for name, batch := range map[string][]int64{"other knowledge base": {f1, fb}, "missing": {f1, fb + 1000000}} {
		if err := repo.DeleteDocumentFeedbacks(ctx, kbA, batch); !errors.Is(err, domain.ErrDocumentFeedbackNotInKB) {
			t.Fatalf("%s: %v", name, err)
		}
		if _, total := list(kbA, "", 1, 10); total != 4 {
			t.Fatalf("%s: a refused batch deleted something", name)
		}
		if _, total := list(kbB, "", 1, 10); total != 1 {
			t.Fatalf("%s: B's feedback deleted", name)
		}
	}
	must(t, repo.DeleteDocumentFeedbacks(ctx, kbA, []int64{f1, f2, f1}))
	if items, total := list(kbA, "", 1, 10); total != 2 || ids(items) != fmt.Sprint([]int64{f4, f3}) {
		t.Fatalf("after delete: %d %s", total, ids(items))
	}
}
