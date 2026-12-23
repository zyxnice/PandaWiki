package wechat_service

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/chaitin/panda-wiki/domain"
	"github.com/chaitin/panda-wiki/log"
)

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// errAsked: the question reached the model.
var errAsked = errors.New("asked the model")

// kfMessage sends one customer message to a bot with keywords and returns
// what happened: the servicer the customer was handed to, the texts sent to
// the customer and the error (no request leaves the test).
func kfMessage(t *testing.T, content string, servicers string) (handedTo string, texts []string, err error) {
	t.Helper()
	old := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = old })
	http.DefaultTransport = roundTrip(func(r *http.Request) (*http.Response, error) {
		var body struct {
			State    int    `json:"service_state"`
			Servicer string `json:"servicer_userid"`
			Text     struct {
				Content string `json:"content"`
			} `json:"text"`
		}
		if r.Body != nil {
			_ = json.NewDecoder(r.Body).Decode(&body)
		}
		answer := `{"errcode":0}`
		switch r.URL.Path {
		case "/cgi-bin/gettoken":
			answer = `{"errcode":0,"access_token":"t","expires_in":7200}`
		case "/cgi-bin/kf/service_state/get":
			answer = `{"errcode":0,"service_state":1}`
		case "/cgi-bin/kf/servicer/list":
			answer = `{"errcode":0,"servicer_list":` + servicers + `}`
		case "/cgi-bin/kf/service_state/trans":
			if body.State != 3 {
				t.Errorf("state %d, want 3 (a person)", body.State)
			}
			handedTo = body.Servicer
		case "/cgi-bin/kf/send_msg":
			texts = append(texts, body.Text.Content)
		case "/cgi-bin/kf/customer/batchget":
			answer = `{"errcode":0,"customer_list":[{"external_userid":"wm1","nickname":"客户"}]}`
		default:
			t.Errorf("unexpected request %s", r.URL.Path)
		}
		return &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(answer)), Request: r}, nil
	})

	cfg, err := NewWechatServiceConfig(context.Background(), &log.Logger{Logger: slog.Default()}, "kb-"+t.Name(), "corp", "token", "key", "secret", "",
		[]string{"投诉", "转人工"}, []string{"人工"})
	if err != nil {
		t.Fatal(err)
	}
	msg := Msg{Msgtype: "text", OpenKfid: "wk1", ExternalUserid: "wm1"}
	msg.Text.Content = content
	err = cfg.ProcessMessage(&MsgRet{MsgList: []Msg{msg}}, func(context.Context, string, domain.ConversationInfo, string) (chan string, error) {
		return nil, errAsked
	}, "")
	return handedTo, texts, err
}

// The keywords of the customer service bot (an advanced setting that can be
// saved in this build) hand the customer to a person.
func TestKeywordsHandOverToPerson(t *testing.T) {
	const servicers = `[{"userid":"away","status":1},{"userid":"li","status":0}]`
	for _, content := range []string{"人工", "我要转人工", "我想投诉你们"} {
		handedTo, texts, err := kfMessage(t, content, servicers)
		if err != nil || handedTo != "li" || len(texts) != 0 {
			t.Errorf("%q: handed to %q, texts %q, %v", content, handedTo, texts, err)
		}
	}
	// "人工" has to be the whole message
	for _, content := range []string{"人工智能是什么", "怎么请假"} {
		handedTo, texts, err := kfMessage(t, content, servicers)
		if !errors.Is(err, errAsked) || handedTo != "" || !slices.Equal(texts, []string{"正在思考您的问题，请稍等..."}) {
			t.Errorf("%q: handed to %q, texts %q, %v", content, handedTo, texts, err)
		}
	}
	// nobody is there
	handedTo, texts, err := kfMessage(t, "人工", `[{"userid":"away","status":1}]`)
	if err != nil || handedTo != "" || !slices.Equal(texts, []string{"当前没有可用的人工客服"}) {
		t.Errorf("nobody there: handed to %q, texts %q, %v", handedTo, texts, err)
	}
}
