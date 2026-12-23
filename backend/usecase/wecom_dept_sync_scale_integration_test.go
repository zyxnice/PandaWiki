//go:build integration

package usecase

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"github.com/chaitin/panda-wiki/config"
	"github.com/chaitin/panda-wiki/domain"
	"github.com/chaitin/panda-wiki/log"
	"github.com/chaitin/panda-wiki/pkg/wecomauth/wecomtest"
	pgrepo "github.com/chaitin/panda-wiki/repo/pg"
)

// sqlCounts counts the statements and transactions of a database and times
// the transactions.
type sqlCounts struct {
	statements atomic.Int64
	mu         sync.Mutex
	txs        int
	longest    time.Duration
	// refuseAfter: no transaction starts after this many (0: no limit)
	refuseAfter int
}

func meterSQL(t *testing.T, db *gorm.DB) *sqlCounts {
	t.Helper()
	sqlDB, err := db.DB()
	deptSyncMust(t, err)
	m := &sqlCounts{}
	pool := &meteredDB{meteredPool: meteredPool{ConnPool: sqlDB, m: m}, db: sqlDB}
	db.ConnPool, db.Statement.ConnPool = pool, pool
	return m
}

// take returns the counts since the last call.
func (c *sqlCounts) take() (statements int64, txs int, longest time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	statements, txs, longest = c.statements.Swap(0), c.txs, c.longest
	c.txs, c.longest = 0, 0
	return statements, txs, longest
}

// meteredPool is a *sql.DB or *sql.Tx whose statements are counted.
type meteredPool struct {
	gorm.ConnPool
	m *sqlCounts
}

func (p meteredPool) ExecContext(ctx context.Context, q string, args ...any) (sql.Result, error) {
	p.m.statements.Add(1)
	return p.ConnPool.ExecContext(ctx, q, args...)
}

func (p meteredPool) QueryContext(ctx context.Context, q string, args ...any) (*sql.Rows, error) {
	p.m.statements.Add(1)
	return p.ConnPool.QueryContext(ctx, q, args...)
}

func (p meteredPool) QueryRowContext(ctx context.Context, q string, args ...any) *sql.Row {
	p.m.statements.Add(1)
	return p.ConnPool.QueryRowContext(ctx, q, args...)
}

type meteredDB struct {
	meteredPool
	db *sql.DB
}

func (p *meteredDB) GetDBConn() (*sql.DB, error) { return p.db, nil }

func (p *meteredDB) BeginTx(ctx context.Context, opts *sql.TxOptions) (gorm.ConnPool, error) {
	p.m.mu.Lock()
	refuse := p.m.refuseAfter > 0 && p.m.txs >= p.m.refuseAfter
	p.m.mu.Unlock()
	if refuse {
		return nil, errors.New("database gone")
	}
	start := time.Now()
	tx, err := p.db.BeginTx(ctx, opts)
	if err != nil {
		return nil, err
	}
	return &meteredTx{meteredPool: meteredPool{ConnPool: tx, m: p.m}, tx: tx, start: start}, nil
}

// meteredTx has no BeginTx, like *sql.Tx: gorm would open a second
// transaction with it.
type meteredTx struct {
	meteredPool
	tx    *sql.Tx
	start time.Time
}

func (t *meteredTx) end(err error) error {
	t.m.mu.Lock()
	defer t.m.mu.Unlock()
	t.m.txs++
	t.m.longest = max(t.m.longest, time.Since(t.start))
	return err
}

func (t *meteredTx) Commit() error   { return t.end(t.tx.Commit()) }
func (t *meteredTx) Rollback() error { return t.end(t.tx.Rollback()) }

// A corp of 6000 people in 600 departments, four levels deep: what a round
// costs. The log has the durations; the statements and transactions are
// limited, which does not depend on the machine.
func TestIntegrationWecomDeptSyncScale(t *testing.T) {
	const departments, people = 600, 6000
	e := newDeptSyncEnv(t)
	member := func(i int) string { return fmt.Sprintf("p%05d", i) }
	e.corp.Update(func(c *wecomtest.Corp) {
		c.Departments = map[int64]wecomtest.Department{1: {Name: "示例公司"}}
		c.Members = map[string]*wecomtest.Member{}
		for d := int64(2); d <= departments; d++ {
			c.Departments[d] = wecomtest.Department{Name: fmt.Sprintf("部门%d", d), Parent: max(d/8, 1), Order: d}
		}
		for i := range people {
			m := &wecomtest.Member{Name: fmt.Sprintf("员工%d", i), Status: 1, Departments: []int64{int64(i%departments) + 1}}
			if i%10 == 0 { // in two departments
				m.Departments = append(m.Departments, int64((i+7)%departments)+1)
			}
			if i%50 == 1 { // not activated
				m.Status = 4
			}
			c.Members[member(i)] = m
		}
	})
	const active = people - people/50
	m := meterSQL(t, e.db.DB)
	round := func(what string, run func(), maxStatements int64, maxTxs int) {
		t.Helper()
		m.take()
		start := time.Now()
		run()
		took := time.Since(start)
		statements, txs, longest := m.take()
		t.Logf("%s: %v with WeCom's answers from the stand-in, %d statements, %d transactions, the longest %v",
			what, took.Round(time.Millisecond), statements, txs, longest.Round(time.Millisecond))
		if statements > maxStatements || txs > maxTxs {
			t.Errorf("%s: more than %d statements or %d transactions", what, maxStatements, maxTxs)
		}
		if longest > 5*time.Second {
			t.Errorf("%s: a transaction took %v", what, longest)
		}
	}
	ok := func(what string) {
		t.Helper()
		s := e.status(e.kb)
		e.wantStatus(what, s, domain.WecomDeptSyncStatusSuccess, "")
		t.Logf("%s: %+v", what, s.Result)
	}

	round("first round", func() { e.enable(e.kb) }, 200, 35)
	ok("first round")
	if s := e.status(e.kb); s.Departments != departments || s.Members != active || s.Result.GroupsCreated != departments || s.Result.MembersJoined != active {
		t.Fatalf("%+v", s)
	}
	round("nothing changed", func() { e.sync("") }, 40, 6)
	ok("nothing changed")

	// 1000 people move, 100 leave, 100 join, 50 departments get a new
	// parent, 20 a new name, 10 are gone; each group is granted 3 documents
	groups := e.groups(e.kb)
	var nodes []domain.Node
	var grants []domain.NodeAuthGroup
	for _, g := range groups {
		for range 3 {
			id := uuid.NewString()
			nodes = append(nodes, domain.Node{ID: id, KBID: e.kb, Name: "d", Type: domain.NodeTypeDocument, EditTime: time.Now()})
			for _, perm := range domain.NodePermNames {
				grants = append(grants, domain.NodeAuthGroup{NodeID: id, AuthGroupID: int(g.ID), Perm: perm})
			}
		}
	}
	deptSyncMust(t, e.db.CreateInBatches(nodes, 500).Error)
	deptSyncMust(t, e.db.CreateInBatches(grants, 1000).Error)
	e.corp.Update(func(c *wecomtest.Corp) {
		for i := range 1000 {
			c.Members[member(i)].Departments = []int64{int64((i+100)%500) + 1}
		}
		for i := range 100 {
			c.Members[member(5000+i)].Status = 5
			c.Members[fmt.Sprintf("new%d", i)] = &wecomtest.Member{Name: "新人", Status: 1, Departments: []int64{int64(i + 1)}}
		}
		for d := int64(300); d < 350; d++ {
			c.Departments[d] = wecomtest.Department{Name: c.Departments[d].Name, Parent: 2, Order: d}
		}
		for d := int64(400); d < 420; d++ {
			c.Departments[d] = wecomtest.Department{Name: "改名" + c.Departments[d].Name, Parent: c.Departments[d].Parent, Order: d}
		}
		for d := int64(591); d <= departments; d++ {
			delete(c.Departments, d)
		}
	})
	// somebody edits the groups and documents of the knowledge base
	// meanwhile: how long that waits for the round
	stop, done := make(chan struct{}), make(chan struct{})
	var worst time.Duration
	var edits int
	manual, err := e.auths.CreateAuthGroup(e.ctx, e.kb, "手工组", 0, nil)
	deptSyncMust(t, err)
	go func() {
		defer close(done)
		for i := 0; ; i++ {
			select {
			case <-stop:
				return
			case <-time.After(5 * time.Millisecond):
			}
			start := time.Now()
			name := fmt.Sprintf("手工组%d", i%2)
			if err := e.db.Transaction(func(tx *gorm.DB) error {
				if err := tx.Exec("SELECT id FROM knowledge_bases WHERE id = ? FOR UPDATE", e.kb).Error; err != nil {
					return err
				}
				return tx.Exec("UPDATE auth_groups SET name = ? WHERE id = ?", name, manual.ID).Error
			}); err != nil {
				t.Errorf("edit meanwhile: %v", err)
				return
			}
			worst, edits = max(worst, time.Since(start)), edits+1
		}
	}()
	start := time.Now()
	e.sync("")
	close(stop)
	<-done
	statements, _, longest := m.take()
	t.Logf("reorganization: %v, %d edits meanwhile, the longest wait %v, longest transaction %v (%d statements with the edits and test data)",
		time.Since(start).Round(time.Millisecond), edits, worst.Round(time.Millisecond), longest.Round(time.Millisecond), statements)
	ok("reorganization")
	s := e.status(e.kb)
	if r := s.Result; r.GroupsDisabled != 10 || r.GroupsRenamed != 20 || r.MembersLeft < 90 || r.MembersJoined != 100 || r.MembersMoved < 900 {
		t.Errorf("reorganization: %+v", r)
	}
	if longest > 5*time.Second || worst > 10*time.Second {
		t.Errorf("a transaction took %v, an edit %v", longest, worst)
	}
	indexed := 0
	for _, page := range e.index.take() {
		if len(page) > deptSyncIndexPage {
			t.Errorf("a page of %d documents", len(page))
		}
		indexed += len(page)
	}
	if indexed != 3*(s.Result.GroupsMoved+s.Result.GroupsDisabled) {
		t.Errorf("index of %d documents updated, want 3 for each of %d groups", indexed, s.Result.GroupsMoved+s.Result.GroupsDisabled)
	}
	round("nothing changed again", func() { e.sync("") }, 40, 6)
	round("switched off", func() {
		deptSyncMust(t, e.u.SetEnabled(e.ctx, e.kb, false, ""))
		e.u.background.Wait()
	}, 60, 10)

	// deleting the knowledge base takes all identities and groups with it
	kbs := pgrepo.NewKnowledgeBaseRepository(e.db, &config.Config{CaddyAPI: fakeCaddy(t)}, log.NewLogger(&config.Config{}), nil)
	round("deleted", func() { deptSyncMust(t, kbs.DeleteKnowledgeBase(e.ctx, e.kb)) }, 20, 1)
	if n := len(e.identities(e.kb)) + len(e.groups(e.kb)); n != 0 {
		t.Errorf("%d identities and groups left", n)
	}

	// the longest part of a round, without a database connection
	t.Logf("asking WeCom about %d members takes at least %v in production", people, people*deptSyncStatusEvery)
}
