package pg

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"sync"
	"time"

	"github.com/chaitin/panda-wiki/domain"
	"github.com/chaitin/panda-wiki/log"
	"github.com/chaitin/panda-wiki/store/pg"
	"github.com/chaitin/panda-wiki/utils"
	"gorm.io/gorm"
)

// blockWordsMaxAge is how long a process matches with the word list it read
// last before it reads the stored one again: a list saved by another
// process (a rolling update runs two for a while) takes effect within this
// time, and questions do not read the database every time.
const blockWordsMaxAge = 5 * time.Second

type BlockWordRepo struct {
	db     *pg.DB
	logger *log.Logger

	mu    sync.Mutex
	lists map[string]*blockWordList // by knowledge base
}

// blockWordList is the list of one knowledge base in memory. mu is held
// while it is read from or written to the database, so an older read never
// replaces a newer save.
type blockWordList struct {
	mu     sync.Mutex
	readAt time.Time // zero: not read yet
	words  []string
	filter *utils.DFAInstance // nil: no words
}

type BlockWords struct {
	Words []string `json:"words"`
}

func NewBlockWordRepo(db *pg.DB, logger *log.Logger) *BlockWordRepo {
	return &BlockWordRepo{
		db:     db,
		logger: logger,
		lists:  make(map[string]*blockWordList),
	}
}

// GetBlockWords reads the stored word list (nil when none was saved).
func (r *BlockWordRepo) GetBlockWords(ctx context.Context, kbID string) ([]string, error) {
	var setting domain.Setting
	var words BlockWords
	err := r.db.WithContext(ctx).Table("settings").
		Where(map[string]any{"kb_id": kbID, "key": domain.SettingBlockWords}).
		First(&setting).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil
		}
		return nil, err
	}
	if err := json.Unmarshal(setting.Value, &words); err != nil {
		return nil, err
	}
	return words.Words, nil
}

func (r *BlockWordRepo) list(kbID string) *blockWordList {
	r.mu.Lock()
	defer r.mu.Unlock()
	l, ok := r.lists[kbID]
	if !ok {
		l = &blockWordList{}
		r.lists[kbID] = l
	}
	return l
}

func (l *blockWordList) set(words []string, readAt time.Time) {
	if l.readAt.IsZero() || !slices.Equal(l.words, words) {
		l.words = words
		l.filter = utils.NewDFAInstance(words)
	}
	l.readAt = readAt
}

// GetBlockWordFilter returns the matcher of the word list, nil when there
// are no words. It is at most blockWordsMaxAge old; a list that cannot be
// read is an error, never "no words".
func (r *BlockWordRepo) GetBlockWordFilter(ctx context.Context, kbID string) (*utils.DFAInstance, error) {
	l := r.list(kbID)
	l.mu.Lock()
	defer l.mu.Unlock()
	now := time.Now()
	if !l.readAt.IsZero() && now.Sub(l.readAt) < blockWordsMaxAge {
		return l.filter, nil
	}
	words, err := r.GetBlockWords(ctx, kbID)
	if err != nil {
		return nil, err
	}
	l.set(words, now)
	return l.filter, nil
}

// SaveBlockWords replaces the word list; no words clears it. This process
// matches with the new list as soon as it is saved, others within
// blockWordsMaxAge.
func (r *BlockWordRepo) SaveBlockWords(ctx context.Context, kbID string, words []string) error {
	if words == nil {
		words = []string{}
	}
	l := r.list(kbID)
	l.mu.Lock()
	defer l.mu.Unlock()
	now := time.Now()
	if err := saveSetting(ctx, r.db, kbID, domain.SettingBlockWords, BlockWords{Words: words}); err != nil {
		l.readAt = time.Time{} // may have been saved: read it again
		return err
	}
	l.set(words, now)
	return nil
}
