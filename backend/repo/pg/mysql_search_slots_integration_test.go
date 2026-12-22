//go:build integration

package pg

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/chaitin/panda-wiki/config"
	"github.com/chaitin/panda-wiki/domain"
	"github.com/chaitin/panda-wiki/log"
)

// On MySQL at most cap(contentSearchSlots) admin content searches run at
// once; further ones wait in the process and give up with their context
// instead of piling up on the shared instance.
func TestIntegrationMySQLContentSearchSlots(t *testing.T) {
	db := newIntegrationDB(t)
	if !db.IsMySQL() {
		t.Skip("MySQL only")
	}
	nodes := NewNodeRepository(db, log.NewLogger(&config.Config{}))
	req := &domain.GetNodeListReq{KBID: uuid.NewString(), Search: "x"}

	for range cap(contentSearchSlots) {
		contentSearchSlots <- struct{}{}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err := nodes.GetList(ctx, req)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("GetList with no free slot: err = %v, want DeadlineExceeded", err)
	}
	if _, err := nodes.GetNodeListByStatus(ctx, req.KBID, "released", "x"); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("GetNodeListByStatus with no free slot: err = %v", err)
	}
	if d := time.Since(start); d > 2*time.Second {
		t.Fatalf("waited %v", d)
	}
	// Listing without a search term does not need a slot.
	if _, err := nodes.GetList(context.Background(), &domain.GetNodeListReq{KBID: req.KBID}); err != nil {
		t.Fatal(err)
	}

	<-contentSearchSlots
	if _, err := nodes.GetList(context.Background(), req); err != nil {
		t.Fatalf("GetList with a free slot: %v", err)
	}
	for range cap(contentSearchSlots) - 1 {
		<-contentSearchSlots
	}
	if n := len(contentSearchSlots); n != 0 {
		t.Fatalf("%d slots still held", n)
	}
}
