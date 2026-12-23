package usecase

import (
	"context"
	"testing"

	"github.com/cloudwego/eino-ext/components/model/deepseek"
	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"

	"github.com/chaitin/panda-wiki/domain"
)

// piece is one piece of an answer: thinking in its own field, text, tokens.
type piece struct {
	thinking, text string
	tokens         int
}

// pieceModel streams pieces like the DeepSeek adapter does.
type pieceModel []piece

func (m pieceModel) Generate(context.Context, []*schema.Message, ...model.Option) (*schema.Message, error) {
	panic("not used")
}

func (m pieceModel) Stream(context.Context, []*schema.Message, ...model.Option) (*schema.StreamReader[*schema.Message], error) {
	msgs := make([]*schema.Message, 0, len(m))
	for _, p := range m {
		msg := &schema.Message{Role: schema.Assistant, Content: p.text}
		if p.thinking != "" {
			deepseek.SetReasoningContent(msg, p.thinking)
		}
		if p.tokens > 0 {
			msg.ResponseMeta = &schema.ResponseMeta{Usage: &schema.TokenUsage{TotalTokens: p.tokens}}
		}
		msgs = append(msgs, msg)
	}
	return schema.StreamReaderFromArray(msgs), nil
}

// Thinking in its own field: the pages get it in <think> tags, whatever a
// piece carries together; the question-answering API gets none of it, and
// no character of the text is lost. Tokens are counted wherever they come.
func TestStreamThinkingApart(t *testing.T) {
	for name, c := range map[string]struct {
		pieces    pieceModel
		page, api string
	}{
		"separate pieces": {pieceModel{{text: ""}, {thinking: "想"}, {thinking: "想"}, {text: "正"}, {text: "文"}, {tokens: 7}},
			"<think>想想</think>\n正文", "正文"},
		"thinking and text in one piece": {pieceModel{{thinking: "想"}, {thinking: "完", text: "正"}, {text: "文", tokens: 7}},
			"<think>想完</think>\n正文", "正文"},
		"everything in one piece": {pieceModel{{thinking: "想", text: "正文", tokens: 7}},
			"<think>想</think>\n正文", "正文"},
		"line breaks before the text": {pieceModel{{thinking: "想", text: "\n"}, {text: "\n正文", tokens: 7}},
			"<think>想</think>\n\n\n正文", "正文"},
		"end tag in the thinking": {pieceModel{{thinking: "标签是 </think>，继续"}, {thinking: "想"}, {text: "正文", tokens: 7}},
			"<think>标签是 </think>，继续想</think>\n正文", "正文"},
		"thinking again after text": {pieceModel{{thinking: "想"}, {text: "正"}, {thinking: "再想", text: "文"}, {thinking: "三想", tokens: 7}},
			"<think>想</think>\n正<think>再想</think>\n文<think>三想", "正文"},
		"tags in the text are text": {pieceModel{{thinking: "想"}, {text: "写作 <think> 和 </think>", tokens: 7}},
			"<think>想</think>\n写作 <think> 和 </think>", "写作 <think> 和 </think>"},
		"thinking in tags as well": {pieceModel{{thinking: "想"}, {text: "<think>又"}, {text: "想</think>\n正文", tokens: 7}},
			"<think>想</think>\n<think>又想</think>\n正文", "正文"},
		"thinking in tags as well, in one piece": {pieceModel{{thinking: "想", text: "<think>又想</think>正文", tokens: 7}},
			"<think>想</think>\n<think>又想</think>正文", "正文"},
		"both ways again and again": {pieceModel{{thinking: "想", text: "\n<think>又想</think>\n"}, {thinking: "三想", text: "<think>四想</think>"}, {text: "正文", tokens: 7}},
			"<think>想</think>\n\n<think>又想</think>\n<think>三想</think>\n<think>四想</think>正文", "正文"},
		"a stub of the tag": {pieceModel{{thinking: "想", text: "\n<thi", tokens: 7}},
			"<think>想</think>\n\n<thi", "<thi"},
		"nothing but white space around it": {pieceModel{{text: "\n"}, {thinking: "想", text: "\n", tokens: 7}},
			"\n<think>想</think>\n\n", ""},
		"nothing but white space before it": {pieceModel{{text: "\n"}, {thinking: "想", tokens: 7}},
			"\n<think>想", ""},
		"only thinking": {pieceModel{{thinking: "想", tokens: 7}, {text: ""}},
			"<think>想</think>\n", ""},
		"no thinking": {pieceModel{{text: "正"}, {text: "文", tokens: 7}},
			"正文", "正文"},
	} {
		u := &LLMUsecase{}
		got, usage := "", schema.TokenUsage{}
		add := func(_ context.Context, dataType, chunk string) error {
			if dataType != "data" {
				t.Errorf("%s: event %q", name, dataType)
			}
			got += chunk
			return nil
		}
		if err := u.ChatWithAgent(t.Context(), c.pieces, nil, &usage, add); err != nil || got != c.page || usage.TotalTokens != 7 {
			t.Errorf("%s, page: %q, %d tokens, %v; want %q", name, got, usage.TotalTokens, err, c.page)
		}
		got, usage = "", schema.TokenUsage{}
		events := make(chan domain.SSEEvent, 100)
		thinking, err := (&ChatUsecase{llmUsecase: u}).chatWithoutThinking(t.Context(), c.pieces, nil, &usage, add, events)
		if err != nil || got != c.api || thinking != 0 || usage.TotalTokens != 7 {
			t.Errorf("%s, api: %q, %d characters of thinking, %d tokens, %v; want %q", name, got, thinking, usage.TotalTokens, err, c.api)
		}
	}
}

// An end tag without a start tag shows only when it comes that what was
// passed on is thinking: its length is reported then. Where the thinking was
// recognized before, or the text has the start tag as well, tags are text.
func TestStreamLoneThinkingEnd(t *testing.T) {
	for name, c := range map[string]struct {
		pieces pieceModel
		want   string
	}{
		"in one piece":          {pieceModel{{text: "先想\n</think>\n\n正文"}}, "正文"},
		"in pieces":             {pieceModel{{text: "先"}, {text: "想</th"}, {text: "ink>"}, {text: "\n"}, {text: "正文"}}, "正文"},
		"nothing after it":      {pieceModel{{text: "先想</think>\n"}}, ""},
		"with a start tag":      {pieceModel{{text: "写作 <think> 和 </think>"}}, "写作 <think> 和 </think>"},
		"after thinking":        {pieceModel{{text: "<think>想</think>"}, {text: "以 </think> 结束"}}, "以 </think> 结束"},
		"after thinking apart":  {pieceModel{{thinking: "想"}, {text: "以 </think> 结束"}}, "以 </think> 结束"},
		"never an end tag":      {pieceModel{{text: "正文 </thin"}}, "正文 </thin"},
		"nothing but a stub":    {pieceModel{{text: "<thi"}}, "<thi"},
		"an empty answer":       {pieceModel{}, ""},
		"second tag stays text": {pieceModel{{text: "想</think>正文 </think>"}}, "正文 </think>"},
	} {
		got, usage := "", schema.TokenUsage{}
		thinking, err := (&ChatUsecase{llmUsecase: &LLMUsecase{}}).chatWithoutThinking(t.Context(), c.pieces, nil, &usage,
			func(_ context.Context, _, chunk string) error { got += chunk; return nil }, make(chan domain.SSEEvent, 100))
		if err != nil {
			t.Errorf("%s: %v", name, err)
		}
		if rest := string([]rune(got)[thinking:]); rest != c.want {
			t.Errorf("%s: %q without the first %d characters is %q, want %q", name, got, thinking, rest, c.want)
		}
	}
}
