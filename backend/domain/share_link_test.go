package domain

import (
	"strings"
	"testing"
	"time"

	"github.com/chaitin/panda-wiki/consts"
)

func TestShareLinkToken(t *testing.T) {
	seen := map[string]bool{}
	for i := 0; i < 200; i++ {
		tok, err := NewShareLinkToken()
		if err != nil {
			t.Fatal(err)
		}
		if len(tok) != 43 || !ValidShareLinkToken(tok) || seen[tok] {
			t.Fatalf("token %q", tok)
		}
		seen[tok] = true
		if h := ShareLinkTokenHash(tok); len(h) != 64 || strings.Contains(h, tok[:10]) || h == ShareLinkTokenHash(tok+"x") {
			t.Fatalf("hash %q", h)
		}
	}
	for _, bad := range []string{"", "short", strings.Repeat("a", 42), strings.Repeat("a", 44), strings.Repeat("a", 42) + "=", strings.Repeat("a", 42) + "/", "../" + strings.Repeat("a", 40)} {
		if ValidShareLinkToken(bad) {
			t.Errorf("%q is a token", bad)
		}
	}
	if id := NewShareLinkID(); !ValidShareLinkID(id) || ValidShareLinkID(strings.ToUpper(id)) || ValidShareLinkID(id+"0") {
		t.Errorf("id %q", id)
	}
}

func TestShareLinkPassword(t *testing.T) {
	for p, want := range map[string]error{
		"12345": ErrShareLinkPassword, "123456": nil, strings.Repeat("a", 32): nil, strings.Repeat("a", 33): ErrShareLinkPassword,
		"abc def": ErrShareLinkPassword, "abc\tdef": ErrShareLinkPassword, "密码密码密码": nil, "pa$$-w0rd": nil, "abcdef\x7f": ErrShareLinkPassword,
		"abcdef\xff": ErrShareLinkPassword,
		// bcrypt takes 72 bytes: 24 Chinese characters, not 25
		strings.Repeat("密", 24): nil, strings.Repeat("密", 25): ErrShareLinkPasswordBytes, strings.Repeat("密", 32): ErrShareLinkPasswordBytes,
		strings.Repeat("a", 30) + "😀😀": nil,
	} {
		if got := ShareLinkPasswordProblem(p); got != want {
			t.Errorf("%q: %v, want %v", p, got, want)
		}
	}
	counts := map[rune]int{}
	for i := 0; i < 2000; i++ {
		p := NewShareLinkPassword(8)
		if len(p) != 8 || ShareLinkPasswordProblem(p) != nil || strings.ContainsAny(p, "0O1lI") {
			t.Fatalf("generated %q", p)
		}
		for _, r := range p {
			counts[r]++
		}
	}
	if len(counts) != len(shareLinkPasswordChars) {
		t.Errorf("%d of %d characters used", len(counts), len(shareLinkPasswordChars))
	}
}

func TestShareLinkKeys(t *testing.T) {
	none := NewShareLinkKeys("")
	if none.Ready() {
		t.Fatal("ready without a secret")
	}
	if _, ok := none.ParseSession("a", "1.2.3", time.Now()); ok {
		t.Fatal("a session without a secret")
	}
	k, other := NewShareLinkKeys("secret-one-0123456789abcdef0123456789"), NewShareLinkKeys("secret-two-0123456789abcdef0123456789")
	sealed, err := k.Seal("it-pass-1")
	if err != nil || strings.Contains(sealed, "it-pass-1") {
		t.Fatalf("seal: %q %v", sealed, err)
	}
	again, _ := k.Seal("it-pass-1")
	if again == sealed {
		t.Error("sealing twice gives the same")
	}
	if p, ok := k.Open(sealed); !ok || p != "it-pass-1" {
		t.Errorf("open: %q %v", p, ok)
	}
	if _, ok := other.Open(sealed); ok {
		t.Error("opened with another secret")
	}
	// one character in the middle changed (every bit of it is used; the
	// last ones may carry unused bits, and may already be what they are
	// changed to)
	changed := []byte(sealed)
	if mid := len(changed) / 2; changed[mid] == 'A' {
		changed[mid] = 'B'
	} else {
		changed[mid] = 'A'
	}
	if _, ok := k.Open(string(changed)); ok {
		t.Error("opened a changed one")
	}
	if _, ok := k.Open(""); ok {
		t.Error("opened nothing")
	}

	now := time.Now()
	id, id2 := NewShareLinkID(), NewShareLinkID()
	v := k.SessionValue(ShareLinkSession{LinkID: id, Version: 3, ExpiresAt: now.Add(time.Hour)})
	if s, ok := k.ParseSession(id, v, now); !ok || s.Version != 3 || s.LinkID != id {
		t.Fatalf("session: %+v %v", s, ok)
	}
	parts := strings.Split(v, ".")
	for name, bad := range map[string]struct{ id, value string }{
		"another link":     {id2, v},
		"another secret":   {id, other.SessionValue(ShareLinkSession{LinkID: id, Version: 3, ExpiresAt: now.Add(time.Hour)})},
		"another version":  {id, "4." + parts[1] + "." + parts[2]},
		"longer":           {id, parts[0] + "." + parts[1] + "9." + parts[2]},
		"no signature":     {id, parts[0] + "." + parts[1] + "."},
		"expired":          {id, k.SessionValue(ShareLinkSession{LinkID: id, Version: 3, ExpiresAt: now.Add(-time.Second)})},
		"garbage":          {id, "x"},
		"too long":         {id, v + strings.Repeat("a", 200)},
		"four parts":       {id, v + ".1"},
		"not a number":     {id, "a." + parts[1] + "." + parts[2]},
		"empty":            {id, ""},
		"the token itself": {id, strings.Repeat("a", 43)},
	} {
		if _, ok := k.ParseSession(bad.id, bad.value, now); ok {
			t.Errorf("%s: accepted", name)
		}
	}
	if !strings.HasPrefix(ShareLinkCookieName(id), ShareLinkCookiePrefix) {
		t.Error("cookie name")
	}
}

func TestShareLinkShareable(t *testing.T) {
	o, p, c := consts.NodeAccessPermOpen, consts.NodeAccessPermPartial, consts.NodeAccessPermClosed
	for _, tc := range []struct {
		perm        NodePermissions
		plain, wide bool
		reach       ShareLinkReach
	}{
		{NodePermissions{Visible: o, Visitable: o, Answerable: o}, true, true, ShareLinkReachOpen},
		{NodePermissions{Visible: o, Visitable: o, Answerable: c}, true, true, ShareLinkReachOpen}, // answering is not part of reading
		{NodePermissions{Visible: o, Visitable: p, Answerable: o}, false, true, ShareLinkReachPartial},
		{NodePermissions{Visible: p, Visitable: o, Answerable: o}, false, true, ShareLinkReachPartial},
		{NodePermissions{Visible: p, Visitable: p, Answerable: p}, false, true, ShareLinkReachPartial},
		// closed in either: never, with the option too
		{NodePermissions{Visible: c, Visitable: o, Answerable: o}, false, false, ShareLinkReachClosed},
		{NodePermissions{Visible: o, Visitable: c, Answerable: o}, false, false, ShareLinkReachClosed},
		{NodePermissions{Visible: p, Visitable: c, Answerable: o}, false, false, ShareLinkReachClosed},
		{NodePermissions{Visible: c, Visitable: p, Answerable: o}, false, false, ShareLinkReachClosed},
		// a value this version does not know
		{NodePermissions{Visible: "later", Visitable: o, Answerable: o}, false, false, ShareLinkReachClosed},
		{NodePermissions{}, false, false, ShareLinkReachClosed},
	} {
		if got := ShareLinkReachOf(tc.perm); got != tc.reach {
			t.Errorf("%+v: reach %v", tc.perm, got)
		}
		if got := ShareLinkShareable(tc.perm, false); got != tc.plain {
			t.Errorf("%+v: %v", tc.perm, got)
		}
		if got := ShareLinkShareable(tc.perm, true); got != tc.wide {
			t.Errorf("%+v with the option: %v", tc.perm, got)
		}
	}
}

func TestShareLinkBrowser(t *testing.T) {
	for ua, want := range map[string]string{
		"": "未知",
		"Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0 Safari/537.36":         "Chrome",
		"Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 Chrome/120.0 Safari/537.36 Edg/120.0":                   "Edge",
		"Mozilla/5.0 (iPhone; CPU iPhone OS 17_0 like Mac OS X) AppleWebKit/605.1.15 Version/17.0 Mobile/15E148 Safari/604.1": "Safari（手机）",
		"Mozilla/5.0 (Linux; Android 13) AppleWebKit/537.36 Chrome/120.0 Mobile Safari/537.36 MicroMessenger/8.0":             "微信（手机）",
		"Mozilla/5.0 (iPhone) AppleWebKit/605.1.15 Mobile/15E148 wxwork/4.1 MicroMessenger/7.0":                               "企业微信（手机）",
		"Mozilla/5.0 (Macintosh) AppleWebKit/605.1.15 Lark/7.0 Safari/605.1.15":                                               "飞书",
		"Mozilla/5.0 (X11; Linux x86_64; rv:120.0) Gecko/20100101 Firefox/120.0":                                              "Firefox",
		"curl/8.4.0":            "脚本",
		"python-requests/2.31":  "脚本",
		"SomethingElse/1.0 xyz": "其他",
	} {
		if got := ShareLinkBrowser(ua); got != want {
			t.Errorf("%q: %q, want %q", ua, got, want)
		}
	}
	if got := TruncateRunes("文档文档", 2); got != "文档" {
		t.Errorf("truncate: %q", got)
	}
	if got := TruncateRunes("abc", 5); got != "abc" {
		t.Errorf("truncate: %q", got)
	}
}

func TestShareLinkExpired(t *testing.T) {
	now := time.Now()
	past, future := now.Add(-time.Second), now.Add(time.Second)
	if (&ShareLink{}).Expired(now) || (&ShareLink{ExpiresAt: &future}).Expired(now) || !(&ShareLink{ExpiresAt: &past}).Expired(now) || !(&ShareLink{ExpiresAt: &now}).Expired(now) {
		t.Error("expired")
	}
}

func TestShareLinkSecretProblem(t *testing.T) {
	for secret, ok := range map[string]bool{
		"": false, "  ": false, "CHANGE_ME": false, "change_me": false, " CHANGE_ME ": false,
		strings.Repeat("x", 31): false, strings.Repeat("x", 32): true, strings.Repeat("密", 32): true,
		"0123456789abcdef0123456789abcdef": true,
	} {
		if got := ShareLinkSecretProblem(secret); (got == "") != ok {
			t.Errorf("%q: %q", secret, got)
		}
		if NewShareLinkKeys(secret).Ready() != ok {
			t.Errorf("%q: keys ready %v", secret, !ok)
		}
	}
}

// The updated_at of a new link comes back with the nanoseconds of the
// server's clock (Linux), stored with microseconds.
func TestShareLinkSameTime(t *testing.T) {
	stored := time.Date(2027, 1, 2, 3, 4, 5, 123456000, time.UTC)
	if !ShareLinkSameTime(stored.Add(789), stored) || !ShareLinkSameTime(stored.In(time.FixedZone("CST", 8*3600)), stored) {
		t.Error("the same time as stored")
	}
	if ShareLinkSameTime(stored.Add(time.Microsecond), stored) || ShareLinkSameTime(stored.Add(-1), stored) {
		t.Error("another time")
	}
}

func TestTruncateRunes(t *testing.T) {
	for _, c := range []struct {
		in   string
		n    int
		want string
	}{
		{"Mozilla/5.0", 255, "Mozilla/5.0"},
		{"Mozilla/5.0", 3, "Moz"},
		{"中文中文", 3, "中文中"},
		{"ab\xffcd", 255, "ab\uFFFDcd"},
		{"ab\xffcd", 3, "ab\uFFFD"},
		{"\xff\xfe\xfd\xfc", 255, "\uFFFD"},
		{"a\x00b", 255, "ab"},
	} {
		if got := TruncateRunes(c.in, c.n); got != c.want {
			t.Errorf("%q, %d: %q, want %q", c.in, c.n, got, c.want)
		}
	}
}
