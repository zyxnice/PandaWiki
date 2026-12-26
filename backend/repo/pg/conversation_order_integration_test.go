//go:build integration

package pg

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/cloudwego/eino/schema"
	"github.com/google/uuid"

	"github.com/chaitin/panda-wiki/domain"
)

// Messages saved at the same time (rows of before the times gorm fills in
// were stored to the microsecond on MySQL): a question is read back before
// its answer, and the feedback list shows the question the answer records.
func TestIntegrationConversationMessagesSameTime(t *testing.T) {
	e := newITEnv(t)
	ctx := e.ctx
	convs := NewConversationRepository(e.db, e.logger)
	apps := NewAppRepository(e.db, e.logger)
	kbID := uuid.NewString()
	must(t, e.db.Create(&domain.KnowledgeBase{ID: kbID, Name: e.id("same-time"), DatasetID: e.id("ds")}).Error)
	t.Cleanup(func() {
		for _, m := range []any{&domain.App{}, &domain.Conversation{}, &domain.ConversationMessage{}} {
			e.db.Where("kb_id = ?", kbID).Delete(m)
		}
		e.db.Where("id = ?", kbID).Delete(&domain.KnowledgeBase{})
	})
	web := mustRet[*domain.App](t)(apps.GetOrCreateAppByKBIDAndType(ctx, kbID, domain.AppTypeWeb))
	conv := &domain.Conversation{ID: uuid.NewString(), Nonce: "n", KBID: kbID, AppID: web.ID, Subject: "s", CreatedAt: time.Now()}
	must(t, convs.CreateConversation(ctx, conv))

	at := time.Now().Add(-time.Minute).Truncate(time.Second)
	save := func(id string, role schema.RoleType, content, parent string, created time.Time) *domain.ConversationMessage {
		m := &domain.ConversationMessage{ID: id, ConversationID: conv.ID, AppID: web.ID, KBID: kbID, Role: role, Content: content, ParentID: parent, CreatedAt: created}
		must(t, e.db.Create(m).Error)
		return m
	}
	// ids sort answer first (ids are random UUIDs: either way round happens)
	q1 := save("z-"+e.tag+"-q1", schema.User, "第一个问题", "", at)
	a1 := save("a-"+e.tag+"-a1", schema.Assistant, "第一个回答", q1.ID, at)
	q2 := save("z-"+e.tag+"-q2", schema.User, "第二个问题", "", at.Add(time.Second))
	a2 := save("a-"+e.tag+"-a2", schema.Assistant, "第二个回答", q2.ID, at.Add(time.Second))
	// an answer of an older version records no question: the one before it
	q3 := save("z-"+e.tag+"-q3", schema.User, "第三个问题", "", at.Add(2*time.Second))
	a3 := save("a-"+e.tag+"-a3", schema.Assistant, "第三个回答", "", at.Add(3*time.Second))

	msgs := mustRet[[]*domain.ConversationMessage](t)(convs.GetConversationMessagesByID(ctx, conv.ID))
	var got []string
	for _, m := range msgs {
		got = append(got, m.ID)
	}
	if want := []string{q1.ID, a1.ID, q2.ID, a2.ID, q3.ID, a3.ID}; strings.Join(got, " ") != strings.Join(want, " ") {
		t.Fatalf("order %v, want %v", got, want)
	}

	for _, a := range []*domain.ConversationMessage{a1, a2, a3} {
		must(t, convs.UpdateMessageFeedback(ctx, &domain.FeedbackRequest{ConversationId: conv.ID, MessageId: a.ID, Score: domain.DisLike, FeedbackContent: "x"}))
	}
	_, items, err := convs.GetMessageFeedBackList(ctx, &domain.MessageListReq{KBID: kbID, Pager: domain.Pager{Page: 1, PageSize: 10}})
	must(t, err)
	questions := map[string]string{}
	for _, it := range items {
		questions[it.ID] = it.Question
	}
	for answer, question := range map[string]string{a1.ID: q1.Content, a2.ID: q2.Content, a3.ID: q3.Content} {
		if questions[answer] != question {
			t.Errorf("feedback on %s: question %q, want %q (%v)", answer, questions[answer], question, questions)
		}
	}
}

// Times gorm fills in keep the microseconds of the columns (MySQL's driver
// rounds them to milliseconds by default).
func TestIntegrationAutoTimesKeepMicroseconds(t *testing.T) {
	e := newITEnv(t)
	kbID := uuid.NewString()
	t.Cleanup(func() { e.db.Where("kb_id = ?", kbID).Delete(&domain.ConversationMessage{}) })
	sub := 0
	for i := 0; i < 20; i++ {
		m := &domain.ConversationMessage{ID: uuid.NewString(), ConversationID: "c-" + e.tag, KBID: kbID, Role: schema.User, Content: "x"}
		must(t, e.db.Create(m).Error)
		var back domain.ConversationMessage
		must(t, e.db.Where("id = ?", m.ID).First(&back).Error)
		// on MySQL gorm fills them in to the microsecond, as stored; on
		// PostgreSQL to the clock's precision (nanoseconds on Linux), and
		// the driver sends whole microseconds (the rest is cut off)
		if !back.CreatedAt.Equal(m.CreatedAt.Truncate(time.Microsecond)) {
			t.Fatalf("saved %s, read back %s", m.CreatedAt.Format(time.RFC3339Nano), back.CreatedAt.Format(time.RFC3339Nano))
		}
		if back.CreatedAt.Nanosecond()%int(time.Millisecond) != 0 {
			sub++
		}
	}
	if sub == 0 {
		t.Fatal("every time filled in is a whole millisecond")
	}
}

// Paged admin lists of rows saved at the same time: every row on exactly
// one page (PostgreSQL's top-N sort returns ties in another order for each
// OFFSET; MySQL 5.7 has not been seen to).
func TestIntegrationPagedListsSameTime(t *testing.T) {
	e := newITEnv(t)
	ctx := e.ctx
	convs := NewConversationRepository(e.db, e.logger)
	comments := NewCommentRepository(e.db, e.logger)
	apps := NewAppRepository(e.db, e.logger)
	kbRepo := NewKnowledgeBaseRepository(e.db, nil, e.logger, nil)
	kbID := uuid.NewString()
	must(t, e.db.Create(&domain.KnowledgeBase{ID: kbID, Name: e.id("paged"), DatasetID: e.id("ds")}).Error)
	t.Cleanup(func() {
		for _, m := range []any{&domain.App{}, &domain.Conversation{}, &domain.ConversationMessage{}, &domain.Comment{}, &domain.KBRelease{}} {
			e.db.Where("kb_id = ?", kbID).Delete(m)
		}
		e.db.Where("id = ?", kbID).Delete(&domain.KnowledgeBase{})
	})
	web := mustRet[*domain.App](t)(apps.GetOrCreateAppByKBIDAndType(ctx, kbID, domain.AppTypeWeb))
	const n, size = 40, 3
	at := time.Now().Add(-time.Minute).Truncate(time.Second)
	want := map[string][]string{}
	for i := 0; i < n; i++ {
		conv := &domain.Conversation{ID: uuid.NewString(), Nonce: "n", KBID: kbID, AppID: web.ID, Subject: fmt.Sprint(i), CreatedAt: at}
		must(t, e.db.Create(conv).Error)
		want["conversations"] = append(want["conversations"], conv.ID)
		q := &domain.ConversationMessage{ID: uuid.NewString(), ConversationID: conv.ID, AppID: web.ID, KBID: kbID, Role: schema.User, Content: "q", CreatedAt: at}
		a := &domain.ConversationMessage{ID: uuid.NewString(), ConversationID: conv.ID, AppID: web.ID, KBID: kbID, Role: schema.Assistant, Content: "a", ParentID: q.ID, CreatedAt: at,
			Info: domain.FeedBackInfo{Score: domain.Like}}
		must(t, e.db.Create(q).Error)
		must(t, e.db.Create(a).Error)
		want["feedback"] = append(want["feedback"], a.ID)
		c := &domain.Comment{ID: uuid.NewString(), KbID: kbID, NodeID: "n-" + e.tag, Content: "c", CreatedAt: at}
		must(t, e.db.Create(c).Error)
		want["comments"] = append(want["comments"], c.ID)
		r := &domain.KBRelease{ID: uuid.NewString(), KBID: kbID, Tag: fmt.Sprint(i), Message: "m", CreatedAt: at}
		must(t, e.db.Create(r).Error)
		want["releases"] = append(want["releases"], r.ID)
	}
	pager := func(page int) domain.Pager { return domain.Pager{Page: page, PageSize: size} }
	list := map[string]func(page int) []string{
		"conversations": func(page int) []string {
			items, _, err := convs.GetConversationList(ctx, &domain.ConversationListReq{KBID: kbID, Pager: pager(page)})
			must(t, err)
			var ids []string
			for _, it := range items {
				ids = append(ids, it.ID)
			}
			return ids
		},
		"feedback": func(page int) []string {
			_, items, err := convs.GetMessageFeedBackList(ctx, &domain.MessageListReq{KBID: kbID, Pager: pager(page)})
			must(t, err)
			var ids []string
			for _, it := range items {
				ids = append(ids, it.ID)
			}
			return ids
		},
		"comments": func(page int) []string {
			items, _, err := comments.GetCommentListByKbID(ctx, &domain.CommentListReq{KbID: kbID, Pager: pager(page)}, 0)
			must(t, err)
			var ids []string
			for _, it := range items {
				ids = append(ids, it.ID)
			}
			return ids
		},
		"releases": func(page int) []string {
			_, items, err := kbRepo.GetKBReleaseList(ctx, kbID, (page-1)*size, size)
			must(t, err)
			var ids []string
			for _, it := range items {
				ids = append(ids, it.ID)
			}
			return ids
		},
	}
	for name, read := range list {
		seen := map[string]int{}
		for page := 1; page <= (n+size-1)/size; page++ {
			for _, id := range read(page) {
				seen[id]++
			}
		}
		for _, id := range want[name] {
			if seen[id] != 1 {
				t.Errorf("%s: %s on %d pages", name, id, seen[id])
			}
		}
		if len(seen) != n {
			t.Errorf("%s: %d rows on the pages, want %d", name, len(seen), n)
		}
	}
}
