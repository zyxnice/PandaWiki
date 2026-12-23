package wechat

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/chaitin/panda-wiki/domain"
	"github.com/chaitin/panda-wiki/log"
)

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// textAnswer runs the text answer mode for an answer that arrives in pieces
// and returns the messages sent to the user (no request leaves the test).
func textAnswer(t *testing.T, footer string, pieces ...string) []string {
	t.Helper()
	var sent []string
	old := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = old })
	http.DefaultTransport = roundTrip(func(r *http.Request) (*http.Response, error) {
		var body struct {
			ToUser   string `json:"touser"`
			MsgType  string `json:"msgtype"`
			Markdown struct {
				Content string `json:"content"`
			} `json:"markdown"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		if r.URL.Path != "/cgi-bin/message/send" || body.ToUser != "zhang" || body.MsgType != "markdown" {
			t.Errorf("unexpected message %s %+v", r.URL.Path, body)
		}
		sent = append(sent, body.Markdown.Content)
		return &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(`{"errcode":0}`)), Request: r}, nil
	})

	cfg, err := NewWechatAppConfig(context.Background(), &log.Logger{Logger: slog.Default()}, "kb", "corp", "token", "key", "secret", "1")
	if err != nil {
		t.Fatal(err)
	}
	ask := func(_ context.Context, question string, _ domain.ConversationInfo, _ string) (chan string, error) {
		if question != "怎么请假" {
			t.Errorf("question %q", question)
		}
		ch := make(chan string, len(pieces))
		for _, p := range pieces {
			ch <- p
		}
		close(ch)
		return ch, nil
	}
	if err := cfg.ProcessTextMessage(ReceivedMessage{FromUserName: "zhang", Content: "怎么请假"}, ask, "t", &UserInfo{UserID: "zhang"}, footer); err != nil {
		t.Fatal(err)
	}
	for _, m := range sent {
		if len(m) > wechatMessageMaxBytes || !utf8.ValidString(m) || strings.TrimSpace(m) == "" {
			t.Errorf("message of %d bytes, valid %v: %.40q", len(m), utf8.ValidString(m), m)
		}
	}
	return sent
}

func TestTextAnswerShort(t *testing.T) {
	got := textAnswer(t, "仅供参考", "在系统里", "提交申请。")
	if len(got) != 1 || got[0] != "在系统里提交申请。\n仅供参考" {
		t.Errorf("sent %q", got)
	}
	if got := textAnswer(t, "", "好。"); len(got) != 1 || got[0] != "好。" {
		t.Errorf("without a footer: %q", got)
	}
}

// WeCom refuses or cuts a longer message; an answer often arrives in few
// large pieces.
func TestTextAnswerLongIsSplit(t *testing.T) {
	line := strings.Repeat("请假流程", 20) + "\n"
	for name, pieces := range map[string][]string{
		"one piece":       {strings.Repeat(line, 40)},
		"small pieces":    strings.SplitAfter(strings.Repeat(line, 40), "流"),
		"no line breaks":  {strings.Repeat("请假流程", 900)},
		"just the limit":  {strings.Repeat("a", wechatMessageMaxBytes)},
		"one byte longer": {strings.Repeat("a", wechatMessageMaxBytes+1)},
	} {
		t.Run(name, func(t *testing.T) {
			got := textAnswer(t, "仅供参考", pieces...)
			if len(got) < 2 {
				t.Fatalf("%d messages", len(got))
			}
			if !strings.HasSuffix(got[len(got)-1], "仅供参考") {
				t.Errorf("last message %q", got[len(got)-1])
			}
			strip := strings.NewReplacer("\n", "", "仅供参考", "")
			if strip.Replace(strings.Join(got, "")) != strip.Replace(strings.Join(pieces, "")) {
				t.Error("the messages do not add up to the answer")
			}
		})
	}
	// a disclaimer of any length
	if got := textAnswer(t, strings.Repeat("免责", 1000), "好。"); len(got) < 3 || got[0] != "好。" {
		t.Errorf("long disclaimer: %d messages, first %.40q", len(got), got[0])
	}
}

func TestTextAnswerWithoutThinking(t *testing.T) {
	for name, pieces := range map[string][]string{
		"one piece": {"<think>\n先想想\n</think>\n\n在系统里提交。"},
		"pieces":    {"<th", "ink>先想", "想</thi", "nk>\n", "在系统里", "提交。"},
		"long":      {"<think>", strings.Repeat("想", 3000), "</think>在系统里提交。"},
	} {
		if got := textAnswer(t, "", pieces...); len(got) != 1 || strings.TrimSpace(got[0]) != "在系统里提交。" {
			t.Errorf("%s: %.80q", name, got)
		}
	}
	// not thinking
	if got := textAnswer(t, "", "<th", "ead> 是线程"); len(got) != 1 || got[0] != "<thead> 是线程" {
		t.Errorf("other tag: %q", got)
	}
}

func TestTextAnswerEmpty(t *testing.T) {
	for name, pieces := range map[string][]string{"nothing": nil, "blank": {"\n"}, "only thinking": {"<think>想到一半"}} {
		if got := textAnswer(t, "仅供参考", pieces...); len(got) != 1 || got[0] != noAnswerText+"\n仅供参考" {
			t.Errorf("%s: %q", name, got)
		}
	}
}
