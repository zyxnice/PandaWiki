package usecase

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/redis/go-redis/v9"
	"golang.org/x/sync/singleflight"
	"gorm.io/gorm"

	"github.com/chaitin/panda-wiki/config"
	"github.com/chaitin/panda-wiki/domain"
	"github.com/chaitin/panda-wiki/log"
	"github.com/chaitin/panda-wiki/repo/pg"
	"github.com/chaitin/panda-wiki/store/cache"
)

const (
	// fileVerdictTTL: how long a decision about one visitor and file, and
	// everything it was made from, is reused. A permission taken away stops
	// working at most this much later.
	fileVerdictTTL = 10 * time.Second
	// fileDeniedTTL: refusals are asked again sooner, so a picture shows up
	// soon after its document was published or its permission given.
	fileDeniedTTL = 2 * time.Second
	// fileModeTTL: the modes are read again after this time, by the next
	// request; what this process switches itself counts at once
	fileModeTTL = 2 * time.Second
	// fileModeWait: once the modes are known, requests wait no longer than
	// this for them to be read again. Then the known ones count until the
	// database answers, so that it cannot hold up the files of an
	// installation where nothing is controlled.
	fileModeWait = 100 * time.Millisecond
	// fileDecisionLimit: decisions being computed at once. A page with many
	// pictures must not take the whole database pool (10 connections).
	fileDecisionLimit = 4
	// fileDecisionTimeout bounds one decision, waiting included
	fileDecisionTimeout = 10 * time.Second
	// filePublishedPage: documents using one file are checked this many at a
	// time until one is found that the visitor may open
	filePublishedPage = 200

	// FileSessionTTL is how long the attachment cookie of the admin console
	// lives without being renewed.
	FileSessionTTL = 10 * time.Minute

	fileUnusableNodes = 20
)

var (
	// ErrFileBackfillPending: enforcing needs the files of existing content
	// to be registered first.
	ErrFileBackfillPending = errors.New("files of existing content are not registered yet")
	// ErrFileAccessUnsupported: the reverse proxy reads object storage
	// itself, requests for files never reach this service.
	ErrFileAccessUnsupported = errors.New("files are not served by this service")
	// ErrFileNotUsable: a visitor or an importer named a file that is not
	// theirs to use.
	ErrFileNotUsable = errors.New("file not usable")
)

// FileAccessUsecase decides who may open an uploaded file (/static-file/*)
// and keeps the attachment access setting of the knowledge bases. In a
// knowledge base that enforces, a file opens for
//
//   - everyone, when the settings of a site use it (icon, banner, footer);
//   - visitors of the site of a knowledge base the file belongs to who may
//     open a document of its latest release that uses the file, or a
//     document with a visible comment showing it;
//   - the visitor who uploaded it;
//   - signed-in administrators who manage the documents of a knowledge base
//     the file belongs to (for a visitor's picture also those who read its
//     comments and conversations);
//   - internal services with a signature for this file.
//
// Everyone else gets the answer of a file that does not exist. That stays so
// when the knowledge base is deleted: only system administrators can open
// its files then, and the readers of another one they belong to as well.
type FileAccessUsecase struct {
	repo     *pg.FileAccessRepository
	nodeRepo *pg.NodeRepository
	kbRepo   *pg.KnowledgeBaseRepository
	access   *ShareAccessUsecase
	cache    *cache.Cache
	config   *config.Config
	logger   *log.Logger
	signer   domain.FileSigner

	modeMu sync.Mutex
	// modes: the last known ones, nil before they were read for the first
	// time. Never changed in place.
	modes *domain.FileAccessModes
	// modesDue is when they are to be read again
	modesDue time.Time
	// modeRead is the reading under way, nil without one
	modeRead *fileModeRead

	owners     *timedCache[domain.FileOwnership]
	verdicts   *timedCache[fileVerdict]
	evaluators *timedCache[*NodeAccessEvaluator]
	releases   *timedCache[string]
	// consoleUsers: account by attachment session
	consoleUsers *timedCache[string]
	flight       singleflight.Group
	slots        chan struct{}
}

func NewFileAccessUsecase(repo *pg.FileAccessRepository, nodeRepo *pg.NodeRepository, kbRepo *pg.KnowledgeBaseRepository,
	access *ShareAccessUsecase, cache *cache.Cache, config *config.Config, logger *log.Logger) *FileAccessUsecase {
	u := &FileAccessUsecase{
		repo:         repo,
		nodeRepo:     nodeRepo,
		kbRepo:       kbRepo,
		access:       access,
		cache:        cache,
		config:       config,
		logger:       logger.WithModule("usecase.file_access"),
		signer:       domain.NewFileSigner(config.Auth.JWT.Secret),
		owners:       newTimedCache[domain.FileOwnership](10000),
		verdicts:     newTimedCache[fileVerdict](20000),
		evaluators:   newTimedCache[*NodeAccessEvaluator](1000),
		releases:     newTimedCache[string](1000),
		consoleUsers: newTimedCache[string](1000),
		slots:        make(chan struct{}, fileDecisionLimit),
	}
	// known before the first request, which then does not depend on the
	// database answering
	u.readModes(context.Background())
	return u
}

// FileRequester is who asks for a file.
type FileRequester struct {
	// Visitor is the front-end identity on the site the request came
	// through; SignedOut without a site.
	Visitor domain.ShareVisitor
	// OpenSite: the site needs no login.
	OpenSite bool
	// Uploader is the visitor's domain.FileOwner.Uploader identity.
	Uploader string
	// ConsoleUser is the signed-in admin-console account, "" without one.
	ConsoleUser string
	// ShareLinks asks the share sessions of the request whether they open
	// the file (hash: FileKeyHash of the key), after the rules above
	// refused it; nil without such sessions. Not part of cached verdicts:
	// disabling a link stops its files at once.
	ShareLinks func(ctx context.Context, hash string, own domain.FileOwnership) (bool, error)
}

func (r FileRequester) cacheKey() string {
	return fmt.Sprintf("%d|%t|%t|%s|%s", r.Visitor.AuthID, r.Visitor.SignedOut, r.OpenSite, r.Uploader, r.ConsoleUser)
}

// FileDecision is the answer to a request for a file.
type FileDecision struct {
	Allowed bool
	// CacheControl for the response; "" in mode off, where responses stay
	// as they always were.
	CacheControl string
}

// Cache-Control of files served (or refused) under access control. A
// restricted file is revalidated on every use, so it also stops opening
// from the browser's cache; a public one may be shared by caches for a
// short time.
const (
	FileCachePrivate = "private, no-cache"
	fileCachePublic  = "public, max-age=300"
)

// fileVerdict is what the rules say about one requester and file.
type fileVerdict struct {
	allowed bool
	// public: any visitor of the site gets the same answer
	public bool
	reason domain.FileDenyReason
}

// Decide decides whether the file key (as returned by
// NormalizeStaticFileKey) is served to a request that came through the site
// of knowledge base siteKB ("" when through none). who is asked only when
// the answer depends on it. The strictest mode among siteKB and the
// knowledge bases the file belongs to applies, so another site's address or
// a forged X-KB-ID does not get around it; a file nobody registered is
// treated as strictly as the strictest knowledge base.
//
// An error means the decision could not be made; the file must not be
// served then.
func (u *FileAccessUsecase) Decide(ctx context.Context, key, siteKB string, who func() FileRequester) (FileDecision, error) {
	modes, err := u.currentModes(ctx)
	if err != nil {
		return FileDecision{}, err
	}
	if modes.AllOff() {
		return FileDecision{Allowed: true}, nil
	}
	ctx, cancel := context.WithTimeout(ctx, fileDecisionTimeout)
	defer cancel()
	own, ownAt, err := u.ownership(ctx, key)
	if err != nil {
		return u.undecided(unknownFileMode(modes), siteKB, err)
	}
	mode := effectiveFileMode(modes, siteKB, own)
	if mode == domain.FileAccessOff {
		return FileDecision{Allowed: true}, nil
	}
	requester := who()
	v, err := u.verdict(ctx, key, siteKB, own, ownAt, requester)
	if err != nil {
		return u.undecided(mode, siteKB, err)
	}
	if !v.allowed && requester.ShareLinks != nil {
		// an outside visitor of a share link: only files of what it shows
		// (docs/adr/ADR-0002-external-share-links.md)
		ok, err := requester.ShareLinks(ctx, domain.FileKeyHash(key), own)
		if err != nil {
			return u.undecided(mode, siteKB, err)
		}
		if ok {
			return FileDecision{Allowed: true, CacheControl: FileCachePrivate}, nil
		}
	}
	if !v.allowed {
		u.countDenied(ctx, modes, siteKB, own, mode, v.reason)
	}
	d := FileDecision{Allowed: v.allowed || mode == domain.FileAccessObserve, CacheControl: FileCachePrivate}
	if v.allowed && v.public {
		d.CacheControl = fileCachePublic
	}
	return d, nil
}

// undecided answers a request whose check failed: observing must never get
// in the way, enforcing must not serve the file.
func (u *FileAccessUsecase) undecided(mode domain.FileAccessMode, siteKB string, err error) (FileDecision, error) {
	if mode == domain.FileAccessEnforce {
		return FileDecision{}, err
	}
	u.logger.Warn("file access check failed, file served", log.String("kb_id", siteKB), log.Error(err))
	return FileDecision{Allowed: true, CacheControl: FileCachePrivate}, nil
}

// effectiveFileMode is the strictest mode of siteKB and the file's
// knowledge bases, or of all knowledge bases when the file has none. A file
// of a knowledge base that was deleted while it enforced stays enforced;
// own may be from before the deletion and modes from after it.
func effectiveFileMode(modes domain.FileAccessModes, siteKB string, own domain.FileOwnership) domain.FileAccessMode {
	if own.Closed {
		return domain.FileAccessEnforce
	}
	mode := modes.Of(siteKB)
	kbs := own.KBs()
	for _, id := range kbs {
		mode = mode.Stricter(modes.Of(id))
	}
	if len(kbs) == 0 {
		mode = mode.Stricter(modes.Strictest())
	}
	return mode
}

// unknownFileMode is the mode for a file when it could not be read whose it
// is: as strict as any answer could make it.
func unknownFileMode(modes domain.FileAccessModes) domain.FileAccessMode {
	if len(modes.Deleted) > 0 {
		return domain.FileAccessEnforce
	}
	return modes.Strictest()
}

// fileModeRead is one reading of the modes, for all requests that need them
// meanwhile.
type fileModeRead struct {
	// done is closed when modes and err are set
	done  chan struct{}
	modes domain.FileAccessModes
	err   error
	// overdue is closed fileModeWait after the start
	overdue chan struct{}
}

// currentModes returns the modes in effect: those read less than
// fileModeTTL ago, else they are read again. While that takes long or
// fails, the last known ones stay in effect. An error means that none are
// known yet.
func (u *FileAccessUsecase) currentModes(ctx context.Context) (domain.FileAccessModes, error) {
	u.modeMu.Lock()
	known := u.modes
	if known != nil && time.Now().Before(u.modesDue) {
		u.modeMu.Unlock()
		return *known, nil
	}
	if u.modeRead == nil {
		u.readModes(ctx)
	}
	read := u.modeRead
	u.modeMu.Unlock()

	var overdue <-chan struct{}
	if known != nil {
		overdue = read.overdue
	}
	var err error
	select {
	case <-read.done:
		if read.err == nil {
			return read.modes, nil
		}
		err = read.err
	case <-overdue:
	case <-ctx.Done():
		err = ctx.Err()
	}
	if known != nil {
		return *known, nil
	}
	return domain.FileAccessModes{}, err
}

// readModes starts reading the modes (modeRead). The caller holds modeMu,
// unless nobody else knows u yet.
func (u *FileAccessUsecase) readModes(ctx context.Context) {
	read := &fileModeRead{done: make(chan struct{}), overdue: make(chan struct{})}
	u.modeRead = read
	time.AfterFunc(fileModeWait, func() { close(read.overdue) })
	go func() {
		defer close(read.done)
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), fileDecisionTimeout)
		defer cancel()
		read.modes, read.err = u.repo.GetModes(ctx)
		if read.err != nil {
			u.logger.Warn("read file access modes failed, the last known ones stay in effect", log.Error(read.err))
		}
		u.modeMu.Lock()
		defer u.modeMu.Unlock()
		if u.modeRead != read {
			return // a switch made meanwhile wins
		}
		u.modeRead = nil
		if read.err == nil {
			u.modes = &read.modes
		}
		// after a failure too: not every request tries again
		u.modesDue = time.Now().Add(fileModeTTL)
	}()
}

// modeSwitched puts a switch made by this process into effect. The modes
// are read again as well, but that may take a while or fail.
func (u *FileAccessUsecase) modeSwitched(kbID string, mode domain.FileAccessMode) {
	u.modeMu.Lock()
	defer u.modeMu.Unlock()
	if u.modes != nil {
		modes := domain.FileAccessModes{KBs: maps.Clone(u.modes.KBs), Deleted: u.modes.Deleted}
		delete(modes.KBs, kbID)
		if mode != domain.FileAccessOff {
			modes.KBs[kbID] = mode
		}
		u.modes = &modes
	}
	u.modesDue, u.modeRead = time.Time{}, nil
}

// fileWork runs load for id once at a time, in one of the few slots decisions
// may use, without the caller's cancellation (others may be waiting for the
// same result).
func fileWork[T any](ctx context.Context, u *FileAccessUsecase, id string, load func(ctx context.Context) (T, error)) (T, error) {
	var zero T
	ch := u.flight.DoChan(id, func() (any, error) {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), fileDecisionTimeout)
		defer cancel()
		select {
		case u.slots <- struct{}{}:
			defer func() { <-u.slots }()
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		return load(ctx)
	})
	select {
	case <-ctx.Done():
		return zero, ctx.Err()
	case res := <-ch:
		if res.Err != nil {
			return zero, res.Err
		}
		return res.Val.(T), nil
	}
}

type timed[V any] struct {
	value V
	// at is when the oldest fact behind value was read
	at time.Time
}

func (u *FileAccessUsecase) ownership(ctx context.Context, key string) (domain.FileOwnership, time.Time, error) {
	if own, at, ok := u.owners.get(key, func(o domain.FileOwnership) time.Duration {
		if len(o.KBs()) == 0 {
			return fileDeniedTTL
		}
		return fileVerdictTTL
	}); ok {
		return own, at, nil
	}
	res, err := fileWork(ctx, u, "own|"+key, func(ctx context.Context) (timed[domain.FileOwnership], error) {
		now := time.Now()
		own, err := u.repo.GetOwnership(ctx, key)
		if err != nil {
			return timed[domain.FileOwnership]{}, err
		}
		u.owners.put(key, own, now)
		return timed[domain.FileOwnership]{own, now}, nil
	})
	return res.value, res.at, err
}

func (u *FileAccessUsecase) verdict(ctx context.Context, key, siteKB string, own domain.FileOwnership, ownAt time.Time, who FileRequester) (fileVerdict, error) {
	id := siteKB + "|" + who.cacheKey() + "|" + key
	if v, _, ok := u.verdicts.get(id, func(v fileVerdict) time.Duration {
		if !v.allowed {
			return fileDeniedTTL
		}
		return fileVerdictTTL
	}); ok {
		return v, nil
	}
	res, err := fileWork(ctx, u, "verdict|"+id, func(ctx context.Context) (timed[fileVerdict], error) {
		at := time.Now()
		if ownAt.Before(at) {
			at = ownAt
		}
		v, oldest, err := u.judge(ctx, key, siteKB, own, who)
		if err != nil {
			return timed[fileVerdict]{}, err
		}
		if !oldest.IsZero() && oldest.Before(at) {
			at = oldest
		}
		if !v.allowed {
			// refusals are only kept for fileDeniedTTL anyway
			at = time.Now()
		}
		u.verdicts.put(id, v, at)
		return timed[fileVerdict]{v, at}, nil
	})
	return res.value, err
}

// judge applies the rules (see FileAccessUsecase). oldest is when the
// oldest cached fact it used was read (zero: none).
func (u *FileAccessUsecase) judge(ctx context.Context, key, siteKB string, own domain.FileOwnership, who FileRequester) (v fileVerdict, oldest time.Time, err error) {
	hash := domain.FileKeyHash(key)
	kbs := own.KBs()
	if used, err := u.repo.UsedBySite(ctx, hash, kbs); err != nil {
		return v, oldest, err
	} else if used {
		return fileVerdict{allowed: true, public: true}, oldest, nil
	}

	published := false
	if own.BelongsTo(siteKB) && !who.Visitor.SignedOut {
		if own.UploadedBy(who.Uploader) {
			return fileVerdict{allowed: true}, oldest, nil
		}
		eval, at, err := u.evaluator(ctx, siteKB, who.Visitor)
		if err != nil {
			return v, oldest, err
		}
		oldest = at
		var open bool
		open, published, err = u.publishedTo(ctx, siteKB, hash, eval)
		if err != nil {
			return v, oldest, err
		}
		if open {
			// without a login every visitor of the site is the same
			return fileVerdict{allowed: true, public: who.OpenSite && who.Visitor.AuthID == 0}, oldest, nil
		}
		nodeIDs, err := u.repo.GetCommentNodes(ctx, siteKB, hash, filePublishedPage)
		if err != nil {
			return v, oldest, err
		}
		if open, err = u.anyVisitable(ctx, siteKB, nodeIDs, eval); err != nil {
			return v, oldest, err
		}
		if open {
			return fileVerdict{allowed: true}, oldest, nil
		}
		published = published || len(nodeIDs) > 0
	}

	if who.ConsoleUser != "" {
		ok, err := u.consoleMayOpen(ctx, who.ConsoleUser, own)
		if err != nil {
			return v, oldest, err
		}
		if ok {
			return fileVerdict{allowed: true}, oldest, nil
		}
	}

	switch {
	case siteKB == "" && who.ConsoleUser == "":
		v.reason = domain.FileDenyNoSite
	case len(kbs) == 0:
		v.reason = domain.FileDenyUnregistered
	case siteKB == "":
		v.reason = domain.FileDenyNoPermission
	case !own.BelongsTo(siteKB):
		v.reason = domain.FileDenyOtherKB
	case who.Visitor.SignedOut:
		v.reason = domain.FileDenySignedOut
	case published:
		v.reason = domain.FileDenyNoPermission
	default:
		v.reason = domain.FileDenyUnpublished
	}
	return v, oldest, nil
}

// evaluator returns the visitor's groups and grants, shared by the files of
// a page.
func (u *FileAccessUsecase) evaluator(ctx context.Context, kbID string, visitor domain.ShareVisitor) (*NodeAccessEvaluator, time.Time, error) {
	id := fmt.Sprintf("%s|%d", kbID, visitor.AuthID)
	if e, at, ok := u.evaluators.get(id, func(*NodeAccessEvaluator) time.Duration { return fileDeniedTTL }); ok {
		return e, at, nil
	}
	now := time.Now()
	e, err := u.access.Evaluator(ctx, kbID, visitor)
	if err != nil {
		return nil, now, err
	}
	u.evaluators.put(id, e, now)
	return e, now, nil
}

// latestRelease returns the id of the release visitors of kbID see, "" when
// nothing was published.
func (u *FileAccessUsecase) latestRelease(ctx context.Context, kbID string) (string, error) {
	if id, _, ok := u.releases.get(kbID, func(string) time.Duration { return fileDeniedTTL }); ok {
		return id, nil
	}
	now := time.Now()
	release, err := u.kbRepo.GetLatestRelease(ctx, kbID)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		u.releases.put(kbID, "", now)
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("get latest release: %w", err)
	}
	u.releases.put(kbID, release.ID, now)
	return release.ID, nil
}

// publishedTo reports whether the latest release of kbID uses the file at
// all (published) and in a document the visitor may open (open).
func (u *FileAccessUsecase) publishedTo(ctx context.Context, kbID, hash string, eval *NodeAccessEvaluator) (open, published bool, err error) {
	releaseID, err := u.latestRelease(ctx, kbID)
	if err != nil || releaseID == "" {
		return false, false, err
	}
	after := ""
	for {
		refs, err := u.repo.GetPublishedRefs(ctx, kbID, releaseID, hash, after, filePublishedPage)
		if err != nil {
			return false, published, err
		}
		if len(refs) == 0 {
			return false, published, nil
		}
		published = true
		nodeIDs := make([]string, len(refs))
		for i, r := range refs {
			nodeIDs[i] = r.NodeID
		}
		if open, err := u.anyVisitable(ctx, kbID, nodeIDs, eval); err != nil || open {
			return open, published, err
		}
		if len(refs) < filePublishedPage {
			return false, published, nil
		}
		after = refs[len(refs)-1].RefID
	}
}

func (u *FileAccessUsecase) anyVisitable(ctx context.Context, kbID string, nodeIDs []string, eval *NodeAccessEvaluator) (bool, error) {
	if len(nodeIDs) == 0 {
		return false, nil
	}
	perms, err := u.nodeRepo.GetNodePermissionsInKB(ctx, kbID, nodeIDs)
	if err != nil {
		return false, fmt.Errorf("get node permissions: %w", err)
	}
	for id, p := range perms {
		if eval.Access(id, p).Visitable {
			return true, nil
		}
	}
	return false, nil
}

// consoleMayOpen reports whether admin-console account userID may open the
// file, whatever uses it (drafts and old versions included).
func (u *FileAccessUsecase) consoleMayOpen(ctx context.Context, userID string, own domain.FileOwnership) (bool, error) {
	kbs := own.KBs()
	rights, err := u.repo.GetConsoleRights(ctx, userID, kbs)
	if err != nil {
		return false, err
	}
	if rights.Admin {
		return true, nil
	}
	if len(kbs) == 0 {
		// just uploaded without a knowledge base, not in a document yet
		return !own.Closed && own.UploadedBy(domain.ConsoleUploader(userID)), nil
	}
	for _, id := range kbs {
		if rights.ManagesDocs(id) || (own.FromVisitor() && rights.ReadsData(id)) {
			return true, nil
		}
	}
	return false, nil
}

// SplitSignature takes the signature of an internal service off a requested
// key. ok is false for a signature that is wrong, expired or for another
// file.
func (u *FileAccessUsecase) SplitSignature(key string) (rest string, signed, ok bool) {
	rest, signed, valid := u.signer.Split(key, time.Now())
	return rest, signed, !signed || valid
}

// InternalFiles gives services inside the cluster access to uploaded files
// (FileAccessUsecase).
type InternalFiles interface {
	InternalFileURL(ctx context.Context, kbID, key string, ttl time.Duration) (string, error)
}

// InternalFileURL returns the address under which an internal service
// fetches the uploaded file key for knowledge base kbID. In any mode but
// off the address carries a signature for this one file, valid for ttl.
// Only a file that kbID may use, or that the calling console account may
// open, gets one: enforcing refuses others (ErrFileNotUsable), observing
// returns the plain address, which is counted when it is fetched. The
// address must not get into prompts, answers or logs
// (domain.RedactFileSignatures).
func (u *FileAccessUsecase) InternalFileURL(ctx context.Context, kbID, key string, ttl time.Duration) (string, error) {
	key, err := NormalizeStaticFileKey(key)
	if err != nil {
		return "", ErrFileNotUsable
	}
	modes, err := u.currentModes(ctx)
	if err != nil {
		return "", err
	}
	if modes.AllOff() {
		return u.config.StaticFileInternalURL(key), nil
	}
	own, err := u.repo.GetOwnership(ctx, key)
	mode := effectiveFileMode(modes, kbID, own)
	if err != nil {
		mode = unknownFileMode(modes)
	}
	if mode == domain.FileAccessOff {
		return u.config.StaticFileInternalURL(key), nil
	}
	if err == nil {
		err = u.internalMayFetch(ctx, kbID, own)
	}
	if err != nil {
		if mode == domain.FileAccessEnforce {
			return "", err
		}
		// observing gets in nobody's way: the request then counts as one
		// that enforcing would have refused
		if !errors.Is(err, ErrFileNotUsable) {
			u.logger.Warn("file access check failed, address not signed", log.String("kb_id", kbID), log.Error(err))
		}
		return u.config.StaticFileInternalURL(key), nil
	}
	signed := u.signer.Sign(key, time.Now().Add(ttl))
	return u.config.StaticFileInternalURL((&url.URL{Path: signed}).EscapedPath()), nil
}

// internalMayFetch returns nil when an internal service may fetch the file
// for kbID (see InternalFileURL), otherwise ErrFileNotUsable.
func (u *FileAccessUsecase) internalMayFetch(ctx context.Context, kbID string, own domain.FileOwnership) error {
	if own.BelongsTo(kbID) {
		return nil
	}
	info := domain.GetAuthInfoFromCtx(ctx)
	if info == nil || info.IsToken {
		return ErrFileNotUsable
	}
	ok, err := u.consoleMayOpen(ctx, info.UserId, own)
	if err == nil && !ok {
		err = ErrFileNotUsable
	}
	return err
}

// RegisterUpload records a file that was just stored under key.
func (u *FileAccessUsecase) RegisterUpload(ctx context.Context, key, kbID string, kind domain.FileOwnerKind, uploader string) error {
	return u.repo.RegisterUpload(ctx, key, kbID, kind, uploader)
}

// ClaimVisitorFiles returns the keys of those paths ("/static-file/...") a
// visitor may show others on the site of kbID: files uploaded there by the
// same visitor (uploader). A path comes from the visitor and proves
// nothing: naming somebody else's file must not open it. When kbID enforces
// attachment access, one such path refuses the whole submission
// (ErrFileNotUsable).
//
// For comments, and for contributions once they have an API here.
func (u *FileAccessUsecase) ClaimVisitorFiles(ctx context.Context, kbID, uploader string, paths []string) ([]string, error) {
	return u.checkVisitorFiles(ctx, kbID, paths, func(own domain.FileOwnership) bool { return own.UploadedBy(uploader) })
}

// CheckQuestionFiles refuses (ErrFileNotUsable) a question whose pictures
// are not visitor uploads of kbID, or are somebody else's, when kbID
// enforces attachment access. A question opens files for nobody, so a
// visitor without any identity (the chat widget on another site gets no
// cookie) only has to name a visitor's upload.
func (u *FileAccessUsecase) CheckQuestionFiles(ctx context.Context, kbID, uploader string, paths []string) error {
	if len(paths) == 0 {
		return nil
	}
	modes, err := u.currentModes(ctx)
	if err != nil {
		return err
	}
	if modes.Of(kbID) != domain.FileAccessEnforce {
		return nil
	}
	_, err = u.checkVisitorFiles(ctx, kbID, paths, func(own domain.FileOwnership) bool {
		return own.UploadedBy(uploader) || (uploader == "" && own.FromVisitor())
	})
	return err
}

func (u *FileAccessUsecase) checkVisitorFiles(ctx context.Context, kbID string, paths []string, mine func(domain.FileOwnership) bool) ([]string, error) {
	if len(paths) == 0 {
		return nil, nil
	}
	modes, err := u.currentModes(ctx)
	if err != nil {
		return nil, err
	}
	var named []string
	for _, p := range paths {
		if found := domain.ExtractFileKeys(`"` + p + `"`); len(found) == 1 {
			named = append(named, found[0])
		}
	}
	owned, err := u.repo.GetOwnerships(ctx, named)
	if err != nil {
		return nil, err
	}
	var keys []string
	for _, k := range named {
		if own := owned[k]; own.BelongsTo(kbID) && own.FromVisitor() && mine(own) {
			keys = append(keys, k)
		}
	}
	if len(keys) < len(paths) && modes.Of(kbID) == domain.FileAccessEnforce {
		return nil, ErrFileNotUsable
	}
	return keys, nil
}

// Attachment cookie of the admin console: image requests of the browser
// cannot carry the bearer token.

func fileSessionKey(token string) string {
	sum := sha256.Sum256([]byte(token))
	return "file-session:" + hex.EncodeToString(sum[:])
}

// OpenConsoleSession returns the cookie value for the login identified by
// bearer (the caller has checked it) and makes it valid for FileSessionTTL.
func (u *FileAccessUsecase) OpenConsoleSession(ctx context.Context, bearer, userID string) (string, error) {
	token := u.signer.SessionToken(bearer)
	if token == "" || userID == "" {
		return "", errors.New("no login to open an attachment session for")
	}
	if err := u.cache.Set(ctx, fileSessionKey(token), userID, FileSessionTTL).Err(); err != nil {
		return "", fmt.Errorf("save attachment session: %w", err)
	}
	return token, nil
}

// CloseConsoleSession ends the attachment session of a login at once.
func (u *FileAccessUsecase) CloseConsoleSession(ctx context.Context, bearer string) error {
	token := u.signer.SessionToken(bearer)
	if token == "" {
		return nil
	}
	if err := u.cache.Del(ctx, fileSessionKey(token)).Err(); err != nil {
		return fmt.Errorf("delete attachment session: %w", err)
	}
	u.consoleUsers.drop(fileSessionKey(token))
	return nil
}

// ConsoleSessionUser returns the account of an attachment cookie, "" when
// it is not (or no longer) valid. active tells whether the account may
// still sign in.
func (u *FileAccessUsecase) ConsoleSessionUser(ctx context.Context, token string, active func(ctx context.Context, userID string) bool) string {
	if token == "" {
		return ""
	}
	key := fileSessionKey(token)
	if userID, _, ok := u.consoleUsers.get(key, func(string) time.Duration { return fileDeniedTTL }); ok {
		return userID
	}
	userID, err := fileWork(ctx, u, key, func(ctx context.Context) (string, error) {
		now := time.Now()
		userID, err := u.cache.Get(ctx, key).Result()
		if errors.Is(err, redis.Nil) {
			return "", nil
		}
		if err != nil {
			return "", err
		}
		if !active(ctx, userID) {
			return "", nil
		}
		u.consoleUsers.put(key, userID, now)
		return userID, nil
	})
	if err != nil {
		u.logger.Warn("check attachment session failed", log.Error(err))
		return ""
	}
	return userID
}

// Counts of refused requests, by knowledge base and day.

const fileDeniedKeep = 31 * 24 * time.Hour

func fileDeniedKey(kbID string, day time.Time) string {
	return "file-access-denied:" + kbID + ":" + day.UTC().Format("20060102")
}

// countDenied counts a refusal, or in observe what would have been one, for
// every knowledge base concerned that is not in mode off. Neither the file
// nor the visitor is recorded.
func (u *FileAccessUsecase) countDenied(ctx context.Context, modes domain.FileAccessModes, siteKB string, own domain.FileOwnership, mode domain.FileAccessMode, reason domain.FileDenyReason) {
	counted := map[string]bool{}
	for _, id := range append([]string{siteKB}, own.KBs()...) {
		if modes.KBs[id] == "" || counted[id] {
			continue
		}
		counted[id] = true
		key := fileDeniedKey(id, time.Now())
		n, err := u.cache.HIncrBy(ctx, key, string(mode)+":"+string(reason), 1).Result()
		if err == nil && n == 1 {
			err = u.cache.Expire(ctx, key, fileDeniedKeep).Err()
		}
		if err != nil {
			u.logger.Warn("count refused file requests failed", log.String("kb_id", id), log.Error(err))
			return
		}
	}
}

func (u *FileAccessUsecase) deniedCounts(ctx context.Context, kbID string) ([]domain.FileDenyCount, error) {
	byReason := map[domain.FileDenyReason]*domain.FileDenyCount{}
	for day := 0; day < domain.FileAccessDays; day++ {
		fields, err := u.cache.HGetAll(ctx, fileDeniedKey(kbID, time.Now().AddDate(0, 0, -day))).Result()
		if err != nil {
			return nil, fmt.Errorf("read refused file requests: %w", err)
		}
		for field, value := range fields {
			mode, reason, _ := strings.Cut(field, ":")
			n, err := strconv.ParseInt(value, 10, 64)
			if err != nil {
				continue
			}
			c := byReason[domain.FileDenyReason(reason)]
			if c == nil {
				c = &domain.FileDenyCount{Reason: domain.FileDenyReason(reason)}
				byReason[c.Reason] = c
			}
			if domain.FileAccessMode(mode) == domain.FileAccessEnforce {
				c.Refused += n
			} else {
				c.Observed += n
			}
		}
	}
	counts := make([]domain.FileDenyCount, 0, len(byReason))
	for _, r := range domain.FileDenyReasons {
		if c := byReason[r]; c != nil {
			counts = append(counts, *c)
		}
	}
	return counts, nil
}

// supported: files are private in object storage and requests for them come
// to this service.
func (u *FileAccessUsecase) supported() bool {
	return u.config.S3.External && u.config.StaticFileUpstream() == u.config.APIUpstream()
}

// GetSetting returns the attachment access setting of kbID, unless brief
// with the numbers needed to decide about enforcing.
func (u *FileAccessUsecase) GetSetting(ctx context.Context, kbID string, brief bool) (*domain.FileAccessResp, error) {
	modes, err := u.repo.GetModes(ctx)
	if err != nil {
		return nil, err
	}
	st, err := u.repo.GetBackfillState(ctx)
	if err != nil {
		return nil, err
	}
	resp := &domain.FileAccessResp{
		Mode:      modes.Of(kbID),
		Supported: u.supported(),
		Backfill:  domain.FileBackfill{Done: st.FinishedAt != nil, Scanned: st.Scanned, FinishedAt: st.FinishedAt},
		Denied:    []domain.FileDenyCount{},
		Unusable:  []domain.FileUnusableNode{},
	}
	if st.FinishedAt == nil {
		resp.Backfill.Phase = st.Phase
	}
	if brief {
		return resp, nil
	}
	if resp.Denied, err = u.deniedCounts(ctx, kbID); err != nil {
		return nil, err
	}
	releaseID, err := u.latestRelease(ctx, kbID)
	if err != nil {
		return nil, err
	}
	if resp.Unusable, err = u.repo.GetUnusableNodes(ctx, kbID, releaseID, fileUnusableNodes); err != nil {
		return nil, err
	}
	return resp, nil
}

// SetMode switches the mode of kbID, effective at once in this process.
// Enforcing needs the files of existing content registered
// (ErrFileBackfillPending); any mode but off needs files to be served by
// this service (ErrFileAccessUnsupported). Switching back is always
// possible.
func (u *FileAccessUsecase) SetMode(ctx context.Context, kbID string, mode domain.FileAccessMode, userID string) error {
	if !mode.Valid() {
		return fmt.Errorf("invalid file access mode %q", mode)
	}
	if mode != domain.FileAccessOff && !u.supported() {
		return ErrFileAccessUnsupported
	}
	if mode == domain.FileAccessEnforce {
		st, err := u.repo.GetBackfillState(ctx)
		if err != nil {
			return err
		}
		if st.FinishedAt == nil {
			return ErrFileBackfillPending
		}
	}
	if err := u.repo.SetMode(ctx, kbID, mode, userID); err != nil {
		return err
	}
	u.modeSwitched(kbID, mode)
	u.logger.Info("file access mode changed", log.String("kb_id", kbID), log.String("mode", string(mode)), log.String("user_id", userID))
	return nil
}

// timedCache is a small in-process cache; how long an entry is good depends
// on the entry.
type timedCache[V any] struct {
	mu  sync.Mutex
	max int
	m   map[string]timed[V]
}

func newTimedCache[V any](max int) *timedCache[V] {
	return &timedCache[V]{max: max, m: map[string]timed[V]{}}
}

func (c *timedCache[V]) get(key string, ttl func(V) time.Duration) (V, time.Time, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.m[key]
	if !ok || time.Since(e.at) >= ttl(e.value) {
		var zero V
		return zero, time.Time{}, false
	}
	return e.value, e.at, true
}

func (c *timedCache[V]) drop(key string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.m, key)
}

func (c *timedCache[V]) put(key string, value V, at time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.m) >= c.max {
		for k, e := range c.m {
			if time.Since(e.at) >= fileVerdictTTL {
				delete(c.m, k)
			}
		}
		if len(c.m) >= c.max {
			c.m = map[string]timed[V]{}
		}
	}
	c.m[key] = timed[V]{value, at}
}
