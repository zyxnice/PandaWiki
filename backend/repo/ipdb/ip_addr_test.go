package ipdb

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"testing"

	"github.com/chaitin/panda-wiki/log"
	"github.com/chaitin/panda-wiki/store/ipdb"
)

const lfsPointer = `version https://git-lfs.github.com/spec/v1
oid sha256:867b619b567f51bb9dd3c384a4cbf7c33e71a178aa58f13201499aadaf2cf78e
size 11070083
`

// With an unusable data file a public address is "unknown", nothing
// panics, and the lookups do not log one error each.
func TestGetIPAddressWithUnusableData(t *testing.T) {
	var buf bytes.Buffer
	logger := &log.Logger{Logger: slog.New(slog.NewTextHandler(&buf, nil))}
	repo := NewIPAddressRepo(ipdb.NewFromBytes([]byte(lfsPointer), logger), logger)
	for i := 0; i < 5; i++ {
		info, err := repo.GetIPAddress(context.Background(), "8.8.8.8")
		if err != nil || info.Country != "未知地址" {
			t.Fatalf("GetIPAddress = %+v, %v", info, err)
		}
	}
	all, err := repo.GetIPAddresses(context.Background(), []string{"1.2.3.4", "10.0.0.1"})
	if err != nil || all["1.2.3.4"].Country != "未知地址" || all["10.0.0.1"].Country != "保留地址" {
		t.Fatalf("GetIPAddresses = %v, %v", all, err)
	}
	if n := strings.Count(buf.String(), "level=ERROR"); n != 1 {
		t.Fatalf("%d errors logged, want 1:\n%s", n, buf.String())
	}
}
