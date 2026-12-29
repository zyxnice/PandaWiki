package usecase

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
	"golang.org/x/crypto/bcrypt"
	"gorm.io/gorm"

	"github.com/chaitin/panda-wiki/config"
	"github.com/chaitin/panda-wiki/consts"
	"github.com/chaitin/panda-wiki/domain"
	"github.com/chaitin/panda-wiki/log"
	"github.com/chaitin/panda-wiki/pkg/ratelimit"
	"github.com/chaitin/panda-wiki/repo/pg"
	"github.com/chaitin/panda-wiki/store/cache"
	"github.com/chaitin/panda-wiki/utils"
)

const (
	// shareLinkVerifySlots: passwords checked (bcrypt) at the same time
	shareLinkVerifySlots = 4
	// shareLinkVisitQueue: visits waiting to be written; more are dropped
	shareLinkVisitQueue = 2000
	// shareLinkVisitBatch / shareLinkVisitFlush: visits are written this
	// many at a time, or this often
	shareLinkVisitBatch = 200
	shareLinkVisitFlush = 2 * time.Second
	// shareLinkFileTTL: how long "this file is in the scope of this link" is
	// reused for the pictures of a page
	shareLinkFileTTL = 2 * time.Second
	// where versions of nodes moved about were published (see
	// shareTree.published) is looked up shareLinkMovedBatch nodes per query,
	// at most shareLinkMovedLevels folders up (a deeper one is not found:
	// not shown), each knowledge base by one lookup at a time, which stops
	// after shareLinkLookupTimeout; shareLinkPublishedCache: versions
	// remembered
	shareLinkMovedBatch     = 200
	shareLinkMovedLevels    = 32
	shareLinkLookupTimeout  = 30 * time.Second
	shareLinkPublishedCache = 20000
)

// ShareLinkUsecase is everything about external share links
// (docs/adr/ADR-0002-external-share-links.md): deciding on every request of
// an outside visitor, the files they may open, and managing the links in the
// console.
type ShareLinkUsecase struct {
	repo       *pg.ShareLinkRepo
	files      *pg.FileAccessRepository
	nodeRepo   *pg.NodeRepository
	navRepo    *pg.NavRepository
	userRepo   *pg.UserRepository
	kbRepo     *pg.KnowledgeBaseRepository
	userAccess *pg.UserAccessRepository
	limiter    *ratelimit.ShareLinkLimiter
	keys       domain.ShareLinkKeys
	// secretProblem: why share links cannot be used ("" when they can)
	secretProblem string
	logger        *log.Logger
	now           func() time.Time

	verifySlots chan struct{}
	visits      chan *domain.ShareLinkVisit
	flushes     chan chan struct{}
	dropped     atomic.Int64
	lastDropLog atomic.Int64

	fileMu     sync.Mutex
	fileScopes map[string]shareFileScope

	// history: where versions were published (the repo; a stand-in in
	// tests). publishedAbove: by node version, the folders above the node
	// in the release the version was published in (nearest first, as far
	// as that release has them). A published version is never changed: it
	// is never stale (a version deleted with its document is not asked
	// for). lookups: by knowledge base and the roots of the links asked
	// about (publishedLookupKey), the lookup running.
	history        shareLinkHistory
	publishedMu    sync.Mutex
	publishedAbove map[string][]string
	lookups        map[string]*publishedLookup
}

// shareLinkHistory is what share links read of past releases.
type shareLinkHistory interface {
	GetFirstReleases(ctx context.Context, kbID string, nodes []*pg.ShareTreeNode) (map[string]string, error)
	GetReleaseParents(ctx context.Context, kbID string, releaseIDs, nodeIDs []string) ([]pg.ReleaseParent, error)
}

// publishedLookup is one lookup of where versions were published: found
// grows batch by batch; done is closed when it ended, with err if it did
// not find all of them.
type publishedLookup struct {
	done  chan struct{}
	found map[string][]string
	err   error
}

type shareFileScope struct {
	in bool
	at time.Time
}

func NewShareLinkUsecase(repo *pg.ShareLinkRepo, files *pg.FileAccessRepository, nodeRepo *pg.NodeRepository, navRepo *pg.NavRepository,
	userRepo *pg.UserRepository, kbRepo *pg.KnowledgeBaseRepository, userAccess *pg.UserAccessRepository, c *cache.Cache,
	cfg *config.Config, logger *log.Logger) *ShareLinkUsecase {
	u := &ShareLinkUsecase{
		repo:       repo,
		files:      files,
		nodeRepo:   nodeRepo,
		navRepo:    navRepo,
		userRepo:   userRepo,
		kbRepo:     kbRepo,
		userAccess: userAccess,
		limiter: ratelimit.NewShareLinkLimiter(c, ratelimit.ShareLinkLimits{
			ClientFailures: domain.ShareLinkClientFailures, ClientWindow: domain.ShareLinkClientFailureWindow,
			LinkFailures: domain.ShareLinkLinkFailures, LinkWindow: domain.ShareLinkLinkFailureWindow,
		}, logger),
		keys:          domain.NewShareLinkKeys(cfg.Auth.JWT.Secret),
		secretProblem: domain.ShareLinkSecretProblem(cfg.Auth.JWT.Secret),
		logger:        logger.WithModule("usecase.share_link"),
		now:           func() time.Time { return shareLinkTime(time.Now()) },
		verifySlots:   make(chan struct{}, shareLinkVerifySlots),
		visits:        make(chan *domain.ShareLinkVisit, shareLinkVisitQueue),
		flushes:       make(chan chan struct{}),
		fileScopes:    map[string]shareFileScope{},

		history:        repo,
		publishedAbove: map[string][]string{},
		lookups:        map[string]*publishedLookup{},
	}
	go u.writeVisits()
	return u
}

// ---- the shared tree ----

// shareTree is the latest release of a knowledge base with the live
// parents and permissions, as far as share links need it.
type shareTree struct {
	releaseID string
	nodes     map[string]*pg.ShareTreeNode
	// children: in the release; liveChildren: the released nodes below
	// each node now
	children, liveChildren map[string][]*pg.ShareTreeNode
	// above: folders above released nodes, in the release or now, that are
	// not in the release (never published), as they are now: their
	// permissions apply too
	above map[string]*pg.ShareTreeNode
	// published: for released nodes with a node moved since (ParentID is
	// not LiveParentID) above them in the release (themselves included), the
	// folders above them in the release their own version was published in,
	// nearest first (see publishedBelow)
	published map[string][]string
}

func newShareTree(releaseID string, nodes []*pg.ShareTreeNode) *shareTree {
	t := &shareTree{releaseID: releaseID, nodes: make(map[string]*pg.ShareTreeNode, len(nodes)),
		children: map[string][]*pg.ShareTreeNode{}, liveChildren: map[string][]*pg.ShareTreeNode{},
		above: map[string]*pg.ShareTreeNode{}, published: map[string][]string{}}
	for _, n := range nodes {
		t.nodes[n.ID] = n
		if n.ParentID != "" && n.ParentID != n.ID {
			t.children[n.ParentID] = append(t.children[n.ParentID], n)
		}
		if n.LiveParentID != "" && n.LiveParentID != n.ID {
			t.liveChildren[n.LiveParentID] = append(t.liveChildren[n.LiveParentID], n)
		}
	}
	for _, list := range t.children {
		sortShareNodes(list)
	}
	for _, list := range t.liveChildren {
		sortShareNodes(list)
	}
	return t
}

// sortShareNodes: in the order of the tree now.
func sortShareNodes(list []*pg.ShareTreeNode) {
	sort.SliceStable(list, func(i, j int) bool {
		if list[i].Position != list[j].Position {
			return list[i].Position < list[j].Position
		}
		return list[i].ID < list[j].ID
	})
}

// loadTree reads the tree of kbID for links to roots (what decides
// whether something moved about is shown under them).
func (u *ShareLinkUsecase) loadTree(ctx context.Context, kbID string, roots ...string) (*shareTree, error) {
	releaseID, nodes, err := u.repo.GetShareTree(ctx, kbID)
	if err != nil {
		return nil, err
	}
	t := newShareTree(releaseID, nodes)
	// the folders above, in the release or now, that the release does not
	// have, up to the top (usually none: one query per level that has some)
	missing := func(list []*pg.ShareTreeNode) []string {
		var ids []string
		for _, n := range list {
			for _, p := range []string{n.ParentID, n.LiveParentID} {
				if p != "" && t.nodes[p] == nil && t.above[p] == nil && !slices.Contains(ids, p) {
					ids = append(ids, p)
				}
			}
		}
		return ids
	}
	for ids := missing(nodes); len(ids) > 0; {
		live, err := u.repo.GetLiveNodes(ctx, kbID, ids)
		if err != nil {
			return nil, err
		}
		for _, n := range live {
			t.above[n.ID] = n
		}
		ids = missing(live)
	}
	if err := u.loadPublished(ctx, kbID, t, roots); err != nil {
		return nil, err
	}
	return t, nil
}

// loadPublished fills t.published for the nodes that need it (see
// needPublished; usually none), all of them before it returns, so what is
// shown and counted is never what a part of them gives: when they cannot
// all be found, it fails. Remembered by version, a batch at a time, so a
// lookup that fails or times out half way is taken up from there by the
// next one. Requests for the same knowledge base and roots at once share
// one lookup, which does not stop with the request that started it; one
// that gives up waiting stops alone; when it fails, those waiting for it
// fail too (no lookup each in turn).
func (u *ShareLinkUsecase) loadPublished(ctx context.Context, kbID string, t *shareTree, roots []string) error {
	need := t.needPublished(roots)
	if len(need) == 0 {
		return nil
	}
	key := publishedLookupKey(kbID, roots)
	for waited := false; ; waited = true {
		u.publishedMu.Lock()
		var todo []*pg.ShareTreeNode
		for _, n := range need {
			if _, ok := t.published[n.ID]; ok {
				continue
			}
			if above, ok := u.publishedAbove[n.VersionID]; ok {
				t.published[n.ID] = above
			} else {
				todo = append(todo, n)
			}
		}
		if len(todo) == 0 {
			u.publishedMu.Unlock()
			return nil
		}
		running := u.lookups[key]
		if running != nil && !waited {
			u.publishedMu.Unlock()
			select {
			case <-running.done:
				if running.err != nil {
					return running.err
				}
				// what it found (the remembered ones may have been
				// forgotten meanwhile); the rest, if any (the tree
				// changed meanwhile), on our own
				for _, n := range todo {
					if above, ok := running.found[n.VersionID]; ok {
						t.published[n.ID] = above
					}
				}
				continue
			case <-ctx.Done():
				return ctx.Err()
			}
		}
		l := &publishedLookup{done: make(chan struct{}), found: map[string][]string{}}
		if running == nil {
			u.lookups[key] = l
		}
		u.publishedMu.Unlock()
		go func() {
			lctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), shareLinkLookupTimeout)
			defer cancel()
			err := u.lookUpPublished(lctx, kbID, todo, func(found map[string][]string) {
				u.publishedMu.Lock()
				defer u.publishedMu.Unlock()
				if len(u.publishedAbove)+len(found) > shareLinkPublishedCache {
					u.publishedAbove = map[string][]string{}
				}
				maps.Copy(u.publishedAbove, found)
				maps.Copy(l.found, found)
			})
			u.publishedMu.Lock()
			if u.lookups[key] == l {
				delete(u.lookups, key)
			}
			l.err = err
			u.publishedMu.Unlock()
			close(l.done)
		}()
		select {
		case <-l.done:
			if l.err != nil {
				return l.err
			}
			for _, n := range todo {
				t.published[n.ID] = l.found[n.VersionID]
			}
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

// publishedLookupKey: requests sharing a lookup ask about the same nodes
// (those of the same roots), so the lookup covers what each waits for.
// What it finds is where versions were published, the same for every
// link: what each link shows is decided afterwards by its own scope.
func publishedLookupKey(kbID string, roots []string) string {
	sorted := slices.Clone(roots)
	slices.Sort(sorted)
	return kbID + "\x00" + strings.Join(slices.Compact(sorted), "\x00")
}

// needPublished: the released nodes for which where their version was
// published may decide whether they are shown under one of roots: those
// below a root now but not in the release (a node moved about on the way
// up). Not those the release has below the root (the release decides),
// nor those moved about elsewhere.
func (t *shareTree) needPublished(roots []string) []*pg.ShareTreeNode {
	var need []*pg.ShareTreeNode
	for _, n := range t.nodes {
		if n.VersionID == "" {
			continue
		}
		moved := false
		above := map[string]bool{}
		t.up(n, func(a *pg.ShareTreeNode) bool {
			moved = moved || a.ParentID != a.LiveParentID
			if a != n {
				above[a.ID] = true
			}
			return true
		})
		if !moved {
			continue // above it now is what is above in the release
		}
		below := false
		t.liveUp(n, func(a *pg.ShareTreeNode) bool {
			below = a != n && !above[a.ID] && slices.Contains(roots, a.ID)
			return !below
		})
		if below {
			need = append(need, n)
		}
	}
	slices.SortFunc(need, func(a, b *pg.ShareTreeNode) int { return strings.Compare(a.ID, b.ID) })
	return need
}

// lookUpPublished: for each version of nodes, the folders above the node
// in the release it was first in (nearest first, as far as that release
// has them; none when in no release). Its parent there is that of its
// version; the ones above are looked up in that release, one level of all
// of a batch at a time, until the top, a folder the release does not have,
// a loop, or shareLinkMovedLevels folders. Each batch found is handed to
// keep before the next is looked up.
func (u *ShareLinkUsecase) lookUpPublished(ctx context.Context, kbID string, nodes []*pg.ShareTreeNode, keep func(found map[string][]string)) error {
	type climb struct {
		n       *pg.ShareTreeNode
		release string
		at      string
		above   []string
		seen    map[string]bool
	}
	for start := 0; start < len(nodes); start += shareLinkMovedBatch {
		batch := nodes[start:min(start+shareLinkMovedBatch, len(nodes))]
		first, err := u.history.GetFirstReleases(ctx, kbID, batch)
		if err != nil {
			return err
		}
		found := make(map[string][]string, len(batch))
		var climbs []*climb
		for _, n := range batch {
			found[n.VersionID] = []string{}
			if r, ok := first[n.VersionID]; ok {
				climbs = append(climbs, &climb{n: n, release: r, at: n.ParentID, above: []string{}, seen: map[string]bool{n.ID: true}})
			}
		}
		for level := 0; len(climbs) > 0; level++ {
			var next []*climb
			var releases, ids []string
			for _, c := range climbs {
				if c.at == "" || c.seen[c.at] || level == shareLinkMovedLevels {
					found[c.n.VersionID] = c.above
					continue
				}
				c.seen[c.at] = true
				c.above = append(c.above, c.at)
				next = append(next, c)
				if !slices.Contains(releases, c.release) {
					releases = append(releases, c.release)
				}
				if !slices.Contains(ids, c.at) {
					ids = append(ids, c.at)
				}
			}
			if len(next) == 0 {
				break
			}
			rows, err := u.history.GetReleaseParents(ctx, kbID, releases, ids)
			if err != nil {
				return err
			}
			parents := make(map[[2]string]string, len(rows))
			for _, row := range rows {
				parents[[2]string{row.ReleaseID, row.NodeID}] = row.ParentID
			}
			climbs = nil
			for _, c := range next {
				if p, ok := parents[[2]string{c.release, c.at}]; ok {
					c.at = p
					climbs = append(climbs, c)
				} else {
					found[c.n.VersionID] = c.above // a folder that release does not have
				}
			}
		}
		keep(found)
	}
	return nil
}

// shareScope is what a link to one node shows.
type shareScope struct {
	// root is the shared node; nil when it is not published (or deleted) or
	// not shareable
	root *pg.ShareTreeNode
	// in: ids of the nodes shown, the root included
	in map[string]bool
	// kids: the nodes shown below each shown node, in order
	kids map[string][]*pg.ShareTreeNode
	// docs: documents shown; excluded: published documents below the root
	// in the release that are not
	docs, excluded int
}

// scope returns what a link to rootID shows, the one rule for its pages, its
// tree, its files and the console: the root and, below a folder, every
// published node that is shareable and whose folders up to the root are
// (domain.ShareLinkShareable; content open only to some members only with
// partial, the IncludePartial of the link). Nothing when the root or a
// folder above it is not shareable: what a restricted folder holds is not
// handed out by linking to it directly either.
//
// "Below" is below now (liveBelow) and also where it was published
// (releasedBelow): a node moved out of the folder is gone from the link at
// once, one moved in from outside is shown once published there, one moved
// about inside it stays shown. Only the release would hand out, until the
// next full publication, what was moved out (or below a closed folder), and
// also a part of it published alone (its folder is still below in the
// release the new document belongs to); only the tree now would hand out
// what was moved in before it is published there.
//
// A node is shown in its folder of the release, or, when that one is not
// shown (moved out since), in its folder now; when neither is shown, it is
// not either.
func (t *shareTree) scope(rootID string, partial bool) shareScope {
	s := shareScope{in: map[string]bool{}, kids: map[string][]*pg.ShareTreeNode{}}
	root, ok := t.nodes[rootID]
	if !ok {
		return s
	}
	if !t.shareableUp(root, partial) {
		s.excluded = t.countDocs(rootID, map[string]bool{})
		return s
	}
	s.root = root
	s.in[rootID] = true
	if root.Type == domain.NodeTypeDocument {
		s.docs = 1
		return s
	}
	// what may be shown: below the root in the release or now
	var below []*pg.ShareTreeNode
	seen := map[string]bool{rootID: true}
	for queue := []string{rootID}; len(queue) > 0; queue = queue[1:] {
		for _, list := range [][]*pg.ShareTreeNode{t.children[queue[0]], t.liveChildren[queue[0]]} {
			for _, c := range list {
				if !seen[c.ID] {
					seen[c.ID] = true
					below = append(below, c)
					queue = append(queue, c.ID)
				}
			}
		}
	}
	const (
		shown = iota + 1
		hidden
	)
	state := map[string]int{rootID: shown}
	parent := map[string]string{}
	var show func(n *pg.ShareTreeNode) bool
	show = func(n *pg.ShareTreeNode) bool {
		if state[n.ID] != 0 {
			return state[n.ID] == shown
		}
		// hidden until shown: met again on the way up (a loop in the
		// data), it is not
		state[n.ID] = hidden
		if domain.ShareLinkShareable(n.Permissions, partial) && t.liveBelow(n, rootID, partial) && t.releasedBelow(n, rootID, partial) {
			for _, p := range []string{n.ParentID, n.LiveParentID} {
				if pn := t.nodes[p]; pn != nil && show(pn) {
					state[n.ID], parent[n.ID] = shown, p
					break
				}
			}
		}
		return state[n.ID] == shown
	}
	for _, n := range below {
		if show(n) {
			s.in[n.ID] = true
			if n.Type == domain.NodeTypeDocument {
				s.docs++
			}
		}
	}
	for _, n := range below {
		if s.in[n.ID] {
			s.kids[parent[n.ID]] = append(s.kids[parent[n.ID]], n)
		}
	}
	for _, list := range s.kids {
		sortShareNodes(list)
	}
	// published below the root, not shown: moved out or restricted
	visited := map[string]bool{rootID: true}
	for queue := []string{rootID}; len(queue) > 0; queue = queue[1:] {
		for _, c := range t.children[queue[0]] {
			if !visited[c.ID] {
				visited[c.ID] = true
				queue = append(queue, c.ID)
				if c.Type == domain.NodeTypeDocument && !s.in[c.ID] {
					s.excluded++
				}
			}
		}
	}
	return s
}

// releasedBelow: n is below rootID where it was published, and every folder
// above it in the release is shareable (a closed folder closes all below
// it, see shareableUp). Where it was published is the release, or, when a
// node above it there (itself included) was moved since, where its own
// version was published (publishedBelow): a document taken out of a folder
// that was moved out and published there afterwards was published below
// the root, though the release now has it in that folder; one published in
// a folder outside was not, even if the folder itself was once published
// below the root and is moved back in. False when not known for sure.
func (t *shareTree) releasedBelow(n *pg.ShareTreeNode, rootID string, partial bool) bool {
	below, ok := t.publishedBelow(n, rootID, partial), true
	known := t.up(n, func(a *pg.ShareTreeNode) bool {
		if a.ID == rootID {
			below = true
			return false
		}
		if !domain.ShareLinkShareable(a.Permissions, partial) {
			ok = false
			return false
		}
		return true
	})
	return known && ok && below
}

// publishedBelow: the version of n was published below rootID, every folder
// between them still there and shareable. False when not looked up (see
// shareTree.published), or that release does not have all the folders up
// to rootID.
func (t *shareTree) publishedBelow(n *pg.ShareTreeNode, rootID string, partial bool) bool {
	for _, id := range t.published[n.ID] {
		if id == rootID {
			return true
		}
		f := t.nodes[id]
		if f == nil {
			f = t.above[id]
		}
		if f == nil || !domain.ShareLinkShareable(f.Permissions, partial) {
			return false
		}
	}
	return false
}

// shareableUp: n and every folder above it are shareable (also those above
// the shared root: a closed folder closes all below it). The folders above
// are those of the release, and above them those never published, as they
// are now, and also the folders above it now. When that is not known for
// sure, nothing is shared: a folder above is gone, or the parents go round
// in a loop (a folder moved below one of its own, with only some of them
// published since), where what is "below" may be what is really above.
func (t *shareTree) shareableUp(n *pg.ShareTreeNode, partial bool) bool {
	ok := true
	shareable := func(n *pg.ShareTreeNode) bool {
		ok = domain.ShareLinkShareable(n.Permissions, partial)
		return ok
	}
	if !t.up(n, shareable) || !ok {
		return false
	}
	return t.liveUp(n, shareable) && ok
}

// liveBelow: n is below rootID now, and every folder between them is
// shareable now (n itself too). False when its folders now are not known
// for sure.
func (t *shareTree) liveBelow(n *pg.ShareTreeNode, rootID string, partial bool) bool {
	below := false
	known := t.liveUp(n, func(a *pg.ShareTreeNode) bool {
		if a.ID == rootID {
			below = true
			return false
		}
		return domain.ShareLinkShareable(a.Permissions, partial)
	})
	return known && below
}

// settled: the folders above n, in the release and now, are known for sure.
func (t *shareTree) settled(n *pg.ShareTreeNode) bool {
	all := func(*pg.ShareTreeNode) bool { return true }
	return t.up(n, all) && t.liveUp(n, all)
}

// up calls fn with n and each folder above it in the release until fn
// returns false; false when the folders above are not known for sure: one
// is gone, or the parents go round in a loop.
func (t *shareTree) up(n *pg.ShareTreeNode, fn func(*pg.ShareTreeNode) bool) bool {
	return t.climb(n, func(n *pg.ShareTreeNode) string { return n.ParentID }, fn)
}

// liveUp is up with the folders above n now.
func (t *shareTree) liveUp(n *pg.ShareTreeNode, fn func(*pg.ShareTreeNode) bool) bool {
	return t.climb(n, func(n *pg.ShareTreeNode) string { return n.LiveParentID }, fn)
}

func (t *shareTree) climb(n *pg.ShareTreeNode, parent func(*pg.ShareTreeNode) string, fn func(*pg.ShareTreeNode) bool) bool {
	seen := map[string]bool{}
	for {
		if seen[n.ID] {
			return false
		}
		seen[n.ID] = true
		p := parent(n)
		if !fn(n) || p == "" {
			return true
		}
		next := t.nodes[p]
		if next == nil {
			next = t.above[p]
		}
		if next == nil {
			return false
		}
		n = next
	}
}

// countDocs counts the documents of the subtree of id (itself included).
func (t *shareTree) countDocs(id string, seen map[string]bool) int {
	visited := map[string]bool{}
	var count func(id string) int
	count = func(id string) int {
		if visited[id] || seen[id] {
			return 0
		}
		visited[id] = true
		n := 0
		if node, ok := t.nodes[id]; ok && node.Type == domain.NodeTypeDocument {
			n = 1
		}
		for _, c := range t.children[id] {
			n += count(c.ID)
		}
		return n
	}
	return count(id)
}

// treeBelow returns the shown nodes below id as a tree.
func (t *shareTree) treeBelow(id string, s shareScope) []*domain.ShareLinkTreeNode {
	out := []*domain.ShareLinkTreeNode{}
	for _, c := range s.kids[id] {
		if c.ID == s.root.ID {
			continue
		}
		n := &domain.ShareLinkTreeNode{ID: c.ID, Name: c.Name, Type: c.Type, Emoji: c.Emoji}
		if c.Type == domain.NodeTypeFolder {
			n.Children = t.treeBelow(c.ID, s)
		}
		out = append(out, n)
	}
	return out
}

// location names the nav and the folders above id in the release.
func (t *shareTree) location(id string, navs map[string]string) string {
	n, ok := t.nodes[id]
	if !ok {
		return ""
	}
	var parts []string
	seen := map[string]bool{id: true}
	for p := n.ParentID; p != "" && !seen[p]; {
		seen[p] = true
		pn, ok := t.nodes[p]
		if !ok {
			break
		}
		parts = append([]string{pn.Name}, parts...)
		p = pn.ParentID
	}
	if nav := navs[n.NavID]; nav != "" {
		parts = append([]string{nav}, parts...)
	}
	return strings.Join(parts, " / ")
}

// ---- requests of outside visitors ----

// ShareLinkRequest is a request of a visitor on /share/v1/link/*.
type ShareLinkRequest struct {
	// KBID: the site the request came through (X-KB-ID)
	KBID string
	// Token: X-Share-Token
	Token string
	// Cookie returns the value of a cookie of the request, "" without it
	Cookie    func(name string) string
	IP        string
	UserAgent string
}

// ShareLinkGrant is a session cookie to set.
type ShareLinkGrant struct {
	Name   string
	Value  string
	MaxAge int
}

// authorize finds the link of the request and checks that it may be used
// now: steps 1 to 4 of ADR-0002 "每个请求在后端校验".
func (u *ShareLinkUsecase) authorize(ctx context.Context, kbID, token string) (*pg.ShareLinkAuthRow, *domain.PWResponseErrCode, error) {
	if !u.keys.Ready() {
		return nil, &domain.ErrCodeShareLinkDisabled, nil
	}
	if kbID == "" || !domain.ValidShareLinkToken(token) {
		return nil, &domain.ErrCodeShareLinkNotFound, nil
	}
	row, err := u.repo.GetAuthRow(ctx, domain.ShareLinkTokenHash(token))
	if err != nil {
		return nil, nil, err
	}
	return row, u.usable(row, kbID), nil
}

// usable: nil when row (of the site siteKB) may be used now, else why not.
func (u *ShareLinkUsecase) usable(row *pg.ShareLinkAuthRow, siteKB string) *domain.PWResponseErrCode {
	switch {
	case row == nil || row.KBID != siteKB || row.Access == nil:
		return &domain.ErrCodeShareLinkNotFound
	case row.Access.IsForbidden || !row.Enabled || row.DisabledAt != nil:
		return &domain.ErrCodeShareLinkDisabled
	case row.Expired(u.now()):
		return &domain.ErrCodeShareLinkExpired
	}
	return nil
}

// sessionOK: the request has a current session of link l.
func (u *ShareLinkUsecase) sessionOK(req ShareLinkRequest, l *domain.ShareLink) bool {
	if req.Cookie == nil {
		return false
	}
	s, ok := u.keys.ParseSession(l.ID, req.Cookie(domain.ShareLinkCookieName(l.ID)), u.now())
	return ok && s.Version == l.SessionVersion
}

// grant opens a session of l: ShareLinkSessionTTL, never beyond the link.
func (u *ShareLinkUsecase) grant(l *domain.ShareLink) *ShareLinkGrant {
	now := u.now()
	exp := now.Add(domain.ShareLinkSessionTTL)
	if l.ExpiresAt != nil && l.ExpiresAt.Before(exp) {
		exp = *l.ExpiresAt
	}
	maxAge := int(exp.Sub(now).Seconds())
	if maxAge < 1 {
		maxAge = 1
	}
	return &ShareLinkGrant{
		Name:   domain.ShareLinkCookieName(l.ID),
		Value:  u.keys.SessionValue(domain.ShareLinkSession{LinkID: l.ID, Version: l.SessionVersion, ExpiresAt: exp}),
		MaxAge: maxAge,
	}
}

// Open is the first request of a visitor: whether the password is needed,
// else the shared root and its tree. An anonymous link gets a session (for
// its pictures) unless the request has one.
func (u *ShareLinkUsecase) Open(ctx context.Context, req ShareLinkRequest) (*domain.ShareLinkOpenResp, *ShareLinkGrant, *domain.PWResponseErrCode, error) {
	row, code, err := u.authorize(ctx, req.KBID, req.Token)
	if err != nil || code != nil {
		return nil, nil, code, err
	}
	tree, err := u.loadTree(ctx, row.KBID, row.NodeID)
	if err != nil {
		return nil, nil, nil, err
	}
	s := tree.scope(row.NodeID, row.IncludePartial)
	if s.root == nil {
		return nil, nil, &domain.ErrCodeShareLinkUnavailable, nil
	}
	hasSession := u.sessionOK(req, &row.ShareLink)
	if row.HasPassword() && !hasSession {
		return &domain.ShareLinkOpenResp{NeedPassword: true}, nil, nil, nil
	}
	var g *ShareLinkGrant
	if !hasSession {
		g = u.grant(&row.ShareLink)
	}
	resp := &domain.ShareLinkOpenResp{LinkID: row.ID, RootID: s.root.ID, RootType: s.root.Type, Name: s.root.Name, ExpiresAt: row.ExpiresAt}
	if s.root.Type == domain.NodeTypeFolder {
		resp.Tree = tree.treeBelow(s.root.ID, s)
	}
	return resp, g, nil, nil
}

// Verify checks the password of the link of req; a session to set when it
// is right. retryAfter is set with ErrCodeShareLinkTooMany.
func (u *ShareLinkUsecase) Verify(ctx context.Context, req ShareLinkRequest, password string) (g *ShareLinkGrant, code *domain.PWResponseErrCode, retryAfter time.Duration, err error) {
	row, code, err := u.authorize(ctx, req.KBID, req.Token)
	if err != nil || code != nil {
		return nil, code, 0, err
	}
	if !row.HasPassword() {
		return u.grant(&row.ShareLink), nil, 0, nil
	}
	if password == "" || len(password) > 4*domain.ShareLinkPasswordMax {
		// never compared, so not counted
		wait, err := u.limiter.Blocked(ctx, row.ID, passwordVersion(row.PasswordHash), req.IP)
		if err != nil {
			return nil, nil, 0, err
		}
		if wait > 0 {
			return nil, &domain.ErrCodeShareLinkTooMany, wait, nil
		}
		return nil, &domain.ErrCodeShareLinkWrongPassword, 0, nil
	}
	// counted before the comparison, so tries sent at once cannot all be
	// compared before any of them is counted; given back when right
	try, wait, err := u.limiter.Take(ctx, row.ID, passwordVersion(row.PasswordHash), req.IP)
	if err != nil {
		return nil, nil, 0, err
	}
	if wait > 0 {
		return nil, &domain.ErrCodeShareLinkTooMany, wait, nil
	}
	ok, err := u.checkPassword(ctx, try.CompareBy(), row.PasswordHash, password)
	if err != nil {
		try.GiveBack(ctx) // not compared
		return nil, nil, 0, err
	}
	if !ok {
		try.Wrong(ctx) // stays counted
		u.record(row.ShareLink, domain.ShareLinkVisitWrongPassword, "", req)
		return nil, &domain.ErrCodeShareLinkWrongPassword, 0, nil
	}
	try.GiveBack(ctx)
	return u.grant(&row.ShareLink), nil, 0, nil
}

// shareLinkTime: t as the databases keep it (microseconds). Times written to
// share_links are also returned (updated_at of a new link) and sent back on
// the next save to be compared with the stored one; with the nanoseconds of
// time.Now on Linux they would never be equal.
func shareLinkTime(t time.Time) time.Time { return t.Truncate(time.Microsecond) }

// passwordVersion names the password of a link for the wrong-password
// counters: it changes with every new password (bcrypt hashes are salted),
// without telling anything about it.
func passwordVersion(hash string) string {
	sum := sha256.Sum256([]byte("share-link-password-version\n" + hash))
	return hex.EncodeToString(sum[:6])
}

// checkPassword compares in one of the bounded slots (bcrypt is slow on
// purpose), if one is free by "by" (ShareLinkTry.CompareBy: the try counts
// as being compared only for a while); otherwise it does not compare.
func (u *ShareLinkUsecase) checkPassword(ctx context.Context, by time.Time, hash, password string) (bool, error) {
	wait, cancel := context.WithDeadline(ctx, by)
	defer cancel()
	select {
	case u.verifySlots <- struct{}{}:
	case <-wait.Done():
		return false, fmt.Errorf("wait to check share link password: %w", wait.Err())
	}
	defer func() { <-u.verifySlots }()
	err := bcrypt.CompareHashAndPassword([]byte(hash), []byte(password))
	if errors.Is(err, bcrypt.ErrMismatchedHashAndPassword) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("check share link password: %w", err)
	}
	return true, nil
}

// Node returns the published version of node id, if the link of req shows
// it, and records the visit.
func (u *ShareLinkUsecase) Node(ctx context.Context, req ShareLinkRequest, id string) (*domain.ShareLinkNodeResp, *domain.PWResponseErrCode, error) {
	row, code, err := u.authorize(ctx, req.KBID, req.Token)
	if err != nil || code != nil {
		return nil, code, err
	}
	if row.HasPassword() && !u.sessionOK(req, &row.ShareLink) {
		return nil, &domain.ErrCodeShareLinkNeedPassword, nil
	}
	tree, err := u.loadTree(ctx, row.KBID, row.NodeID)
	if err != nil {
		return nil, nil, err
	}
	s := tree.scope(row.NodeID, row.IncludePartial)
	if s.root == nil {
		return nil, &domain.ErrCodeShareLinkUnavailable, nil
	}
	if !s.in[id] {
		return nil, &domain.ErrCodeShareLinkOutOfScope, nil
	}
	node, err := u.nodeRepo.GetNodeReleaseDetailByKBIDAndID(ctx, row.KBID, id)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, &domain.ErrCodeShareLinkOutOfScope, nil // deleted meanwhile
	}
	if err != nil {
		return nil, nil, err
	}
	resp := &domain.ShareLinkNodeResp{
		LinkID: row.ID, ID: id, Name: node.Name, Type: node.Type, Content: node.Content, ContentType: node.Meta.ContentType,
		Summary: node.Meta.Summary, Emoji: node.Meta.Emoji, UpdatedAt: node.UpdatedAt,
	}
	if node.Type == domain.NodeTypeFolder {
		resp.Content = ""
		resp.Children = tree.treeBelow(id, s)
	} else if resp.ContentType != domain.ContentTypeMD && !utils.IsLikelyHTML(resp.Content) {
		resp.Content = markdownToSafeHTML(resp.Content)
	}
	u.record(row.ShareLink, domain.ShareLinkVisitView, id, req)
	return resp, nil, nil
}

// ShareFileSession is a session cookie of a request for a file.
type ShareFileSession struct {
	LinkID string
	Value  string
}

// FileSessions picks the share sessions out of the cookies of a request
// (at most domain.ShareLinkSessionCookies): the one of the link viewing
// (ShareLinkViewingCookie, "" if none) first, then the others in the order
// of their names, so that the same cookies give the same choice every time.
func FileSessions(cookies map[string]string, viewing string) []ShareFileSession {
	var all []ShareFileSession
	for name, value := range cookies {
		id, ok := strings.CutPrefix(name, domain.ShareLinkCookiePrefix)
		if !ok || !domain.ValidShareLinkID(id) {
			continue
		}
		all = append(all, ShareFileSession{LinkID: id, Value: value})
	}
	sort.Slice(all, func(i, j int) bool {
		if (all[i].LinkID == viewing) != (all[j].LinkID == viewing) {
			return all[i].LinkID == viewing
		}
		return all[i].LinkID < all[j].LinkID
	})
	if len(all) > domain.ShareLinkSessionCookies {
		all = all[:domain.ShareLinkSessionCookies]
	}
	return all
}

// MayOpenFile reports whether one of sessions, on the site of siteKB, lets
// its visitor open the uploaded file keyHash that belongs to own: the link is
// usable now and a document it shows uses the file in the latest release.
// Only asked once the rules of attachment access control refused the file.
func (u *ShareLinkUsecase) MayOpenFile(ctx context.Context, siteKB, keyHash string, own domain.FileOwnership, sessions []ShareFileSession) (bool, error) {
	if !u.keys.Ready() || siteKB == "" || !own.BelongsTo(siteKB) {
		return false, nil
	}
	for _, fs := range sessions {
		s, ok := u.keys.ParseSession(fs.LinkID, fs.Value, u.now())
		if !ok {
			continue
		}
		row, err := u.repo.GetAuthRowByID(ctx, fs.LinkID)
		if err != nil {
			return false, err
		}
		if u.usable(row, siteKB) != nil || s.Version != row.SessionVersion {
			continue
		}
		in, err := u.fileInScope(ctx, row, keyHash)
		if err != nil {
			return false, err
		}
		if in {
			return true, nil
		}
	}
	return false, nil
}

func (u *ShareLinkUsecase) fileInScope(ctx context.Context, row *pg.ShareLinkAuthRow, keyHash string) (bool, error) {
	id := fmt.Sprintf("%s|%s|%t|%s", row.KBID, row.NodeID, row.IncludePartial, keyHash)
	now := u.now()
	u.fileMu.Lock()
	if c, ok := u.fileScopes[id]; ok && now.Sub(c.at) < shareLinkFileTTL {
		u.fileMu.Unlock()
		return c.in, nil
	}
	u.fileMu.Unlock()
	tree, err := u.loadTree(ctx, row.KBID, row.NodeID)
	if err != nil || tree.releaseID == "" {
		return false, err
	}
	s := tree.scope(row.NodeID, row.IncludePartial)
	in := false
	if s.root != nil {
		after := ""
		for !in {
			refs, err := u.files.GetPublishedRefs(ctx, row.KBID, tree.releaseID, keyHash, after, filePublishedPage)
			if err != nil {
				return false, err
			}
			for _, r := range refs {
				if s.in[r.NodeID] {
					in = true
					break
				}
			}
			if len(refs) < filePublishedPage {
				break
			}
			after = refs[len(refs)-1].RefID
		}
	}
	u.fileMu.Lock()
	if len(u.fileScopes) > 10000 {
		u.fileScopes = map[string]shareFileScope{}
	}
	u.fileScopes[id] = shareFileScope{in: in, at: now}
	u.fileMu.Unlock()
	return in, nil
}

// ---- visits ----

// record queues a visit; dropped when the queue is full.
func (u *ShareLinkUsecase) record(l domain.ShareLink, kind domain.ShareLinkVisitKind, nodeID string, req ShareLinkRequest) {
	v := &domain.ShareLinkVisit{
		LinkID: l.ID, KBID: l.KBID, Kind: kind, NodeID: nodeID, IP: domain.TruncateRunes(req.IP, 64),
		Browser: domain.ShareLinkBrowser(req.UserAgent), UserAgent: domain.TruncateRunes(req.UserAgent, 255), CreatedAt: u.now(),
	}
	select {
	case u.visits <- v:
	default:
		n := u.dropped.Add(1)
		now := time.Now().Unix()
		if prev := u.lastDropLog.Load(); now-prev >= 60 && u.lastDropLog.CompareAndSwap(prev, now) {
			u.logger.Warn("share link visits dropped, the queue is full", log.Int64("dropped", n))
		}
	}
}

// FlushVisits writes the queued visits now (for tests and shutdown).
func (u *ShareLinkUsecase) FlushVisits() {
	done := make(chan struct{})
	u.flushes <- done
	<-done
}

func (u *ShareLinkUsecase) writeVisits() {
	ticker := time.NewTicker(shareLinkVisitFlush)
	defer ticker.Stop()
	var batch []*domain.ShareLinkVisit
	flush := func() {
		if len(batch) == 0 {
			return
		}
		counts := map[string]pg.ShareLinkCounts{}
		for _, v := range batch {
			c := counts[v.LinkID]
			switch v.Kind {
			case domain.ShareLinkVisitView:
				c.Views++
				if v.CreatedAt.After(c.LastVisit) {
					c.LastVisit = v.CreatedAt
				}
			case domain.ShareLinkVisitWrongPassword:
				c.Failures++
			}
			counts[v.LinkID] = c
		}
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		if err := u.repo.RecordVisits(ctx, batch, counts); err != nil {
			u.logger.Error("write share link visits failed", log.Int("visits", len(batch)), log.Error(err))
		}
		cancel()
		batch = nil
	}
	for {
		select {
		case v := <-u.visits:
			batch = append(batch, v)
			if len(batch) >= shareLinkVisitBatch {
				flush()
			}
		case <-ticker.C:
			flush()
		case done := <-u.flushes:
			for drained := false; !drained; {
				select {
				case v := <-u.visits:
					batch = append(batch, v)
				default:
					drained = true
				}
			}
			flush()
			close(done)
		}
	}
}

// ---- console ----

// shareLinkRights is what a console account may do in a knowledge base
// (the route already checked document management).
type shareLinkRights struct {
	userID string
	// full: full control of the knowledge base or system administrator
	full bool
}

func (u *ShareLinkUsecase) rights(kbID, userID string) (shareLinkRights, error) {
	full, err := u.userAccess.ValidateKBPerm(kbID, userID, consts.UserKBPermissionFullControl)
	if err != nil {
		// not a member with full control (no row): not an error here
		full = false
	}
	return shareLinkRights{userID: userID, full: full}, nil
}

// manages: may disable and delete l (its creator, also after losing full
// control).
func (r shareLinkRights) manages(l *domain.ShareLink) bool {
	return r.full || (r.userID != "" && l.CreatorID == r.userID)
}

// changes: may change, enable and copy l. A link that shows content open
// only to some members stays with full control and system administrators.
func (r shareLinkRights) changes(l *domain.ShareLink) bool {
	return r.full || (!l.IncludePartial && r.manages(l))
}

// Setting returns the switch of kbID as the caller sees it.
func (u *ShareLinkUsecase) Setting(ctx context.Context, kbID, userID string) (*domain.ShareLinkSettingResp, error) {
	on, err := u.repo.Enabled(ctx, kbID)
	if err != nil {
		return nil, err
	}
	r, err := u.rights(kbID, userID)
	if err != nil {
		return nil, err
	}
	resp := &domain.ShareLinkSettingResp{Enabled: on, Available: u.keys.Ready(), CanChange: r.full, CanSeeIP: r.full}
	if !resp.Available {
		resp.Unavailable = u.secretProblem + "，不能使用对外分享。请联系运维把 JWT_SECRET 换成至少 32 个字符的随机值（如 openssl rand -hex 32）后重启；更换后所有人需要重新登录"
	}
	return resp, nil
}

// SetEnabled switches share links of kbID on or off (full control, checked
// by the route) and records it.
func (u *ShareLinkUsecase) SetEnabled(ctx context.Context, kbID string, enabled bool, userID string) error {
	if enabled && !u.keys.Ready() {
		return domain.ErrShareLinkNoSecret
	}
	if err := u.repo.SetEnabled(ctx, kbID, enabled, userID, u.now()); err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return domain.ErrShareLinkKBNotFound
		}
		return err
	}
	u.logger.Info("share links switched", log.String("kb_id", kbID), log.Any("enabled", enabled), log.String("user_id", userID))
	return u.audit(ctx, &domain.ShareLinkAudit{KBID: kbID, Action: domain.ShareLinkActionSwitch, ActorID: userID}, domain.ShareLinkAuditDetail{Enabled: &enabled})
}

// audit writes a record of something done outside a link's own transaction.
func (u *ShareLinkUsecase) audit(ctx context.Context, a *domain.ShareLinkAudit, d domain.ShareLinkAuditDetail) error {
	u.fillAudit(a, d)
	if err := u.repo.CreateAudit(ctx, a); err != nil {
		return fmt.Errorf("record share link action: %w", err)
	}
	return nil
}

func (u *ShareLinkUsecase) fillAudit(a *domain.ShareLinkAudit, d domain.ShareLinkAuditDetail) {
	a.ID = uuid.NewString()
	a.CreatedAt = u.now()
	b, _ := json.Marshal(d)
	a.Detail = string(b)
}

func linkAudit(l *domain.ShareLink, action domain.ShareLinkAction, actor string) *domain.ShareLinkAudit {
	return &domain.ShareLinkAudit{KBID: l.KBID, LinkID: l.ID, NodeID: l.NodeID, NodeName: l.NodeName, TokenPrefix: l.TokenPrefix, Action: action, ActorID: actor}
}

func linkDetail(l *domain.ShareLink) domain.ShareLinkAuditDetail {
	d := domain.ShareLinkAuditDetail{NodeType: l.NodeType, ExpiresAt: l.ExpiresAt, Permanent: l.ExpiresAt == nil, Access: domain.ShareLinkAccessAnonymous,
		IncludePartial: l.IncludePartial}
	if l.HasPassword() {
		d.Access = domain.ShareLinkAccessPassword
	}
	return d
}

// Preview tells what a link to nodeID would show now, without and with
// include_partial, and whether the caller can create one.
func (u *ShareLinkUsecase) Preview(ctx context.Context, kbID, nodeID, userID string) (*domain.ShareLinkPreviewResp, error) {
	r, err := u.rights(kbID, userID)
	if err != nil {
		return nil, err
	}
	live, err := u.nodeRepo.GetByID(ctx, nodeID, kbID)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, domain.ErrShareLinkNodeNotFound
	}
	if err != nil {
		return nil, err
	}
	tree, err := u.loadTree(ctx, kbID, nodeID)
	if err != nil {
		return nil, err
	}
	resp := &domain.ShareLinkPreviewResp{NodeID: nodeID, Name: live.Name, Type: live.Type, SuggestedPassword: domain.NewShareLinkPassword(8),
		CanIncludePartial: r.full}
	s, wide := tree.scope(nodeID, false), tree.scope(nodeID, true)
	resp.VisibleDocs, resp.ExcludedDocs = s.docs, s.excluded
	resp.PartialVisibleDocs, resp.PartialExcludedDocs = wide.docs, wide.excluded
	resp.PartialRequired = s.root == nil && wide.root != nil
	switch {
	case tree.nodes[nodeID] == nil:
		resp.Reason = domain.ErrShareLinkUnpublished.Error()
	case !tree.settled(tree.nodes[nodeID]):
		resp.Reason = domain.ErrShareLinkUnsettled.Error()
	case wide.root == nil:
		resp.Reason = domain.ErrShareLinkRestricted.Error()
	case resp.PartialRequired && !r.full:
		resp.Reason = domain.ErrShareLinkPartialRight.Error()
	default:
		resp.Shareable = true
		resp.Name = wide.root.Name
	}
	return resp, nil
}

// checkPartial: whether the caller of preview may make a link to its node
// with includePartial and confirm. Content open only to some members (the
// node, a folder above it, or what includePartial adds below) goes out only
// by full control or a system administrator who confirmed it.
func checkPartial(preview *domain.ShareLinkPreviewResp, includePartial, confirm bool) error {
	switch {
	case !includePartial && preview.PartialRequired, includePartial && !preview.CanIncludePartial:
		if !preview.CanIncludePartial {
			return domain.ErrShareLinkPartialRight
		}
		return domain.ErrShareLinkPartial
	case includePartial && !confirm:
		return domain.ErrShareLinkPartial
	}
	return nil
}

// validExpiry checks the expiry of a request.
func (u *ShareLinkUsecase) validExpiry(permanent bool, at *time.Time) (*time.Time, error) {
	if permanent == (at != nil) {
		return nil, domain.ErrShareLinkExpiryChoice
	}
	if permanent {
		return nil, nil
	}
	now := u.now()
	if !at.After(now) || at.After(now.Add(domain.ShareLinkMaxLifetime)) {
		return nil, domain.ErrShareLinkExpiry
	}
	t := at.UTC()
	return &t, nil
}

// hashPassword returns the bcrypt hash and the sealed copy of password.
func (u *ShareLinkUsecase) hashPassword(ctx context.Context, password string) (hash, sealed string, err error) {
	if err := domain.ShareLinkPasswordProblem(password); err != nil {
		return "", "", err
	}
	select {
	case u.verifySlots <- struct{}{}:
	case <-ctx.Done():
		return "", "", ctx.Err()
	}
	h, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	<-u.verifySlots
	if err != nil {
		return "", "", fmt.Errorf("hash share link password: %w", err)
	}
	sealed, err = u.keys.Seal(password)
	if err != nil {
		return "", "", fmt.Errorf("seal share link password: %w", err)
	}
	return string(h), sealed, nil
}

// Create makes a link (document management and the switch on; the route
// checked the permission).
func (u *ShareLinkUsecase) Create(ctx context.Context, req *domain.CreateShareLinkReq, userID string) (*domain.CreateShareLinkResp, error) {
	if !u.keys.Ready() {
		return nil, domain.ErrShareLinkNoSecret
	}
	on, err := u.repo.Enabled(ctx, req.KBID)
	if err != nil {
		return nil, err
	}
	if !on {
		return nil, domain.ErrShareLinkOff
	}
	expiresAt, err := u.validExpiry(req.Permanent, req.ExpiresAt)
	if err != nil {
		return nil, err
	}
	if req.Access == domain.ShareLinkAccessAnonymous && expiresAt == nil && !req.ConfirmOpen {
		return nil, domain.ErrShareLinkConfirmOpen
	}
	preview, err := u.Preview(ctx, req.KBID, req.NodeID, userID)
	if err != nil {
		return nil, err
	}
	switch preview.Reason {
	case domain.ErrShareLinkUnpublished.Error():
		return nil, domain.ErrShareLinkUnpublished
	case domain.ErrShareLinkRestricted.Error():
		return nil, domain.ErrShareLinkRestricted
	case domain.ErrShareLinkUnsettled.Error():
		return nil, domain.ErrShareLinkUnsettled
	}
	if err := checkPartial(preview, req.IncludePartial, req.ConfirmPartial); err != nil {
		return nil, err
	}
	token, err := domain.NewShareLinkToken()
	if err != nil {
		return nil, err
	}
	sealedToken, err := u.keys.Seal(token)
	if err != nil {
		return nil, fmt.Errorf("seal share link token: %w", err)
	}
	now := u.now()
	creator := ""
	if c, err := u.userRepo.GetUser(ctx, userID); err == nil {
		creator = domain.TruncateRunes(c.Account, 255)
	}
	l := &domain.ShareLink{
		ID: domain.NewShareLinkID(), KBID: req.KBID, NodeID: req.NodeID, NodeName: preview.Name, NodeType: preview.Type,
		TokenHash: domain.ShareLinkTokenHash(token), TokenPrefix: token[:domain.ShareLinkTokenPrefixLen], TokenCipher: sealedToken,
		ExpiresAt: expiresAt, IncludePartial: req.IncludePartial, SessionVersion: 1, CreatorID: userID, CreatorAccount: creator, UpdatedBy: userID, CreatedAt: now, UpdatedAt: now,
	}
	password := ""
	if req.Access == domain.ShareLinkAccessPassword {
		password = req.Password
		if l.PasswordHash, l.PasswordCipher, err = u.hashPassword(ctx, password); err != nil {
			return nil, err
		}
	}
	a := linkAudit(l, domain.ShareLinkActionCreate, userID)
	u.fillAudit(a, linkDetail(l))
	if err := u.repo.Create(ctx, l, a, domain.ShareLinkMaxPerKB); err != nil {
		return nil, err
	}
	u.logger.Info("share link created", log.String("kb_id", l.KBID), log.String("link_id", l.ID), log.String("token_prefix", l.TokenPrefix),
		log.String("node_id", l.NodeID), log.Any("include_partial", l.IncludePartial), log.String("user_id", userID))
	items, err := u.items(ctx, []*domain.ShareLink{l}, shareLinkRights{userID: userID, full: true})
	if err != nil {
		return nil, err
	}
	return &domain.CreateShareLinkResp{ShareLinkItem: *items[0], Token: token, Password: password}, nil
}

// Unchanged reports whether link id of kbID is still as it was created:
// there, and never changed, disabled or enabled since (each of them moves
// updated_at), and the caller may still copy it (rights as they are now: a
// creator who lost full control may not copy a link with content open only
// to some members). Only then is an earlier answer to the creation, with
// the token and password of that time, given again (middleware.Unchanged);
// otherwise the creation is carried out again, with its own checks.
func (u *ShareLinkUsecase) Unchanged(ctx context.Context, kbID, id, userID string) (bool, error) {
	l, err := u.changed(ctx, kbID, id, userID)
	switch {
	case errors.Is(err, domain.ErrShareLinkNotFound), errors.Is(err, domain.ErrShareLinkNotOwner), errors.Is(err, domain.ErrShareLinkPartialOwner):
		return false, nil
	case err != nil:
		return false, err
	}
	return l.DisabledAt == nil && l.UpdatedAt.Equal(l.CreatedAt), nil
}

// kbFacts are what statuses need of each knowledge base.
type kbFacts struct {
	name    string
	enabled bool
	open    bool       // the site is not closed
	tree    *shareTree // nil: could not be worked out just now
	navs    map[string]string
}

// facts: of the knowledge bases of links.
func (u *ShareLinkUsecase) facts(ctx context.Context, links []*domain.ShareLink) (map[string]*kbFacts, error) {
	var kbIDs []string
	roots := map[string][]string{}
	for _, l := range links {
		if roots[l.KBID] == nil {
			kbIDs = append(kbIDs, l.KBID)
		}
		roots[l.KBID] = append(roots[l.KBID], l.NodeID)
	}
	kbs, err := u.kbRepo.GetKnowledgeBaseList(ctx)
	if err != nil {
		return nil, err
	}
	byID := map[string]*domain.KnowledgeBaseListItem{}
	for _, kb := range kbs {
		byID[kb.ID] = kb
	}
	out := map[string]*kbFacts{}
	for _, id := range kbIDs {
		if out[id] != nil {
			continue
		}
		f := &kbFacts{navs: map[string]string{}}
		if kb, ok := byID[id]; ok {
			f.name, f.open = kb.Name, !kb.AccessSettings.IsForbidden
		}
		if f.enabled, err = u.repo.Enabled(ctx, id); err != nil {
			return nil, err
		}
		// a knowledge base whose tree cannot be worked out just now does
		// not fail the others: its links are shown as unknown (f.tree nil)
		if f.tree, err = u.loadTree(ctx, id, roots[id]...); err != nil {
			u.logger.Error("share link scope unknown", log.String("kb_id", id), log.Error(err))
		}
		navs, err := u.navRepo.GetReleaseList(ctx, id)
		if err != nil {
			return nil, err
		}
		for _, n := range navs {
			f.navs[n.ID] = n.Name
		}
		out[id] = f
	}
	return out, nil
}

// items describes links for the console.
func (u *ShareLinkUsecase) items(ctx context.Context, links []*domain.ShareLink, r shareLinkRights) ([]*domain.ShareLinkItem, error) {
	facts, err := u.facts(ctx, links)
	if err != nil {
		return nil, err
	}
	accounts, err := u.userRepo.GetUsersAccountMap(ctx)
	if err != nil {
		return nil, err
	}
	// whether each creator still manages documents of the knowledge base
	// (a system administrator always does; a deleted account does not)
	access := map[[2]string]bool{}
	for _, l := range links {
		k := [2]string{l.KBID, l.CreatorID}
		if _, ok := access[k]; ok {
			continue
		}
		if _, ok := accounts[l.CreatorID]; !ok {
			access[k] = false
			continue
		}
		has, err := u.userAccess.ValidateKBPerm(l.KBID, l.CreatorID, consts.UserKBPermissionDocManage)
		access[k] = err == nil && has // no member row: an error
	}
	now := u.now()
	out := make([]*domain.ShareLinkItem, 0, len(links))
	for _, l := range links {
		f := facts[l.KBID]
		var s shareScope
		if f.tree != nil {
			s = f.tree.scope(l.NodeID, l.IncludePartial)
		}
		it := &domain.ShareLinkItem{ShareLink: *l, KBName: f.name, Access: domain.ShareLinkAccessAnonymous, Permanent: l.ExpiresAt == nil,
			VisibleDocs: s.docs, CreatorName: accounts[l.CreatorID], CanManage: r.manages(l), CanChange: r.changes(l),
			CreatorWithoutAccess: !access[[2]string{l.KBID, l.CreatorID}]}
		if it.CreatorName == "" {
			it.CreatorName = l.CreatorAccount // the account was deleted
		}
		if f.tree != nil {
			if n := f.tree.nodes[l.NodeID]; n != nil {
				it.NodeName = n.Name
				it.Location = f.tree.location(l.NodeID, f.navs)
			}
		} // else the name it was created with
		if l.HasPassword() {
			it.Access = domain.ShareLinkAccessPassword
			_, it.PasswordCopyable = u.keys.Open(l.PasswordCipher)
		}
		_, it.Copyable = u.keys.Open(l.TokenCipher)
		it.Copyable = it.Copyable && it.CanChange
		it.PasswordCopyable = it.PasswordCopyable && it.CanChange
		switch {
		case l.DisabledAt != nil:
			it.Status = domain.ShareLinkStatusDisabled
		case l.Expired(now):
			it.Status = domain.ShareLinkStatusExpired
		case !f.enabled || !f.open || !u.keys.Ready():
			it.Status = domain.ShareLinkStatusSwitchedOff
		case f.tree == nil:
			it.Status = domain.ShareLinkStatusUnknown
		case s.root == nil:
			it.Status = domain.ShareLinkStatusUnavailable
			it.VisibleDocs = 0
		case l.ExpiresAt != nil && l.ExpiresAt.Sub(now) <= domain.ShareLinkExpiringSoon:
			it.Status = domain.ShareLinkStatusExpiring
		default:
			it.Status = domain.ShareLinkStatusActive
		}
		out = append(out, it)
	}
	return out, nil
}

// List returns the links of req.KBID ("" = every knowledge base, for system
// administrators: the route checks that) filtered, sorted and paged.
func (u *ShareLinkUsecase) List(ctx context.Context, req *domain.ShareLinkListReq, userID string) (*domain.ShareLinkListResp, error) {
	links, err := u.repo.List(ctx, req.KBID)
	if err != nil {
		return nil, err
	}
	r := shareLinkRights{userID: userID, full: true}
	if req.KBID != "" {
		if r, err = u.rights(req.KBID, userID); err != nil {
			return nil, err
		}
	}
	all, err := u.items(ctx, links, r)
	if err != nil {
		return nil, err
	}
	resp := &domain.ShareLinkListResp{Data: []*domain.ShareLinkItem{}, Creators: []domain.ShareLinkCreator{}}
	creators := map[string]bool{}
	q := strings.ToLower(strings.TrimSpace(req.Query))
	var shown []*domain.ShareLinkItem
	for _, it := range all {
		if it.Status == domain.ShareLinkStatusUnknown {
			resp.Summary.Unknown++
		}
		if it.Status == domain.ShareLinkStatusActive || it.Status == domain.ShareLinkStatusExpiring {
			resp.Summary.Active++
			if it.Access == domain.ShareLinkAccessAnonymous {
				resp.Summary.Anonymous++
			}
			if it.Permanent {
				resp.Summary.Permanent++
				if it.Access == domain.ShareLinkAccessAnonymous {
					resp.Summary.OpenForever++
				}
			}
			if it.Status == domain.ShareLinkStatusExpiring {
				resp.Summary.ExpiringSoon++
			}
			if it.IncludePartial {
				resp.Summary.Partial++
			}
			if it.CreatorWithoutAccess {
				resp.Summary.CreatorWithoutAccess++
			}
		}
		if !creators[it.CreatorID] {
			creators[it.CreatorID] = true
			resp.Creators = append(resp.Creators, domain.ShareLinkCreator{ID: it.CreatorID, Name: it.CreatorName})
		}
		switch {
		case req.NodeID != "" && it.NodeID != req.NodeID,
			req.Status != "" && it.Status != req.Status,
			req.Access != "" && it.Access != req.Access,
			req.CreatorID != "" && it.CreatorID != req.CreatorID,
			req.Partial == "yes" && !it.IncludePartial, req.Partial == "no" && it.IncludePartial,
			req.CreatorAccess == "lost" && !it.CreatorWithoutAccess,
			q != "" && !strings.Contains(strings.ToLower(it.NodeName), q):
			continue
		}
		shown = append(shown, it)
	}
	sortShareLinks(shown, req.Sort, req.Order == "asc")
	resp.Total = len(shown)
	start, end := req.Offset(), req.Offset()+req.Limit()
	if start > len(shown) {
		start = len(shown)
	}
	if end > len(shown) {
		end = len(shown)
	}
	resp.Data = append(resp.Data, shown[start:end]...)
	return resp, nil
}

func sortShareLinks(items []*domain.ShareLinkItem, by string, asc bool) {
	less := func(a, b *domain.ShareLinkItem) int {
		switch by {
		case "visit_count":
			if a.VisitCount != b.VisitCount {
				if a.VisitCount < b.VisitCount {
					return -1
				}
				return 1
			}
		case "expires_at":
			// permanent is the latest of all
			switch {
			case a.ExpiresAt == nil && b.ExpiresAt == nil:
			case a.ExpiresAt == nil:
				return 1
			case b.ExpiresAt == nil:
				return -1
			case !a.ExpiresAt.Equal(*b.ExpiresAt):
				if a.ExpiresAt.Before(*b.ExpiresAt) {
					return -1
				}
				return 1
			}
		}
		if !a.CreatedAt.Equal(b.CreatedAt) {
			if a.CreatedAt.Before(b.CreatedAt) {
				return -1
			}
			return 1
		}
		return strings.Compare(a.ID, b.ID)
	}
	sort.SliceStable(items, func(i, j int) bool {
		c := less(items[i], items[j])
		if asc {
			return c < 0
		}
		return c > 0
	})
}

// Secret returns the token and the password of link id for copying, to
// those who may change the link: a document manager sees the links of others
// but does not hand them out.
func (u *ShareLinkUsecase) Secret(ctx context.Context, kbID, id, userID string) (*domain.ShareLinkSecretResp, error) {
	l, err := u.changed(ctx, kbID, id, userID)
	if err != nil {
		return nil, err
	}
	resp := &domain.ShareLinkSecretResp{}
	resp.Token, _ = u.keys.Open(l.TokenCipher)
	if l.HasPassword() {
		resp.Password, _ = u.keys.Open(l.PasswordCipher)
	}
	return resp, nil
}

// managed returns link id of kbID if the caller may disable or delete it.
func (u *ShareLinkUsecase) managed(ctx context.Context, kbID, id, userID string) (*domain.ShareLink, error) {
	l, _, err := u.linkFor(ctx, kbID, id, userID)
	return l, err
}

// changed returns link id of kbID if the caller may change, enable or copy
// it.
func (u *ShareLinkUsecase) changed(ctx context.Context, kbID, id, userID string) (*domain.ShareLink, error) {
	l, r, err := u.linkFor(ctx, kbID, id, userID)
	if err != nil {
		return nil, err
	}
	if !r.changes(l) {
		return nil, domain.ErrShareLinkPartialOwner
	}
	return l, nil
}

func (u *ShareLinkUsecase) linkFor(ctx context.Context, kbID, id, userID string) (*domain.ShareLink, shareLinkRights, error) {
	l, err := u.repo.Get(ctx, kbID, id)
	if err != nil {
		return nil, shareLinkRights{}, err
	}
	if l == nil {
		return nil, shareLinkRights{}, domain.ErrShareLinkNotFound
	}
	r, err := u.rights(kbID, userID)
	if err != nil {
		return nil, shareLinkRights{}, err
	}
	if !r.manages(l) {
		return nil, shareLinkRights{}, domain.ErrShareLinkNotOwner
	}
	return l, r, nil
}

// Update changes the expiry and the access of a link. Changing the password
// or the access ends every open session.
func (u *ShareLinkUsecase) Update(ctx context.Context, req *domain.UpdateShareLinkReq, userID string) error {
	l, err := u.changed(ctx, req.KBID, req.ID, userID)
	if err != nil {
		return err
	}
	if req.UpdatedAt != nil && !domain.ShareLinkSameTime(*req.UpdatedAt, l.UpdatedAt) {
		// the form was opened before someone else changed the link: saving
		// it would undo that change (a new password, the option turned off)
		return domain.ErrShareLinkChanged
	}
	expiresAt, err := u.validExpiry(req.Permanent, req.ExpiresAt)
	if err != nil {
		return err
	}
	if req.Access == domain.ShareLinkAccessAnonymous && expiresAt == nil && !req.ConfirmOpen {
		return domain.ErrShareLinkConfirmOpen
	}
	before := linkDetail(l)
	updates := map[string]any{"expires_at": expiresAt, "updated_by": userID, "updated_at": u.now()}
	after := before
	after.ExpiresAt, after.Permanent, after.Access = expiresAt, expiresAt == nil, req.Access
	endSessions := false
	if req.IncludePartial != nil && *req.IncludePartial != l.IncludePartial {
		if *req.IncludePartial {
			// turned on: the same checks as creating such a link
			preview, err := u.Preview(ctx, l.KBID, l.NodeID, userID)
			if err != nil {
				return err
			}
			if err := checkPartial(preview, true, req.ConfirmPartial); err != nil {
				return err
			}
		}
		// what the open sessions may see changes: they start again
		updates["include_partial"], after.IncludePartial, endSessions = *req.IncludePartial, *req.IncludePartial, true
	}
	switch {
	case req.Access == domain.ShareLinkAccessAnonymous:
		if l.HasPassword() {
			updates["password_hash"], updates["password_cipher"] = "", ""
			endSessions = true
		}
	case req.Password != "" || !l.HasPassword():
		hash, sealed, err := u.hashPassword(ctx, req.Password)
		if err != nil {
			return err
		}
		updates["password_hash"], updates["password_cipher"] = hash, sealed
		after.PasswordChanged, endSessions = true, true
	}
	if endSessions {
		updates["session_version"] = l.SessionVersion + 1
	}
	after.Before = &before
	a := linkAudit(l, domain.ShareLinkActionUpdate, userID)
	u.fillAudit(a, after)
	ok, err := u.repo.Update(ctx, l.KBID, l.ID, l.SessionVersion, l.UpdatedAt, updates, a)
	if err != nil {
		return err
	}
	if !ok {
		return domain.ErrShareLinkChanged
	}
	u.logger.Info("share link changed", log.String("kb_id", l.KBID), log.String("link_id", l.ID), log.Any("sessions_ended", endSessions),
		log.Any("include_partial", after.IncludePartial), log.String("user_id", userID))
	return nil
}

// setDisabled disables (or enables) link l, ending its sessions.
func (u *ShareLinkUsecase) setDisabled(ctx context.Context, l *domain.ShareLink, disable bool, userID string) error {
	if (l.DisabledAt != nil) == disable {
		return nil
	}
	if disable {
		return u.disable(ctx, l, userID)
	}
	updates := map[string]any{"session_version": l.SessionVersion + 1, "updated_by": userID, "updated_at": u.now(),
		"disabled_at": nil, "disabled_by": ""}
	action := domain.ShareLinkActionEnable
	a := linkAudit(l, action, userID)
	u.fillAudit(a, linkDetail(l))
	ok, err := u.repo.Update(ctx, l.KBID, l.ID, l.SessionVersion, l.UpdatedAt, updates, a)
	if err != nil {
		return err
	}
	if !ok {
		return domain.ErrShareLinkChanged
	}
	u.logger.Info("share link "+string(action)+"d", log.String("kb_id", l.KBID), log.String("link_id", l.ID), log.String("user_id", userID))
	return nil
}

// disable disables link l whatever was saved on it since it was read (a
// new expiry at the same moment must not keep it open); a change read
// before cannot be saved after it (its sessions end with the version).
func (u *ShareLinkUsecase) disable(ctx context.Context, l *domain.ShareLink, userID string) error {
	a := linkAudit(l, domain.ShareLinkActionDisable, userID)
	u.fillAudit(a, linkDetail(l))
	ok, err := u.repo.Disable(ctx, l.KBID, l.ID, userID, u.now(), a)
	if err != nil {
		return err
	}
	if !ok {
		// disabled by someone else meanwhile, or gone
		now, err := u.repo.Get(ctx, l.KBID, l.ID)
		if err != nil {
			return err
		}
		if now == nil {
			return domain.ErrShareLinkNotFound
		}
		return nil
	}
	u.logger.Info("share link disabled", log.String("kb_id", l.KBID), log.String("link_id", l.ID), log.String("user_id", userID))
	return nil
}

// Disable disables the links ids of kbID the caller may manage; the others
// are skipped with the reason.
func (u *ShareLinkUsecase) Disable(ctx context.Context, kbID string, ids []string, userID string) (*domain.ShareLinkBatchResp, error) {
	resp := &domain.ShareLinkBatchResp{Skipped: []domain.ShareLinkBatchError{}}
	seen := map[string]bool{}
	for _, id := range ids {
		if seen[id] {
			continue
		}
		seen[id] = true
		l, err := u.managed(ctx, kbID, id, userID)
		if err == nil {
			err = u.setDisabled(ctx, l, true, userID)
		}
		switch {
		case err == nil:
			resp.Done++
		case errors.Is(err, domain.ErrShareLinkNotFound), errors.Is(err, domain.ErrShareLinkNotOwner):
			resp.Skipped = append(resp.Skipped, domain.ShareLinkBatchError{ID: id, Reason: err.Error()})
		default:
			return nil, err
		}
	}
	return resp, nil
}

// Enable enables link id again.
func (u *ShareLinkUsecase) Enable(ctx context.Context, kbID, id, userID string) error {
	l, err := u.changed(ctx, kbID, id, userID)
	if err != nil {
		return err
	}
	return u.setDisabled(ctx, l, false, userID)
}

// Delete removes link id with its visits; what was done to it stays.
func (u *ShareLinkUsecase) Delete(ctx context.Context, kbID, id, userID string) error {
	l, err := u.managed(ctx, kbID, id, userID)
	if err != nil {
		return err
	}
	a := linkAudit(l, domain.ShareLinkActionDelete, userID)
	u.fillAudit(a, linkDetail(l))
	ok, err := u.repo.Delete(ctx, kbID, id, a)
	if err != nil {
		return err
	}
	if !ok {
		return domain.ErrShareLinkNotFound
	}
	u.logger.Info("share link deleted", log.String("kb_id", kbID), log.String("link_id", id), log.String("user_id", userID))
	return nil
}

// Visits returns one page of the visits of a link; the addresses only for
// full control and system administrators.
func (u *ShareLinkUsecase) Visits(ctx context.Context, req *domain.ShareLinkVisitsReq, userID string) (*domain.ShareLinkVisitsResp, error) {
	l, err := u.repo.Get(ctx, req.KBID, req.ID)
	if err != nil {
		return nil, err
	}
	if l == nil {
		return nil, domain.ErrShareLinkNotFound
	}
	r, err := u.rights(req.KBID, userID)
	if err != nil {
		return nil, err
	}
	visits, total, err := u.repo.ListVisits(ctx, req.KBID, req.ID, req.Pager)
	if err != nil {
		return nil, err
	}
	names := map[string]string{}
	var nodeIDs []string
	for _, v := range visits {
		if v.NodeID != "" {
			nodeIDs = append(nodeIDs, v.NodeID)
		}
	}
	if len(nodeIDs) > 0 {
		if names, err = u.nodeRepo.GetNodeNameByNodeIDs(ctx, req.KBID, nodeIDs); err != nil {
			return nil, err
		}
	}
	resp := &domain.ShareLinkVisitsResp{Data: make([]*domain.ShareLinkVisitItem, 0, len(visits)), Total: total, IPVisible: r.full}
	for _, v := range visits {
		it := &domain.ShareLinkVisitItem{ShareLinkVisit: *v, NodeName: names[v.NodeID]}
		if !r.full {
			it.IP = ""
		}
		resp.Data = append(resp.Data, it)
	}
	return resp, nil
}

// Audits returns one page of what was done to the links of a knowledge base.
func (u *ShareLinkUsecase) Audits(ctx context.Context, req *domain.ShareLinkAuditsReq) (*domain.ShareLinkAuditsResp, error) {
	audits, total, err := u.repo.ListAudits(ctx, req.KBID, req.LinkID, req.Pager)
	if err != nil {
		return nil, err
	}
	accounts, err := u.userRepo.GetUsersAccountMap(ctx)
	if err != nil {
		return nil, err
	}
	resp := &domain.ShareLinkAuditsResp{Data: make([]*domain.ShareLinkAuditItem, 0, len(audits)), Total: total}
	for _, a := range audits {
		it := &domain.ShareLinkAuditItem{ShareLinkAudit: *a, ActorName: accounts[a.ActorID]}
		_ = json.Unmarshal([]byte(a.Detail), &it.Change)
		resp.Data = append(resp.Data, it)
	}
	return resp, nil
}
