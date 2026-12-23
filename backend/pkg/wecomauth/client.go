// Package wecomauth implements the WeCom (企业微信) web OAuth2 login flow:
// building the authorize URL (silent in-app authorization or desktop QR
// login), exchanging the callback code for the member userid and reading the
// member profile and department tree.
//
// Written from the public WeCom API documentation
// (https://developer.work.weixin.qq.com/document/path/91022 and
// https://developer.work.weixin.qq.com/document/path/98151).
package wecomauth

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"sync"
	"time"
)

const (
	DefaultAPIBaseURL = "https://qyapi.weixin.qq.com"
	// in-app (企业微信内置浏览器) silent authorization
	inAppAuthorizeURL = "https://open.weixin.qq.com/connect/oauth2/authorize"
	// desktop browser QR-code login
	qrLoginURL = "https://login.work.weixin.qq.com/wwlogin/sso/login"

	// refresh the token a little before WeCom expires it
	tokenSafetyMargin = 5 * time.Minute
	// largest response read: the department list and the member list of a
	// large department are far bigger than a profile
	maxResponseBody = 8 << 20
)

// ErrNotMember means the code belongs to a non-member (only an openid was
// returned) — the user is not in this corp.
var ErrNotMember = errors.New("wecom: user is not a member of this corp")

// APIError is a non-zero errcode returned by WeCom.
type APIError struct {
	Path    string
	Code    int
	Message string
}

func (e *APIError) Error() string {
	return fmt.Sprintf("wecom api %s: errcode=%d errmsg=%s", e.Path, e.Code, e.Message)
}

// token errors after which a fresh access_token is fetched and the call retried once
func isTokenError(err error) bool {
	var apiErr *APIError
	if !errors.As(err, &apiErr) {
		return false
	}
	switch apiErr.Code {
	case 40014, 42001, 40001: // invalid / expired access_token, invalid credential
		return true
	}
	return false
}

// User is the subset of /cgi-bin/user/get used for login.
type User struct {
	UserID     string  `json:"userid"`
	Name       string  `json:"name"`
	Department []int64 `json:"department"`
	Avatar     string  `json:"avatar"`
	Email      string  `json:"email"`
	BizMail    string  `json:"biz_mail"`
	Status     int     `json:"status"`
}

type Client struct {
	corpID     string
	agentID    string
	secret     string
	apiBase    string
	httpClient *http.Client
	now        func() time.Time

	mu       sync.Mutex
	token    string
	tokenExp time.Time
}

// New returns a client. apiBase may be empty (defaults to
// https://qyapi.weixin.qq.com); httpClient may be nil.
func New(corpID, agentID, secret, apiBase string, httpClient *http.Client) *Client {
	if apiBase == "" {
		apiBase = DefaultAPIBaseURL
	}
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 10 * time.Second}
	}
	return &Client{
		corpID:     corpID,
		agentID:    agentID,
		secret:     secret,
		apiBase:    apiBase,
		httpClient: httpClient,
		now:        time.Now,
	}
}

// AuthorizeURL builds the URL the browser is sent to. inApp selects silent
// snsapi_base authorization inside the WeCom client; otherwise the desktop QR
// login page is used.
func (c *Client) AuthorizeURL(redirectURI, state string, inApp bool) string {
	q := url.Values{}
	if inApp {
		q.Set("appid", c.corpID)
		q.Set("redirect_uri", redirectURI)
		q.Set("response_type", "code")
		q.Set("scope", "snsapi_base")
		q.Set("state", state)
		q.Set("agentid", c.agentID)
		return inAppAuthorizeURL + "?" + q.Encode() + "#wechat_redirect"
	}
	q.Set("login_type", "CorpApp")
	q.Set("appid", c.corpID)
	q.Set("agentid", c.agentID)
	q.Set("redirect_uri", redirectURI)
	q.Set("state", state)
	return qrLoginURL + "?" + q.Encode()
}

// UserIDByCode exchanges an OAuth code for the member userid.
func (c *Client) UserIDByCode(ctx context.Context, code string) (string, error) {
	var resp struct {
		UserID string `json:"userid"`
		OpenID string `json:"openid"`
	}
	if err := c.callWithToken(ctx, "/cgi-bin/auth/getuserinfo", url.Values{"code": {code}}, &resp); err != nil {
		return "", err
	}
	if resp.UserID == "" {
		return "", ErrNotMember
	}
	return resp.UserID, nil
}

// GetUser reads a member profile.
func (c *Client) GetUser(ctx context.Context, userID string) (*User, error) {
	var u User
	if err := c.callWithToken(ctx, "/cgi-bin/user/get", url.Values{"userid": {userID}}, &u); err != nil {
		return nil, err
	}
	if u.UserID == "" {
		u.UserID = userID
	}
	return &u, nil
}

// SubDepartmentIDs returns the department and all departments below it.
func (c *Client) SubDepartmentIDs(ctx context.Context, id int64) ([]int64, error) {
	var resp struct {
		DepartmentID []struct {
			ID int64 `json:"id"`
		} `json:"department_id"`
	}
	if err := c.callWithToken(ctx, "/cgi-bin/department/simplelist", url.Values{"id": {strconv.FormatInt(id, 10)}}, &resp); err != nil {
		return nil, err
	}
	ids := make([]int64, 0, len(resp.DepartmentID)+1)
	ids = append(ids, id)
	for _, d := range resp.DepartmentID {
		if d.ID != id {
			ids = append(ids, d.ID)
		}
	}
	return ids, nil
}

func (c *Client) callWithToken(ctx context.Context, path string, q url.Values, out any) error {
	for attempt := 0; ; attempt++ {
		token, err := c.accessToken(ctx, attempt > 0)
		if err != nil {
			return err
		}
		params := url.Values{}
		for k, v := range q {
			params[k] = v
		}
		params.Set("access_token", token)
		err = c.get(ctx, path, params, out)
		if attempt == 0 && isTokenError(err) {
			c.invalidate(token)
			continue
		}
		return err
	}
}

func (c *Client) invalidate(token string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.token == token {
		c.token = ""
	}
}

func (c *Client) accessToken(ctx context.Context, force bool) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !force && c.token != "" && c.now().Before(c.tokenExp) {
		return c.token, nil
	}
	var resp struct {
		AccessToken string `json:"access_token"`
		ExpiresIn   int    `json:"expires_in"`
	}
	if err := c.get(ctx, "/cgi-bin/gettoken", url.Values{"corpid": {c.corpID}, "corpsecret": {c.secret}}, &resp); err != nil {
		return "", err
	}
	if resp.AccessToken == "" {
		return "", errors.New("wecom api /cgi-bin/gettoken: empty access_token")
	}
	ttl := time.Duration(resp.ExpiresIn) * time.Second
	if ttl <= tokenSafetyMargin {
		ttl = 2 * tokenSafetyMargin
	}
	c.token = resp.AccessToken
	c.tokenExp = c.now().Add(ttl - tokenSafetyMargin)
	return c.token, nil
}

// get performs a GET and decodes the JSON body. Errors never contain the
// request URL, because its query carries corpsecret / access_token.
func (c *Client) get(ctx context.Context, path string, q url.Values, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.apiBase+path+"?"+q.Encode(), nil)
	if err != nil {
		return fmt.Errorf("wecom api %s: build request failed", path)
	}
	resp, err := c.httpClient.Do(req)
	if err != nil {
		var urlErr *url.Error
		if errors.As(err, &urlErr) {
			err = urlErr.Err
		}
		return fmt.Errorf("wecom api %s: %w", path, err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBody))
	if err != nil {
		return fmt.Errorf("wecom api %s: read body: %w", path, err)
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("wecom api %s: http status %d", path, resp.StatusCode)
	}
	var status struct {
		ErrCode int    `json:"errcode"`
		ErrMsg  string `json:"errmsg"`
	}
	if err := json.Unmarshal(body, &status); err != nil {
		return fmt.Errorf("wecom api %s: decode: %w", path, err)
	}
	if status.ErrCode != 0 {
		return &APIError{Path: path, Code: status.ErrCode, Message: status.ErrMsg}
	}
	if err := json.Unmarshal(body, out); err != nil {
		return fmt.Errorf("wecom api %s: decode: %w", path, err)
	}
	return nil
}
