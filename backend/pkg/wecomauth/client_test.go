package wecomauth

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const testSecret = "sekret-value-should-not-leak"

type fakeWecom struct {
	tokenCalls atomic.Int32
	tokens     []string // token returned by the n-th gettoken call
	valid      func(token string) bool
	handlers   map[string]func(w http.ResponseWriter, q url.Values)
}

func (f *fakeWecom) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	if r.URL.Path == "/cgi-bin/gettoken" {
		if q.Get("corpid") != "ww123" || q.Get("corpsecret") != testSecret {
			writeJSON(w, map[string]any{"errcode": 40001, "errmsg": "invalid credential"})
			return
		}
		n := int(f.tokenCalls.Add(1)) - 1
		tok := f.tokens[len(f.tokens)-1]
		if n < len(f.tokens) {
			tok = f.tokens[n]
		}
		writeJSON(w, map[string]any{"errcode": 0, "access_token": tok, "expires_in": 7200})
		return
	}
	if f.valid != nil && !f.valid(q.Get("access_token")) {
		writeJSON(w, map[string]any{"errcode": 42001, "errmsg": "access_token expired"})
		return
	}
	h, ok := f.handlers[r.URL.Path]
	if !ok {
		http.NotFound(w, r)
		return
	}
	h(w, q)
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

func newTestClient(t *testing.T, f *fakeWecom) *Client {
	t.Helper()
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	return New("ww123", "1000002", testSecret, srv.URL, srv.Client())
}

func TestAuthorizeURL(t *testing.T) {
	c := New("ww123", "1000002", testSecret, "", nil)
	redirect := "https://wiki.example.com/share/pro/v1/openapi/wecom/callback"

	inApp := c.AuthorizeURL(redirect, "st", true)
	if !strings.HasPrefix(inApp, "https://open.weixin.qq.com/connect/oauth2/authorize?") || !strings.HasSuffix(inApp, "#wechat_redirect") {
		t.Fatalf("in-app url = %s", inApp)
	}
	u, _ := url.Parse(inApp)
	q := u.Query()
	for k, want := range map[string]string{"appid": "ww123", "agentid": "1000002", "scope": "snsapi_base", "response_type": "code", "state": "st", "redirect_uri": redirect} {
		if q.Get(k) != want {
			t.Errorf("in-app %s = %q, want %q", k, q.Get(k), want)
		}
	}

	qr := c.AuthorizeURL(redirect, "st", false)
	u, _ = url.Parse(qr)
	if u.Host != "login.work.weixin.qq.com" || u.Path != "/wwlogin/sso/login" {
		t.Fatalf("qr url = %s", qr)
	}
	q = u.Query()
	for k, want := range map[string]string{"login_type": "CorpApp", "appid": "ww123", "agentid": "1000002", "state": "st", "redirect_uri": redirect} {
		if q.Get(k) != want {
			t.Errorf("qr %s = %q, want %q", k, q.Get(k), want)
		}
	}
	if strings.Contains(inApp+qr, testSecret) {
		t.Fatal("secret leaked into authorize url")
	}
}

func TestUserIDByCodeAndTokenCache(t *testing.T) {
	f := &fakeWecom{
		tokens: []string{"tok1"},
		handlers: map[string]func(http.ResponseWriter, url.Values){
			"/cgi-bin/auth/getuserinfo": func(w http.ResponseWriter, q url.Values) {
				switch q.Get("code") {
				case "member":
					writeJSON(w, map[string]any{"errcode": 0, "userid": "zhangsan"})
				case "outsider":
					writeJSON(w, map[string]any{"errcode": 0, "openid": "oXYZ"})
				default:
					writeJSON(w, map[string]any{"errcode": 40029, "errmsg": "invalid code"})
				}
			},
		},
	}
	c := newTestClient(t, f)
	ctx := context.Background()

	uid, err := c.UserIDByCode(ctx, "member")
	if err != nil || uid != "zhangsan" {
		t.Fatalf("UserIDByCode = %q, %v", uid, err)
	}
	if _, err := c.UserIDByCode(ctx, "outsider"); !errors.Is(err, ErrNotMember) {
		t.Fatalf("outsider err = %v, want ErrNotMember", err)
	}
	_, err = c.UserIDByCode(ctx, "bad")
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.Code != 40029 {
		t.Fatalf("bad code err = %v", err)
	}
	if n := f.tokenCalls.Load(); n != 1 {
		t.Fatalf("gettoken called %d times, want 1 (cached)", n)
	}
}

func TestTokenExpiryRefreshAndRetry(t *testing.T) {
	f := &fakeWecom{
		tokens: []string{"old", "new"},
		valid:  func(tok string) bool { return tok == "new" },
		handlers: map[string]func(http.ResponseWriter, url.Values){
			"/cgi-bin/user/get": func(w http.ResponseWriter, q url.Values) {
				writeJSON(w, map[string]any{"errcode": 0, "userid": q.Get("userid"), "name": "张三", "department": []int64{2, 5}})
			},
		},
	}
	c := newTestClient(t, f)
	u, err := c.GetUser(context.Background(), "zhangsan")
	if err != nil {
		t.Fatal(err)
	}
	if u.Name != "张三" || len(u.Department) != 2 || u.Department[1] != 5 {
		t.Fatalf("user = %+v", u)
	}
	if n := f.tokenCalls.Load(); n != 2 {
		t.Fatalf("gettoken called %d times, want 2 (refresh after 42001)", n)
	}

	// time-based expiry
	now := time.Now()
	c.now = func() time.Time { return now.Add(3 * time.Hour) }
	if _, err := c.GetUser(context.Background(), "zhangsan"); err != nil {
		t.Fatal(err)
	}
	if n := f.tokenCalls.Load(); n != 3 {
		t.Fatalf("gettoken called %d times, want 3 (expired)", n)
	}
}

func TestRetryOnlyOnce(t *testing.T) {
	f := &fakeWecom{
		tokens:   []string{"a", "b", "c"},
		valid:    func(string) bool { return false },
		handlers: map[string]func(http.ResponseWriter, url.Values){},
	}
	c := newTestClient(t, f)
	_, err := c.GetUser(context.Background(), "x")
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.Code != 42001 {
		t.Fatalf("err = %v", err)
	}
	if n := f.tokenCalls.Load(); n != 2 {
		t.Fatalf("gettoken called %d times, want 2", n)
	}
}

func TestSubDepartmentIDs(t *testing.T) {
	f := &fakeWecom{
		tokens: []string{"tok"},
		handlers: map[string]func(http.ResponseWriter, url.Values){
			"/cgi-bin/department/simplelist": func(w http.ResponseWriter, q url.Values) {
				if q.Get("id") != "2" {
					t.Errorf("id = %s", q.Get("id"))
				}
				writeJSON(w, map[string]any{"errcode": 0, "department_id": []map[string]any{{"id": 2, "parentid": 1}, {"id": 7, "parentid": 2}, {"id": 9, "parentid": 7}}})
			},
		},
	}
	c := newTestClient(t, f)
	ids, err := c.SubDepartmentIDs(context.Background(), 2)
	if err != nil {
		t.Fatal(err)
	}
	if len(ids) != 3 || ids[0] != 2 || ids[1] != 7 || ids[2] != 9 {
		t.Fatalf("ids = %v", ids)
	}
}

func TestBadSecretAndTransportErrorsDoNotLeakSecret(t *testing.T) {
	f := &fakeWecom{tokens: []string{"tok"}}
	srv := httptest.NewServer(f)
	defer srv.Close()

	c := New("ww123", "1000002", "wrong-"+testSecret, srv.URL, srv.Client())
	_, err := c.UserIDByCode(context.Background(), "code")
	if err == nil || strings.Contains(err.Error(), testSecret) {
		t.Fatalf("err = %v", err)
	}

	// transport error: the url.Error would normally include the full URL with corpsecret
	c = New("ww123", "1000002", testSecret, "http://127.0.0.1:1", nil)
	_, err = c.UserIDByCode(context.Background(), "code")
	if err == nil || strings.Contains(err.Error(), testSecret) || strings.Contains(err.Error(), "corpsecret") {
		t.Fatalf("transport err leaks query: %v", err)
	}
}
