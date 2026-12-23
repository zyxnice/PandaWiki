package domain

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/chaitin/panda-wiki/consts"
)

func TestExtractFileKeys(t *testing.T) {
	tests := []struct {
		name string
		text string
		want []string
	}{
		{"no file", `<p>plain text about files</p>`, nil},
		{"image", `<img src="/static-file/kb/a.png" alt="x">`, []string{"kb/a.png"}},
		{"single quotes", `<img src='/static-file/kb/a.png'>`, []string{"kb/a.png"}},
		{"attachment node", `<div data-type="attachment" data-url="/static-file/kb/b.docx" data-title="b"></div>`, []string{"kb/b.docx"}},
		{"video, audio and poster", `<video src="/static-file/kb/v.mp4" poster="/static-file/kb/p.png"></video><audio src="/static-file/kb/a.mp3"></audio>`,
			[]string{"kb/v.mp4", "kb/p.png", "kb/a.mp3"}},
		{"any attribute", `<x-new data-anything="/static-file/kb/n.bin"></x-new>`, []string{"kb/n.bin"}},
		{"absolute address and base path", `<a href="https://wiki.example.com/base/static-file/kb/c.pdf">c</a>`, []string{"kb/c.pdf"}},
		{"query and fragment", `<a href="/static-file/kb/c.pdf?download=1#page=2">c</a>`, []string{"kb/c.pdf"}},
		{"markdown", "![a](/static-file/kb/a.png) and [b](/static-file/kb/b.pdf \"title\")", []string{"kb/a.png", "kb/b.pdf"}},
		{"markdown with brackets in the name", "![a](/static-file/kb/a(1).png)", []string{"kb/a(1).png"}},
		{"markdown angle brackets", "![a](</static-file/kb/a b.png>)", []string{"kb/a b.png"}},
		{"bare address", "see https://wiki.example.com/static-file/kb/a.png for it", []string{"kb/a.png"}},
		{"css background", `<div style="background-image: url(&quot;/static-file/kb/bg.png&quot;)"></div>`, []string{"kb/bg.png"}},
		{"css without quotes", `<div style="background: url(/static-file/kb/bg.png)"></div>`, []string{"kb/bg.png"}},
		{"percent encoding", `<img src="/static-file/kb/%E5%9B%BE%20a.png">`, []string{"kb/图 a.png"}},
		{"escaped character of the path", `<img src="/static-file/kb/%61.png">`, []string{"kb/a.png"}},
		{"html entities", `<img src="/static-file/kb/a&amp;b.png"><img src="&#47;static-file&#47;kb/c.png">`, []string{"kb/a&b.png", "kb/c.png"}},
		{"json in an attribute", `<div data-files="[{&quot;url&quot;:&quot;\/static-file\/kb\/a.png&quot;}]"></div>`, []string{"kb/a.png"}},
		{"link in a parameter", `<a href="/view?file=%2Fstatic-file%2Fkb%2Fa.png&amp;x=1">a</a>`, []string{"kb/a.png"}},
		{"spaces inside quotes", `<img src="/static-file/kb/a b.png">`, []string{"kb/a b.png"}},
		{"once each", `<img src="/static-file/kb/a.png"><a href="/static-file/kb/a.png">a</a>`, []string{"kb/a.png"}},
		{"doubled slash in front", `<img src="//static-file//kb/a.png">`, []string{"kb/a.png"}},
		{"traversal is no key", `<img src="/static-file/kb/../other/a.png"><img src="/static-file/%2e%2e/a.png">`, nil},
		{"directory is no key", `<a href="/static-file/">x</a><a href="/static-file/kb/">x</a>`, nil},
		{"another word", `static-files/kb/a.png my static-file`, nil},
		{"invalid utf-8", "<img src=\"/static-file/kb/%ff.png\">", nil},
		{"too long", `<img src="/static-file/kb/` + strings.Repeat("a", 1100) + `">`, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := ExtractFileKeys(tt.text); !slices.Equal(got, tt.want) {
				t.Errorf("ExtractFileKeys = %q, want %q", got, tt.want)
			}
		})
	}
}

// Finding the links takes time in proportion to the length of the text,
// whatever it contains (well under a second here).
func TestExtractFileKeysLongInput(t *testing.T) {
	for _, unit := range []string{"static-file/", "static-file/a,", "static-file/(", "static-file/()", "static-file%2F", `static-file\/`} {
		text := "/" + strings.Repeat(unit, 240_000/len(unit)) + ` <img src="/static-file/kb/a.png">`
		start := time.Now()
		keys := ExtractFileKeys(text)
		if took := time.Since(start); took > 5*time.Second {
			t.Errorf("%d bytes of %q took %v", len(text), unit, took)
		}
		if !slices.Contains(keys, "kb/a.png") {
			t.Errorf("the link behind %q was not found", unit)
		}
	}
}

// What is in front of a link decides where it ends, also when it was looked
// at for the link before.
func TestExtractFileKeysNested(t *testing.T) {
	for text, want := range map[string][]string{
		`"/static-file/kb/a 1.png,/static-file/kb/b 2.png"`:   {"kb/a 1.png,/static-file/kb/b 2.png", "kb/b"},
		"/static-file/kb/a.png|/static-file/kb/b 2.png":       {"kb/a.png|/static-file/kb/b", "kb/b"},
		`"/static-file/kb/a(/static-file/kb/b 2.png)c d"`:     {"kb/a(/static-file/kb/b 2.png)c d", "kb/b"},
		`"/static-file/kb/a.png" /static-file/kb/b 2.png`:     {"kb/a.png", "kb/b"},
		`"/static-file/kb/a.png?x=/static-file/kb/b 2.png" c`: {"kb/a.png", "kb/b 2.png"},
	} {
		if got := ExtractFileKeys(text); !slices.Equal(got, want) {
			t.Errorf("%s: %q, want %q", text, got, want)
		}
	}
	// a query of any length does not hide the file it belongs to
	if got := ExtractFileKeys(`<a href="/static-file/kb/a.png?x=` + strings.Repeat("a", 5000) + `">`); !slices.Equal(got, []string{"kb/a.png"}) {
		t.Errorf("long query: %q", got)
	}
}

// Whatever a browser requests for a link must be the key registered for it.
func TestExtractedKeyIsTheRequestedKey(t *testing.T) {
	for _, link := range []string{"/static-file/kb/a.png", "/static-file//kb/a.png"} {
		requested, err := NormalizeStaticFileKey(link)
		if err != nil {
			t.Fatal(err)
		}
		if got := ExtractFileKeys(`<img src="` + link + `">`); !slices.Equal(got, []string{requested}) {
			t.Errorf("%s registers %q, requests %q", link, got, requested)
		}
	}
}

func TestExtractJSONFileKeys(t *testing.T) {
	keys, err := ExtractJSONFileKeys(AppSettings{
		Icon:           "/static-file/kb/icon.png",
		FooterSettings: FooterSettings{CorpName: `<img src="/static-file/kb/footer.png">`},
		WebAppLandingConfigs: []WebAppLandingConfig{{
			Type:         "banner",
			BannerConfig: &BannerConfig{BgURL: "/static-file/kb/my banner.png"},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(keys)
	want := []string{"kb/footer.png", "kb/icon.png", "kb/my", "kb/my banner.png"}
	if !slices.Equal(keys, want) {
		t.Errorf("keys = %q, want %q", keys, want)
	}
	if keys, err := ExtractJSONFileKeys(AppSettings{Title: "no files"}); err != nil || len(keys) != 0 {
		t.Errorf("no files: %q, %v", keys, err)
	}
}

func TestNormalizeStaticFileKeyRefusesTraversal(t *testing.T) {
	for _, p := range []string{"", "/", "/static-file/", "/static-file/kb/", "/static-file/../a", "/static-file/kb/../a", "/static-file/kb/./a", "/static-file/kb//a", "/static-file/kb/\x00a"} {
		if key, err := NormalizeStaticFileKey(p); err == nil {
			t.Errorf("%q accepted as %q", p, key)
		}
	}
}

func TestFileSigner(t *testing.T) {
	s := NewFileSigner("secret")
	now := time.Unix(1_800_000_000, 0)
	signed := s.Sign("kb/a.docx", now.Add(time.Minute))
	if !strings.HasSuffix(signed, "/kb/a.docx") {
		t.Fatalf("signed key %q must keep the file name at its end", signed)
	}
	check := func(name string, s FileSigner, key string, at time.Time, wantRest string, wantSigned, wantValid bool) {
		t.Helper()
		rest, isSigned, valid := s.Split(key, at)
		if rest != wantRest || isSigned != wantSigned || valid != wantValid {
			t.Errorf("%s: Split = %q, %v, %v; want %q, %v, %v", name, rest, isSigned, valid, wantRest, wantSigned, wantValid)
		}
	}
	check("valid", s, signed, now, "kb/a.docx", true, true)
	check("unsigned", s, "kb/a.docx", now, "kb/a.docx", false, false)
	check("expired", s, signed, now.Add(2*time.Minute), "kb/a.docx", true, false)
	check("another file", s, strings.Replace(signed, "a.docx", "b.docx", 1), now, "kb/b.docx", true, false)
	check("another secret", NewFileSigner("other"), signed, now, "kb/a.docx", true, false)
	longer := strings.Replace(signed, "sig-1800000060-", "sig-1900000000-", 1)
	if longer == signed {
		t.Fatal("expiry not replaced")
	}
	check("expiry changed", s, longer, now, "kb/a.docx", true, false)
	// without a secret nothing is signed and nothing is accepted
	none := NewFileSigner("")
	if got := none.Sign("kb/a.docx", now); got != "kb/a.docx" {
		t.Errorf("signer without a secret signed: %q", got)
	}
	check("no secret", none, signed, now, "kb/a.docx", true, false)
}

func TestFileSessionToken(t *testing.T) {
	s := NewFileSigner("secret")
	a := s.SessionToken("bearer-a")
	if a == "" || a != s.SessionToken("bearer-a") {
		t.Error("the same login must get the same cookie")
	}
	if a == s.SessionToken("bearer-b") || strings.Contains(a, "bearer") {
		t.Error("the cookie must differ by login and not contain the token")
	}
	if s.SessionToken("") != "" || NewFileSigner("").SessionToken("bearer-a") != "" {
		t.Error("no login or no secret: no cookie")
	}
}

func TestRedactFileSignatures(t *testing.T) {
	signed := NewFileSigner("secret").Sign("kb/a.docx", time.Now().Add(time.Minute))
	sig, _, _ := strings.Cut(signed, "/")
	got := RedactFileSignatures("get http://api/static-file/" + signed + ": failed, again http%3A%2F%2Fapi%2Fstatic-file%2F" + strings.ReplaceAll(signed, "/", "%2F"))
	if strings.Contains(got, sig) || strings.Count(got, "sig-***") != 2 || !strings.Contains(got, "/kb/a.docx") {
		t.Errorf("redacted = %q", got)
	}
}

func TestFileAccessMode(t *testing.T) {
	order := []FileAccessMode{FileAccessOff, FileAccessObserve, FileAccessEnforce}
	for i, a := range order {
		if !a.Valid() {
			t.Errorf("%q must be valid", a)
		}
		for j, b := range order {
			if got, want := a.Stricter(b), order[max(i, j)]; got != want {
				t.Errorf("%q.Stricter(%q) = %q, want %q", a, b, got, want)
			}
		}
	}
	if FileAccessMode("").Valid() || FileAccessMode("on").Valid() {
		t.Error("unknown modes must not be valid")
	}
	if got := FileAccessMode("").Stricter(""); got != FileAccessOff {
		t.Errorf("no setting = %q, want off", got)
	}
}

func TestConsoleRights(t *testing.T) {
	r := ConsoleRights{Perms: map[string]consts.UserKBPermission{
		"full": consts.UserKBPermissionFullControl, "doc": consts.UserKBPermissionDocManage, "data": consts.UserKBPermissionDataOperate,
	}}
	for _, tt := range []struct {
		kb         string
		docs, data bool
	}{{"full", true, true}, {"doc", true, false}, {"data", false, true}, {"other", false, false}, {"", false, false}} {
		if r.ManagesDocs(tt.kb) != tt.docs || r.ReadsData(tt.kb) != tt.data {
			t.Errorf("%q: docs %v data %v, want %v %v", tt.kb, r.ManagesDocs(tt.kb), r.ReadsData(tt.kb), tt.docs, tt.data)
		}
	}
	if admin := (ConsoleRights{Admin: true}); !admin.ManagesDocs("any") || !admin.ReadsData("any") {
		t.Error("a system administrator may do everything")
	}
}

func TestFileOwnership(t *testing.T) {
	o := FileOwnership{PrefixKB: "k1", Rows: []FileOwner{
		{KBID: "k1", Kind: FileOwnerUpload, Uploader: "user:u"}, {KBID: "k2", Kind: FileOwnerContent}, {KBID: "", Uploader: "user:v"},
	}}
	if got := o.KBs(); !slices.Equal(got, []string{"k1", "k2"}) {
		t.Errorf("KBs = %q", got)
	}
	if !o.BelongsTo("k2") || o.BelongsTo("k3") || o.BelongsTo("") {
		t.Error("BelongsTo is wrong")
	}
	if !o.UploadedBy("user:u") || o.UploadedBy("user:w") || o.UploadedBy("") {
		t.Error("UploadedBy is wrong (nobody's identity matches nothing)")
	}
	if o.FromVisitor() {
		t.Error("no visitor uploaded it")
	}
	if VisitorUploader(0) != "" || ConsoleUploader("") != "" || AnonymousUploader("") != "" {
		t.Error("no identity must stay empty")
	}
	if strings.Contains(AnonymousUploader("cookie-value"), "cookie-value") {
		t.Error("the cookie itself must not be stored")
	}
}
