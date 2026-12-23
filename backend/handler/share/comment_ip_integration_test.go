//go:build integration

package share

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/lib/pq"

	"github.com/chaitin/panda-wiki/domain"
)

// Readers of a document see masked addresses of the comment authors, also
// when the same address wrote several comments.
func TestIntegrationShareCommentListMasksAddresses(t *testing.T) {
	env := newAccessEnv(t)
	env.login("jia", env.k1.ID, env.auth["jia"])
	addresses := []string{"203.0.113.9", "198.51.100.20", "203.0.113.9", "203.0.113.9", "2001:db8::7", "2001:db8::7", ""}
	for i, ip := range addresses {
		env.must(env.db.Create(&domain.Comment{ID: uuid.NewString(), NodeID: env.node["R"], KbID: env.k1.ID, Content: "c", Status: 1,
			Info: domain.CommentInfo{UserName: "reader", RemoteIP: ip}, PicUrls: pq.StringArray{}, CreatedAt: time.Now().Add(time.Duration(i) * time.Second)}).Error)
	}
	body := env.do(http.MethodGet, "/share/v1/comment/list?id="+env.node["R"], env.k1.ID, "jia", "").Body.String()
	for _, ip := range []string{"203.0.113.9", "198.51.100.20", "2001:db8::7"} {
		if strings.Contains(body, ip) {
			t.Errorf("the list has the address %s: %s", ip, body)
		}
	}
	// once in info.remote_ip and once in ip_address.ip
	for masked, want := range map[string]int{`"203.*.*.9"`: 6, `"198.*.*.20"`: 2} {
		if n := strings.Count(body, masked); n != want {
			t.Errorf("%s appears %d times, want %d: %s", masked, n, want, body)
		}
	}
}
