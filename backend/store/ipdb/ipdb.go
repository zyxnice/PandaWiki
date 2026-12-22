package ipdb

import (
	"embed"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"

	"github.com/lionsoul2014/ip2region/binding/golang/xdb"

	"github.com/chaitin/panda-wiki/config"
	"github.com/chaitin/panda-wiki/domain"
	"github.com/chaitin/panda-wiki/log"
)

// ip2region.xdb is stored in Git LFS. A checkout without LFS leaves a small
// pointer file here, which still compiles. The expected size and sha256 are
// in ip2region.xdb.expected (checked by check_xdb.sh before the image build
// and by the tests); update both files together when replacing the data.
//
//go:embed ip2region.xdb
var ipdbFiles embed.FS

// ErrUnavailable is returned by Lookup when the data file is missing or
// corrupt. The cause has been logged once; callers treat the address as
// unknown without logging every lookup.
var ErrUnavailable = errors.New("ip database unavailable")

// probeIP is looked up at startup to check the data file. It is a public
// address, so the search really walks the index.
const probeIP = "114.114.114.114"

type IPDB struct {
	searcher *xdb.Searcher
	logger   *log.Logger
	broken   atomic.Bool
}

// NewIPDB never fails because of the data file: with a missing or corrupt
// file the service still starts, logs one error, and every lookup returns
// ErrUnavailable (addresses show as unknown).
func NewIPDB(config *config.Config, logger *log.Logger) (*IPDB, error) {
	cBuff, err := xdb.LoadContentFromFS(ipdbFiles, "ip2region.xdb")
	if err != nil {
		cBuff = nil
	}
	return newIPDB(cBuff, logger), nil
}

// NewFromBytes builds the database from xdb content (tests, other data
// sources); like NewIPDB it never fails, an unusable content is logged once.
func NewFromBytes(cBuff []byte, logger *log.Logger) *IPDB { return newIPDB(cBuff, logger) }

func newIPDB(cBuff []byte, logger *log.Logger) *IPDB {
	db := &IPDB{logger: logger.WithModule("store.ipdb")}
	if len(cBuff) == 0 {
		db.markBroken(fmt.Errorf("data file is empty or missing"), len(cBuff))
		return db
	}
	searcher, err := xdb.NewWithBuffer(cBuff)
	if err != nil {
		db.markBroken(fmt.Errorf("new xdb reader: %w", err), len(cBuff))
		return db
	}
	db.searcher = searcher
	if _, err := db.search(probeIP); err != nil {
		db.markBroken(fmt.Errorf("probe lookup: %w", err), len(cBuff))
	}
	return db
}

// markBroken switches the database off and logs why, once.
func (a *IPDB) markBroken(err error, size int) {
	if a.broken.CompareAndSwap(false, true) {
		a.logger.Error("ip2region.xdb is unusable, client addresses will show as unknown; rebuild with the Git LFS data file (git lfs pull)",
			log.Error(err), log.Int("size", size))
	}
}

func (a *IPDB) Lookup(ip string) (*domain.IPAddress, error) {
	if a.broken.Load() {
		return nil, ErrUnavailable
	}
	region, err := a.search(ip)
	if err != nil {
		var pe panicError
		if errors.As(err, &pe) {
			// the data file is corrupt: stop using it
			a.markBroken(err, -1)
			return nil, ErrUnavailable
		}
		return nil, err
	}
	ipInfo := strings.Split(region, "|")
	if len(ipInfo) != 5 {
		return nil, fmt.Errorf("invalid ip info: %s", region)
	}
	country := ipInfo[0]
	province := ipInfo[2]
	city := ipInfo[3]
	if country == "0" {
		country = "未知"
	}
	if province == "0" {
		province = "未知"
	}
	if city == "0" {
		city = "未知"
	}
	return &domain.IPAddress{
		IP:       ip,
		Country:  country,
		Province: province,
		City:     city,
	}, nil
}

type panicError struct{ v any }

func (p panicError) Error() string { return fmt.Sprintf("xdb search panicked: %v", p.v) }

// search runs the xdb search; a corrupt file makes it index out of range,
// which is returned as a panicError.
func (a *IPDB) search(ip string) (region string, err error) {
	defer func() {
		if r := recover(); r != nil {
			err = panicError{r}
		}
	}()
	region, err = a.searcher.SearchByStr(ip)
	if err != nil {
		return "", fmt.Errorf("search ip failed: %w", err)
	}
	return region, nil
}
