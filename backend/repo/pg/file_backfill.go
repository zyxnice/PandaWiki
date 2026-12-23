package pg

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"time"

	"github.com/lib/pq"
	"github.com/samber/lo"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/chaitin/panda-wiki/domain"
)

// Background registration of the files of content that was saved without
// it: everything from before these tables existed, and whatever an older
// image saved after a rollback. A pass reads the content tables in small
// pages by primary key; each page is registered and the position advanced
// in one transaction, so it can stop anywhere and go on later, and two
// processes doing it at once only repeat work.
//
// Content saved by this version always has a record for each of its links,
// so a link without one is old content. Who wrote it is unknown: it is
// trusted unless the file was uploaded to another knowledge base (see
// attachFilesTx).

const (
	backfillPhaseDraft    = "draft"
	backfillPhaseRelease  = "release"
	backfillPhaseSnapshot = "snapshot"
	backfillPhaseSite     = "site"
	backfillPhaseComment  = "comment"
	backfillPhaseQuestion = "question"
)

// The first pass reads everything. Later passes look for documents and
// settings an older image changed. Comments, questions and snapshots are
// only read once, up to the creation of the tables: a later one names a
// file that was refused, or was sent while an older image ran, and nothing
// tells the two apart. Registering them would let a visitor open somebody
// else's file by naming it, so they stay closed to readers (see
// deploy/ack/README.md, section 11).
var (
	backfillFirstPass = []string{backfillPhaseDraft, backfillPhaseRelease, backfillPhaseSnapshot, backfillPhaseSite, backfillPhaseComment, backfillPhaseQuestion}
	backfillLaterPass = []string{backfillPhaseDraft, backfillPhaseRelease, backfillPhaseSite}
)

const (
	backfillStateID = 1
	// rows read per page: bodies are LONGTEXT, the small tables are read faster
	backfillBodyRows  = 20
	backfillSmallRows = 500
	// backfillOverlap: later passes start this much before the last one, for
	// clocks that differ and transactions that were still open
	backfillOverlap = 10 * time.Minute
)

// GetBackfillState returns how far the registration of existing content is.
func (r *FileAccessRepository) GetBackfillState(ctx context.Context) (*domain.FileBackfillState, error) {
	var st domain.FileBackfillState
	if err := r.db.WithContext(ctx).Where("id = ?", backfillStateID).First(&st).Error; err != nil {
		return nil, fmt.Errorf("get file backfill state: %w", err)
	}
	return &st, nil
}

// StartBackfillPass starts a pass unless one is under way (then the running
// one goes on where it stopped).
func (r *FileAccessRepository) StartBackfillPass(ctx context.Context) error {
	return r.db.WithContext(ctx).Model(&domain.FileBackfillState{}).
		Where("id = ? AND phase = ''", backfillStateID).
		Updates(map[string]any{"phase": backfillPhaseDraft, "cursor_id": "", "pass_started_at": time.Now(), "updated_at": time.Now()}).Error
}

// BackfillStep registers the next page of the running pass. more is false
// when no pass is running (any more).
func (r *FileAccessRepository) BackfillStep(ctx context.Context) (more bool, err error) {
	st, err := r.GetBackfillState(ctx)
	if err != nil || st.Phase == "" {
		return false, err
	}
	err = r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var last string
		var n int
		var err error
		switch st.Phase {
		case backfillPhaseDraft, backfillPhaseRelease:
			last, n, err = r.backfillDocumentsTx(tx, st)
		case backfillPhaseSnapshot:
			last, n, err = r.backfillSnapshotsTx(tx, st)
		case backfillPhaseSite:
			last, n, err = r.backfillSitesTx(tx, st)
		case backfillPhaseComment:
			last, n, err = r.backfillCommentsTx(tx, st)
		case backfillPhaseQuestion:
			last, n, err = r.backfillQuestionsTx(tx, st)
		default:
			err = fmt.Errorf("unknown file backfill phase %q", st.Phase)
		}
		if err != nil {
			return err
		}
		return r.advanceBackfillTx(tx, st, last, n)
	})
	return err == nil, err
}

// advanceBackfillTx moves the position behind the page just registered: to
// its last row, or to the next phase when the page was empty. If another
// process moved it meanwhile, its position stays.
func (r *FileAccessRepository) advanceBackfillTx(tx *gorm.DB, st *domain.FileBackfillState, last string, rows int) error {
	now := time.Now()
	set := map[string]any{"cursor_id": last, "scanned": gorm.Expr("scanned + ?", rows), "updated_at": now}
	if rows == 0 {
		phases := backfillLaterPass
		if st.FinishedAt == nil {
			phases = backfillFirstPass
		}
		next := ""
		if i := slices.Index(phases, st.Phase); i >= 0 && i+1 < len(phases) {
			next = phases[i+1]
		}
		set = map[string]any{"phase": next, "cursor_id": "", "updated_at": now}
		if next == "" {
			set["covered_at"] = st.PassStartedAt
			if st.FinishedAt == nil {
				set["finished_at"] = now
			}
		}
	}
	return tx.Model(&domain.FileBackfillState{}).
		Where("id = ? AND phase = ? AND cursor_id = ?", backfillStateID, st.Phase, st.CursorID).
		Updates(set).Error
}

// legacyLinks are the links of one row of existing content.
type legacyLinks struct {
	content fileContent
	keys    []string
}

// registerLegacyTx registers the links of rows (all of one ref type) that
// have no record yet. Nothing is removed: a row may have been saved again
// since it was read.
func registerLegacyTx(tx *gorm.DB, refType domain.FileRefType, rows []legacyLinks) error {
	rows = lo.Filter(rows, func(l legacyLinks, _ int) bool { return len(l.keys) > 0 })
	if len(rows) == 0 {
		return nil
	}
	var known []domain.FileRef
	if err := tx.Model(&domain.FileRef{}).
		Select("key_hash, ref_id").
		Where("ref_type = ? AND ref_id IN ?", refType, lo.Map(rows, func(l legacyLinks, _ int) string { return l.content.refID })).
		Find(&known).Error; err != nil {
		return fmt.Errorf("get file refs: %w", err)
	}
	have := make(map[string]bool, len(known))
	for _, k := range known {
		have[k.RefID+"/"+k.KeyHash] = true
	}
	byKB := map[string][]string{}
	var kbIDs []string
	var refs []domain.FileRef
	now := time.Now()
	for _, l := range rows {
		c := l.content
		for _, k := range l.keys {
			h := domain.FileKeyHash(k)
			if have[c.refID+"/"+h] {
				continue
			}
			if _, ok := byKB[c.kbID]; !ok {
				kbIDs = append(kbIDs, c.kbID)
			}
			byKB[c.kbID] = append(byKB[c.kbID], k)
			refs = append(refs, domain.FileRef{KeyHash: h, RefType: refType, RefID: c.refID, KBID: c.kbID, NodeID: c.nodeID, CreatedAt: now})
		}
	}
	for _, kbID := range kbIDs {
		if err := attachFilesTx(tx, kbID, lo.Uniq(byKB[kbID]), nil); err != nil {
			return err
		}
	}
	return insertFileRefRowsTx(tx, refs)
}

// backfillBody reads a body only when it can contain a link.
const backfillBody = "CASE WHEN t.content LIKE '%" + domain.Bucket + "%' THEN t.content ELSE '' END AS content"

const backfillLiveKB = "EXISTS (SELECT 1 FROM knowledge_bases kb WHERE kb.id = t.kb_id)"

// backfillScanRows is how many rows one step looks at to find those to read
// (a variable for tests).
var backfillScanRows = 1000

// backfillDocumentsTx registers a page of drafts or published versions. It
// looks at the next rows by primary key, whatever they hold, and reads the
// bodies of at most backfillBodyRows of them. No index leads to the rows of
// a later pass (updated_at has none) or of existing knowledge bases
// (deleting one leaves its versions in the table): a query for just those
// would read on to the end of the table when there are none, and could
// never finish within the statement timeout.
func (r *FileAccessRepository) backfillDocumentsTx(tx *gorm.DB, st *domain.FileBackfillState) (string, int, error) {
	table, nodeID, refType := "nodes AS t", "t.id", domain.FileRefDraft
	if st.Phase == backfillPhaseRelease {
		table, nodeID, refType = "node_releases AS t", "t.node_id", domain.FileRefRelease
	}
	wanted, args := backfillLiveKB, []any{}
	if st.CoveredAt != nil {
		wanted += " AND t.updated_at >= ?"
		args = append(args, st.CoveredAt.Add(-backfillOverlap))
	}
	var scan []struct {
		ID     string
		Wanted int
	}
	if err := tx.Table(table).
		Select("t.id, CASE WHEN "+wanted+" THEN 1 ELSE 0 END AS wanted", args...).
		Where("t.id > ?", st.CursorID).
		Order("t.id").Limit(backfillScanRows).Scan(&scan).Error; err != nil {
		return "", 0, fmt.Errorf("look for documents: %w", err)
	}
	if len(scan) == 0 {
		return "", 0, nil
	}
	var ids []string
	for i, s := range scan {
		if s.Wanted == 0 {
			continue
		}
		if ids = append(ids, s.ID); len(ids) == backfillBodyRows {
			scan = scan[:i+1]
			break
		}
	}
	last, looked := scan[len(scan)-1].ID, len(scan)
	if len(ids) == 0 {
		return last, looked, nil
	}
	var docs []struct {
		ID      string
		KBID    string `gorm:"column:kb_id"`
		NodeID  string
		Content string
	}
	if err := tx.Table(table).
		Select("t.id, t.kb_id, "+nodeID+" AS node_id, "+backfillBody).
		Where("t.id IN ?", ids).
		Scan(&docs).Error; err != nil {
		return "", 0, fmt.Errorf("read documents: %w", err)
	}
	rows := make([]legacyLinks, 0, len(docs))
	for _, d := range docs {
		rows = append(rows, legacyLinks{
			content: fileContent{kbID: d.KBID, refType: refType, refID: d.ID, nodeID: d.NodeID},
			keys:    domain.ExtractFileKeys(d.Content),
		})
	}
	return last, looked, registerLegacyTx(tx, refType, rows)
}

// backfillSnapshotsTx lets the knowledge base keep the files of a page of
// draft snapshots, so a restored one shows its pictures.
func (r *FileAccessRepository) backfillSnapshotsTx(tx *gorm.DB, st *domain.FileBackfillState) (string, int, error) {
	var after int64
	if st.CursorID != "" {
		var err error
		if after, err = strconv.ParseInt(st.CursorID, 10, 64); err != nil {
			return "", 0, fmt.Errorf("file backfill cursor: %w", err)
		}
	}
	var docs []struct {
		ID      int64
		KBID    string `gorm:"column:kb_id"`
		Content string
	}
	if err := tx.Table("node_draft_snapshots AS t").
		Select("t.id, t.kb_id, "+backfillBody).
		Where("t.id > ? AND t.created_at < ? AND "+backfillLiveKB, after, st.CutoffAt).
		Order("t.id").Limit(backfillBodyRows).Scan(&docs).Error; err != nil {
		return "", 0, fmt.Errorf("read draft snapshots: %w", err)
	}
	if len(docs) == 0 {
		return "", 0, nil
	}
	for _, d := range docs {
		if err := attachFilesTx(tx, d.KBID, domain.ExtractFileKeys(d.Content), nil); err != nil {
			return "", 0, err
		}
	}
	return strconv.FormatInt(docs[len(docs)-1].ID, 10), len(docs), nil
}

// backfillSitesTx registers the settings of a page of sites. The rows are
// locked: a file dropped from the settings must not stay public.
func (r *FileAccessRepository) backfillSitesTx(tx *gorm.DB, st *domain.FileBackfillState) (string, int, error) {
	var apps []domain.App
	if err := tx.Model(&domain.App{}).
		Clauses(clause.Locking{Strength: clause.LockingStrengthUpdate}).
		Where("id > ?", st.CursorID).
		Order("id").Limit(backfillBodyRows).Find(&apps).Error; err != nil {
		return "", 0, fmt.Errorf("read site settings: %w", err)
	}
	if len(apps) == 0 {
		return "", 0, nil
	}
	for _, app := range apps {
		keys, err := siteFileKeys(&app.Settings)
		if err != nil {
			return "", 0, err
		}
		// also when keys is empty: an older image may have removed links
		c := fileContent{kbID: app.KBID, refType: domain.FileRefSite, refID: app.ID}
		if err := saveFileRefsTx(tx, c, keys, func() ([]string, error) { return keys, nil }, domain.FileWriter{OwnKBOnly: true}); err != nil {
			return "", 0, err
		}
	}
	return apps[len(apps)-1].ID, len(apps), nil
}

// visitorPictures are the pictures of an old comment or question.
type visitorPictures struct {
	content  fileContent
	paths    []string
	uploader string
}

// registerVisitorPicturesTx registers pictures visitors uploaded to the
// same knowledge base. The path came from the visitor, so a file that a
// document or a console upload accounts for is left alone.
func registerVisitorPicturesTx(tx *gorm.DB, pics []visitorPictures) error {
	type link struct {
		pic *visitorPictures
		key string
	}
	var links []link
	var hashes []string
	for i := range pics {
		for _, p := range pics[i].paths {
			for _, k := range domain.ExtractFileKeys(`"` + p + `"`) {
				if domain.FileKeyPrefix(k) == pics[i].content.kbID {
					links = append(links, link{&pics[i], k})
					hashes = append(hashes, domain.FileKeyHash(k))
				}
			}
		}
	}
	if len(links) == 0 {
		return nil
	}
	taken := map[string]bool{}
	for _, chunk := range lo.Chunk(lo.Uniq(hashes), fileRefBatch) {
		var used, uploaded []string
		if err := tx.Model(&domain.FileRef{}).
			Where("key_hash IN ? AND ref_type IN ?", chunk, []domain.FileRefType{domain.FileRefDraft, domain.FileRefRelease}).
			Distinct().Pluck("key_hash", &used).Error; err != nil {
			return fmt.Errorf("get file refs: %w", err)
		}
		if err := tx.Model(&domain.FileOwner{}).
			Where("key_hash IN ? AND kind <> ?", chunk, domain.FileOwnerVisitor).
			Distinct().Pluck("key_hash", &uploaded).Error; err != nil {
			return fmt.Errorf("get file owners: %w", err)
		}
		for _, h := range append(used, uploaded...) {
			taken[h] = true
		}
	}
	now := time.Now()
	var owners []domain.FileOwner
	var refs []domain.FileRef
	for i, l := range links {
		h, c := hashes[i], l.pic.content
		if taken[h] {
			continue
		}
		owners = append(owners, domain.FileOwner{KeyHash: h, KBID: c.kbID, Kind: domain.FileOwnerVisitor, Uploader: l.pic.uploader, CreatedAt: now})
		if c.refType != "" {
			refs = append(refs, domain.FileRef{KeyHash: h, RefType: c.refType, RefID: c.refID, KBID: c.kbID, NodeID: c.nodeID, CreatedAt: now})
		}
	}
	if err := insertFileOwnersTx(tx, owners); err != nil {
		return err
	}
	return insertFileRefRowsTx(tx, refs)
}

// backfillCommentsTx registers the pictures of a page of comments.
func (r *FileAccessRepository) backfillCommentsTx(tx *gorm.DB, st *domain.FileBackfillState) (string, int, error) {
	var comments []domain.Comment
	if err := tx.Model(&domain.Comment{}).
		Select("id, kb_id, node_id, info, pic_urls").
		Where("id > ? AND created_at < ?", st.CursorID, st.CutoffAt).
		Order("id").Limit(backfillSmallRows).Find(&comments).Error; err != nil {
		return "", 0, fmt.Errorf("read comments: %w", err)
	}
	if len(comments) == 0 {
		return "", 0, nil
	}
	pics := lo.Map(comments, func(c domain.Comment, _ int) visitorPictures {
		return visitorPictures{
			content:  fileContent{kbID: c.KbID, refType: domain.FileRefComment, refID: c.ID, nodeID: c.NodeID},
			paths:    c.PicUrls,
			uploader: domain.VisitorUploader(c.Info.AuthUserID),
		}
	})
	return comments[len(comments)-1].ID, len(comments), registerVisitorPicturesTx(tx, pics)
}

// backfillQuestionsTx registers who asked with the pictures of a page of
// conversation messages. Readers of the document get nothing from them:
// only the visitor who asked (enterprise login) and administrators with
// access to the conversations can open them.
func (r *FileAccessRepository) backfillQuestionsTx(tx *gorm.DB, st *domain.FileBackfillState) (string, int, error) {
	var messages []struct {
		ID             string
		ConversationID string
		ImagePaths     pq.StringArray `gorm:"type:text[]"`
	}
	if err := tx.Model(&domain.ConversationMessage{}).
		Select("id, conversation_id, image_paths").
		Where("id > ? AND created_at < ?", st.CursorID, st.CutoffAt).
		Order("id").Limit(backfillSmallRows).Scan(&messages).Error; err != nil {
		return "", 0, fmt.Errorf("read questions: %w", err)
	}
	if len(messages) == 0 {
		return "", 0, nil
	}
	var pics []visitorPictures
	var convIDs []string
	for _, m := range messages {
		if len(m.ImagePaths) > 0 {
			convIDs = append(convIDs, m.ConversationID)
		}
	}
	var convs []domain.Conversation
	for _, chunk := range lo.Chunk(lo.Uniq(convIDs), fileRefBatch) {
		var rows []domain.Conversation
		if err := tx.Model(&domain.Conversation{}).Select("id, kb_id, info").Where("id IN ?", chunk).Find(&rows).Error; err != nil {
			return "", 0, fmt.Errorf("read conversations: %w", err)
		}
		convs = append(convs, rows...)
	}
	byID := lo.KeyBy(convs, func(c domain.Conversation) string { return c.ID })
	for _, m := range messages {
		if c, ok := byID[m.ConversationID]; ok && len(m.ImagePaths) > 0 {
			pics = append(pics, visitorPictures{
				content:  fileContent{kbID: c.KBID},
				paths:    m.ImagePaths,
				uploader: domain.VisitorUploader(c.Info.UserInfo.AuthUserID),
			})
		}
	}
	return messages[len(messages)-1].ID, len(messages), registerVisitorPicturesTx(tx, pics)
}
