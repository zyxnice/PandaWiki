//go:build integration

package pg

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/cloudwego/eino/schema"
	"github.com/google/uuid"
	"github.com/lib/pq"
	"gorm.io/gorm"

	"github.com/chaitin/panda-wiki/domain"
)

// restartBackfill puts the registration of existing content back to its
// start, with the attachment tables "created" at cutoff.
func (f *fileFixture) restartBackfill(t *testing.T, cutoff time.Time) {
	t.Helper()
	must(t, f.db.Model(&domain.FileBackfillState{}).Where("id = ?", backfillStateID).Updates(map[string]any{
		"phase": "", "cursor_id": "", "scanned": 0, "cutoff_at": cutoff, "covered_at": nil, "pass_started_at": nil, "finished_at": nil,
	}).Error)
}

// runBackfill runs steps until the pass ends and returns how many it took.
func (f *fileFixture) runBackfill(t *testing.T) int {
	t.Helper()
	must(t, f.files.StartBackfillPass(f.ctx))
	for n := 1; ; n++ {
		more, err := f.files.BackfillStep(f.ctx)
		must(t, err)
		if !more {
			return n
		}
		if n > 5000 {
			t.Fatal("the pass does not end")
		}
	}
}

// oldComment and oldQuestion are what visitors left before registration.
func (f *fileFixture) oldComment(t *testing.T, kb, node string, authID uint, at time.Time, keys ...string) string {
	t.Helper()
	c := &domain.Comment{ID: uuid.NewString(), KbID: kb, NodeID: node, Content: "c", CreatedAt: at, Info: domain.CommentInfo{AuthUserID: authID}, PicUrls: pq.StringArray{}}
	for _, k := range keys {
		c.PicUrls = append(c.PicUrls, "/static-file/"+k)
	}
	must(t, f.db.Create(c).Error)
	return c.ID
}

func (f *fileFixture) oldQuestion(t *testing.T, kb string, authID uint, at time.Time, keys ...string) {
	t.Helper()
	conv := &domain.Conversation{ID: uuid.NewString(), KBID: kb, Subject: "q", CreatedAt: at, Info: domain.ConversationInfo{UserInfo: domain.UserInfo{AuthUserID: authID}}}
	must(t, f.db.Create(conv).Error)
	m := &domain.ConversationMessage{ID: uuid.NewString(), ConversationID: conv.ID, KBID: kb, Role: schema.User, Content: "q", CreatedAt: at, ImagePaths: pq.StringArray{}}
	for _, k := range keys {
		m.ImagePaths = append(m.ImagePaths, "/static-file/"+k)
	}
	must(t, f.db.Create(m).Error)
	t.Cleanup(func() {
		f.db.Where("id = ?", m.ID).Delete(&domain.ConversationMessage{})
		f.db.Where("id = ?", conv.ID).Delete(&domain.Conversation{})
	})
}

// Everything that existed before registration is registered by the first
// pass, trusting it no more than a save would.
func TestIntegrationFileBackfillFirstPass(t *testing.T) {
	f := newFileFixture(t)
	start := time.Now()
	old := start.Add(-24 * time.Hour)
	f.restartBackfill(t, start.Add(-time.Hour))
	if st, err := f.files.GetBackfillState(f.ctx); err != nil || st.FinishedAt != nil {
		t.Fatalf("state %+v, %v", st, err)
	}
	if more, err := f.files.BackfillStep(f.ctx); err != nil || more {
		t.Fatalf("step without a pass: %v, %v", more, err)
	}

	own, loose, foreign, releasedOnly := unregistered(f.kb), unregistered(""), unregistered(f.kb2), unregistered("")
	snapOnly, icon, foreignIcon := unregistered(""), unregistered(""), unregistered(f.kb2)
	doc := f.doc(t, f.kb, "old", imgs(own, loose, foreign), "html", f.userA, domain.NodeStatusPublished)
	version := f.release(t, f.kb, doc, "old", imgs(own, releasedOnly), domain.NodeMeta{}, f.userA, f.userA, old)
	must(t, f.db.Create(&domain.NodeDraftSnapshot{KBID: f.kb, NodeID: doc, Name: "old", Content: imgs(snapOnly), CreatedAt: old}).Error)
	app := &domain.App{ID: uuid.NewString(), KBID: f.kb, Type: domain.AppTypeWeb, Settings: domain.AppSettings{Icon: "/static-file/" + icon, Title: "/static-file/" + foreignIcon}}
	must(t, f.db.Create(app).Error)

	pic, question := f.kb+"/"+uuid.NewString()+".png", f.kb+"/"+uuid.NewString()+".png"
	comment := f.oldComment(t, f.kb, doc, 7, old, pic)
	elsewhere := unregistered(f.kb2) // in no document
	naming := f.oldComment(t, f.kb, doc, 8, old, own, foreign, releasedOnly, elsewhere)
	f.oldQuestion(t, f.kb, 9, old, question)
	f.oldQuestion(t, f.kb, 10, old, own)
	// since registration, a picture without a record was refused
	refused := f.kb + "/" + uuid.NewString() + ".png"
	late := f.oldComment(t, f.kb, doc, 7, start, refused)
	refusedQuestion := f.kb + "/" + uuid.NewString() + ".png"
	f.oldQuestion(t, f.kb, 9, start, refusedQuestion)

	// a version of a knowledge base that was deleted
	deletedKB := uuid.NewString()
	orphan := unregistered("")
	orphanVersion := f.release(t, deletedKB, uuid.NewString(), "gone", imgs(orphan), domain.NodeMeta{}, f.userA, f.userA, old)

	// a link that was refused when it was saved
	planted := unregistered("")
	plantedDoc := f.create(t, as(f.userA), f.userA, imgs(planted))

	f.runBackfill(t)
	st, err := f.files.GetBackfillState(f.ctx)
	must(t, err)
	if st.Phase != "" || st.FinishedAt == nil || st.CoveredAt == nil || st.Scanned < 8 {
		t.Fatalf("state after the first pass %+v", st)
	}
	if d := st.CoveredAt.Sub(start); d < -2*time.Second || d > time.Minute {
		t.Errorf("covered at %v, pass started after %v", st.CoveredAt, start)
	}

	f.wantRefs(t, "draft", domain.FileRefDraft, doc, own, loose, foreign)
	f.wantRefs(t, "version", domain.FileRefRelease, version, own, releasedOnly)
	f.wantRefs(t, "site", domain.FileRefSite, app.ID, icon, foreignIcon)
	for _, k := range []string{own, loose, releasedOnly, snapOnly, icon, pic, question} {
		f.wantBelongs(t, "file "+k, k, f.kb, true)
	}
	for _, k := range []string{foreign, foreignIcon, planted, elsewhere} {
		f.wantBelongs(t, "file "+k, k, f.kb, false)
	}
	f.wantBelongs(t, "of a deleted knowledge base", orphan, deletedKB, false)
	f.wantRefs(t, "deleted knowledge base", domain.FileRefRelease, orphanVersion)
	f.wantRefs(t, "refused link", domain.FileRefDraft, plantedDoc, planted)

	f.wantRefs(t, "comment", domain.FileRefComment, comment, pic)
	f.wantRefs(t, "comment naming files of documents", domain.FileRefComment, naming)
	f.wantRefs(t, "comment since registration", domain.FileRefComment, late)
	uploader := func(key string, authID uint) bool {
		t.Helper()
		o, err := f.files.GetOwnership(f.ctx, key)
		must(t, err)
		return o.UploadedBy(domain.VisitorUploader(authID))
	}
	if !uploader(pic, 7) || !uploader(question, 9) {
		t.Error("pictures must belong to the visitor who sent them")
	}
	if uploader(own, 8) || uploader(own, 10) || uploader(foreign, 8) || uploader(elsewhere, 8) || uploader(refused, 7) || uploader(refusedQuestion, 9) {
		t.Error("naming a file must not make it the visitor's")
	}
}

// The pass goes on where it stopped, whoever continues it, and a page that
// fails is neither registered nor skipped.
func TestIntegrationFileBackfillResumes(t *testing.T) {
	f := newFileFixture(t)
	f.restartBackfill(t, time.Now())
	docs := map[string]string{}
	for range 2*backfillBodyRows + 5 {
		key := unregistered("")
		docs[f.doc(t, f.kb, "old", imgs(key), "html", f.userA, domain.NodeStatusDraft)] = key
	}
	must(t, f.files.StartBackfillPass(f.ctx))
	more, err := f.files.BackfillStep(f.ctx)
	must(t, err)
	st, err := f.files.GetBackfillState(f.ctx)
	must(t, err)
	if !more || st.Phase != backfillPhaseDraft || st.CursorID == "" || st.Scanned != backfillBodyRows {
		t.Fatalf("after one page: %v, %+v", more, st)
	}
	// started again (a new process): the position stays
	must(t, f.files.StartBackfillPass(f.ctx))
	if again, err := f.files.GetBackfillState(f.ctx); err != nil || again.CursorID != st.CursorID || again.Phase != st.Phase {
		t.Fatalf("restart moved the position: %+v, %v", again, err)
	}

	// the page fails at its very end
	const hook = "it_fail_backfill_state"
	must(t, f.db.Callback().Update().Before("gorm:update").Register(hook, func(tx *gorm.DB) {
		if tx.Statement.Table == (domain.FileBackfillState{}).TableName() {
			_ = tx.AddError(errors.New("stopped"))
		}
	}))
	var refsBefore, refsAfter int64
	must(t, f.db.Model(&domain.FileRef{}).Where("kb_id = ?", f.kb).Count(&refsBefore).Error)
	if _, err := f.files.BackfillStep(f.ctx); err == nil {
		t.Fatal("the step must report the failure")
	}
	must(t, f.db.Callback().Update().Remove(hook))
	must(t, f.db.Model(&domain.FileRef{}).Where("kb_id = ?", f.kb).Count(&refsAfter).Error)
	if again, err := f.files.GetBackfillState(f.ctx); err != nil || again.CursorID != st.CursorID || refsAfter != refsBefore {
		t.Fatalf("failed page left %+v, %v, %d -> %d refs", again, err, refsBefore, refsAfter)
	}

	// two processes at once: work is repeated, never skipped
	other := NewFileAccessRepository(f.db, f.logger)
	errs := make(chan error, 2)
	for _, r := range []*FileAccessRepository{f.files, other} {
		go func() {
			var err error
			for more := true; more && err == nil; {
				more, err = r.BackfillStep(context.Background())
			}
			errs <- err
		}()
	}
	for range 2 {
		must(t, <-errs)
	}
	for id, key := range docs {
		f.wantRefs(t, "document", domain.FileRefDraft, id, key)
		f.wantBelongs(t, "document", key, f.kb, true)
	}
	if st, err = f.files.GetBackfillState(f.ctx); err != nil || st.FinishedAt == nil {
		t.Errorf("state %+v, %v", st, err)
	}
}

// A process that lost the race for a page does not move the position back
// or past the page the other one is at.
func TestIntegrationFileBackfillPosition(t *testing.T) {
	f := newFileFixture(t)
	f.restartBackfill(t, time.Now())
	for range 2 * backfillBodyRows {
		f.doc(t, f.kb, "old", "<p>x</p>", "html", f.userA, domain.NodeStatusDraft)
	}
	must(t, f.files.StartBackfillPass(f.ctx))
	stale, err := f.files.GetBackfillState(f.ctx)
	must(t, err)
	_, err = f.files.BackfillStep(f.ctx)
	must(t, err)
	now, err := f.files.GetBackfillState(f.ctx)
	must(t, err)
	for what, rows := range map[string]int{"a page": 3, "the end of the phase": 0} {
		must(t, f.files.advanceBackfillTx(f.db.DB, stale, "zzz", rows))
		if after, err := f.files.GetBackfillState(f.ctx); err != nil || after.CursorID != now.CursorID || after.Phase != now.Phase {
			t.Errorf("%s of a stale reader moved the position from %+v to %+v (%v)", what, now, after, err)
		}
	}
	f.runBackfill(t)
}

// Later passes pick up what an older image saved after a rollback, and only
// that.
func TestIntegrationFileBackfillLaterPass(t *testing.T) {
	f := newFileFixture(t)
	f.restartBackfill(t, time.Now())
	keyA, keyB, keyIcon := unregistered(""), unregistered(""), unregistered("")
	changed := f.doc(t, f.kb, "changed", "<p>x</p>", "html", f.userA, domain.NodeStatusDraft)
	untouched := f.doc(t, f.kb, "untouched", "<p>x</p>", "html", f.userA, domain.NodeStatusDraft)
	app := &domain.App{ID: uuid.NewString(), KBID: f.kb, Type: domain.AppTypeWeb, Settings: domain.AppSettings{Icon: "/static-file/" + keyIcon}}
	must(t, f.db.Create(app).Error)
	f.runBackfill(t)
	first, err := f.files.GetBackfillState(f.ctx)
	must(t, err)
	f.wantRefs(t, "site", domain.FileRefSite, app.ID, keyIcon)

	// UpdateColumns: like another program, without this one's registration
	must(t, f.db.Model(&domain.Node{}).Where("id = ?", changed).UpdateColumns(map[string]any{"content": imgs(keyA), "updated_at": time.Now()}).Error)
	must(t, f.db.Model(&domain.Node{}).Where("id = ?", untouched).UpdateColumns(map[string]any{"content": imgs(keyB), "updated_at": time.Now().Add(-24 * time.Hour)}).Error)
	must(t, f.db.Model(&domain.App{}).Where("id = ?", app.ID).UpdateColumns(map[string]any{"settings": domain.AppSettings{Title: "no icon"}}).Error)
	pic := f.kb + "/" + uuid.NewString() + ".png"
	late := f.oldComment(t, f.kb, changed, 7, time.Now().Add(-48*time.Hour), pic)
	f.runBackfill(t)

	f.wantRefs(t, "changed document", domain.FileRefDraft, changed, keyA)
	f.wantBelongs(t, "changed document", keyA, f.kb, true)
	f.wantRefs(t, "document not changed since the last pass", domain.FileRefDraft, untouched)
	f.wantRefs(t, "site without its icon", domain.FileRefSite, app.ID)
	f.wantRefs(t, "comment", domain.FileRefComment, late)
	second, err := f.files.GetBackfillState(f.ctx)
	must(t, err)
	if !second.FinishedAt.Equal(*first.FinishedAt) || !second.CoveredAt.After(*first.CoveredAt) || second.Phase != "" {
		t.Errorf("state %+v after %+v", second, first)
	}
}

// A step looks at a limited number of rows also when none of them has to be
// read: it moves on past them instead of searching the rest of the table.
func TestIntegrationFileBackfillStepIsBounded(t *testing.T) {
	f := newFileFixture(t)
	scan := backfillScanRows
	backfillScanRows = 10
	t.Cleanup(func() { backfillScanRows = scan })
	f.restartBackfill(t, time.Now())
	old := time.Now().Add(-24 * time.Hour)
	doc := f.doc(t, f.kb, "doc", "<p>x</p>", "html", f.userA, domain.NodeStatusPublished)
	deletedKB := uuid.NewString()
	for range 25 {
		f.release(t, f.kb, doc, "old", "<p>x</p>", domain.NodeMeta{}, f.userA, f.userA, old)
		f.release(t, deletedKB, uuid.NewString(), "gone", "<p>x</p>", domain.NodeMeta{}, f.userA, f.userA, old)
	}
	var all []string
	must(t, f.db.Model(&domain.NodeRelease{}).Order("id").Pluck("id", &all).Error)

	// steps returns the positions a pass goes through in the published
	// versions
	steps := func() (positions []string) {
		t.Helper()
		must(t, f.files.StartBackfillPass(f.ctx))
		for more := true; more; {
			var err error
			more, err = f.files.BackfillStep(f.ctx)
			must(t, err)
			st, err := f.files.GetBackfillState(f.ctx)
			must(t, err)
			if st.Phase == backfillPhaseRelease && st.CursorID != "" {
				positions = append(positions, st.CursorID)
			}
		}
		return positions
	}
	check := func(pass string, positions []string) {
		t.Helper()
		from := -1
		for _, p := range positions {
			at := slices.Index(all, p)
			if at <= from || at > from+backfillScanRows {
				t.Errorf("%s: a step went from row %d to %d", pass, from, at)
			}
			from = at
		}
		if from != len(all)-1 {
			t.Errorf("%s: stopped at row %d of %d", pass, from, len(all))
		}
	}
	check("first pass", steps())
	check("nothing changed", steps())

	// one changed version among them is found
	key := unregistered("")
	changed := all[len(all)-3]
	must(t, f.db.Model(&domain.NodeRelease{}).Where("id = ?", changed).
		UpdateColumns(map[string]any{"kb_id": f.kb, "node_id": doc, "content": imgs(key), "updated_at": time.Now()}).Error)
	check("one changed", steps())
	f.wantRefs(t, "changed version", domain.FileRefRelease, changed, key)
	f.wantBelongs(t, "changed version", key, f.kb, true)
}

// The first pass goes through every kind of content.
func TestIntegrationFileBackfillPhases(t *testing.T) {
	f := newFileFixture(t)
	f.restartBackfill(t, time.Now())
	must(t, f.files.StartBackfillPass(f.ctx))
	var phases []string
	for more := true; more; {
		st, err := f.files.GetBackfillState(f.ctx)
		must(t, err)
		if st.Phase != "" && !slices.Contains(phases, st.Phase) {
			phases = append(phases, st.Phase)
		}
		more, err = f.files.BackfillStep(f.ctx)
		must(t, err)
	}
	if !slices.Equal(phases, backfillFirstPass) {
		t.Errorf("phases %q, want %q", phases, backfillFirstPass)
	}
}
