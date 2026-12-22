package ipdb

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"sync"
	"testing"

	"github.com/lionsoul2014/ip2region/binding/golang/xdb"

	"github.com/chaitin/panda-wiki/log"
)

type logBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *logBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *logBuffer) count(s string) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return strings.Count(l.b.String(), s)
}

func testLogger() (*log.Logger, *logBuffer) {
	buf := &logBuffer{}
	return &log.Logger{Logger: slog.New(slog.NewTextHandler(buf, nil))}, buf
}

const unusableMsg = "ip2region.xdb is unusable"

// realData returns the embedded data file and fails if it is not the real
// one (a checkout without Git LFS embeds the pointer file).
func realData(t *testing.T) []byte {
	t.Helper()
	data, err := xdb.LoadContentFromFS(ipdbFiles, "ip2region.xdb")
	if err != nil {
		t.Fatal(err)
	}
	expected, err := os.ReadFile("ip2region.xdb.expected")
	if err != nil {
		t.Fatal(err)
	}
	var wantSHA string
	var wantSize int
	for _, line := range strings.Split(string(expected), "\n") {
		if v, ok := strings.CutPrefix(line, "sha256 "); ok {
			wantSHA = v
		}
		if v, ok := strings.CutPrefix(line, "size "); ok {
			_, _ = fmt.Sscan(v, &wantSize)
		}
	}
	sum := sha256.Sum256(data)
	if got := hex.EncodeToString(sum[:]); len(data) != wantSize || got != wantSHA {
		t.Fatalf("embedded ip2region.xdb: %d bytes, sha256 %s; want %d bytes, sha256 %s (Git LFS object not fetched?)", len(data), got, wantSize, wantSHA)
	}
	return data
}

// The real data file (fetched from Git LFS) resolves a public address.
func TestRealDataFileLooksUpPublicIP(t *testing.T) {
	logger, logs := testLogger()
	db := newIPDB(realData(t), logger)
	info, err := db.Lookup("114.114.114.114")
	if err != nil {
		t.Fatal(err)
	}
	if info.Country != "中国" || info.Province == "未知" {
		t.Fatalf("114.114.114.114 -> %+v", info)
	}
	if logs.count(unusableMsg) != 0 {
		t.Fatal("real data file reported as unusable")
	}
	// the embedded file through the regular constructor
	if db, _ := NewIPDB(nil, logger); db.broken.Load() {
		t.Fatal("NewIPDB marked the embedded data file unusable")
	}
}

const lfsPointer = `version https://git-lfs.github.com/spec/v1
oid sha256:867b619b567f51bb9dd3c384a4cbf7c33e71a178aa58f13201499aadaf2cf78e
size 11070083
`

// A Git LFS pointer, a truncated file or no file: the database starts,
// logs one error, and public addresses are reported as unavailable instead
// of panicking.
func TestUnusableDataFile(t *testing.T) {
	real := realData(t)
	cases := map[string][]byte{
		"lfs pointer": []byte(lfsPointer),
		"truncated":   real[:1<<20],
		"empty":       nil,
	}
	for name, data := range cases {
		t.Run(name, func(t *testing.T) {
			logger, logs := testLogger()
			db := newIPDB(data, logger)
			for _, ip := range []string{"114.114.114.114", "8.8.8.8", "1.2.3.4"} {
				if _, err := db.Lookup(ip); !errors.Is(err, ErrUnavailable) {
					t.Fatalf("Lookup(%s) = %v, want ErrUnavailable", ip, err)
				}
			}
			if n := logs.count(unusableMsg); n != 1 {
				t.Fatalf("%d errors logged, want exactly 1", n)
			}
		})
	}
}

// A corrupt file that passed the startup probe: the first lookup that runs
// out of range is turned into ErrUnavailable, logged once, and the database
// is not used again.
func TestLookupPanicDisablesDatabase(t *testing.T) {
	searcher, err := xdb.NewWithBuffer([]byte(lfsPointer))
	if err != nil {
		t.Skipf("xdb rejects the pointer outright: %v", err)
	}
	logger, logs := testLogger()
	db := &IPDB{searcher: searcher, logger: logger}
	for i := 0; i < 3; i++ {
		if _, err := db.Lookup("8.8.8.8"); !errors.Is(err, ErrUnavailable) {
			t.Fatalf("Lookup = %v, want ErrUnavailable", err)
		}
	}
	if n := logs.count(unusableMsg); n != 1 || !db.broken.Load() {
		t.Fatalf("%d errors logged, broken=%v", n, db.broken.Load())
	}
}
