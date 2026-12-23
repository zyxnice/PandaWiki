package domain

import (
	"strings"
	"testing"

	"github.com/go-playground/validator"
)

func TestShareDocumentFeedbackReqPlainText(t *testing.T) {
	r := ShareDocumentFeedbackReq{
		Content:              " \n第 2 步\x00有误\x1b[31m：\r\n<b>应为</b>\t3 \u0085",
		CorrectionSuggestion: "\u0000 \t",
	}
	r.Normalize()
	// markup stays as typed: it is text, never HTML
	if want := "第 2 步有误[31m：\n<b>应为</b>\t3"; r.Content != want {
		t.Errorf("content %q, want %q", r.Content, want)
	}
	if r.CorrectionSuggestion != "" {
		t.Errorf("suggestion %q", r.CorrectionSuggestion)
	}
}

func TestShareDocumentFeedbackReqLimits(t *testing.T) {
	v := validator.New()
	long, tooLong := strings.Repeat("字", 1000), strings.Repeat("字", 1001)
	for name, tc := range map[string]struct {
		req ShareDocumentFeedbackReq
		ok  bool
	}{
		"longest":             {ShareDocumentFeedbackReq{NodeID: "n", Content: long, CorrectionSuggestion: long, CaptchaToken: "t"}, true},
		"no suggestion":       {ShareDocumentFeedbackReq{NodeID: "n", Content: "看不懂", CaptchaToken: "t"}, true},
		"content too long":    {ShareDocumentFeedbackReq{NodeID: "n", Content: tooLong, CaptchaToken: "t"}, false},
		"suggestion too long": {ShareDocumentFeedbackReq{NodeID: "n", Content: "x", CorrectionSuggestion: tooLong, CaptchaToken: "t"}, false},
		"blank content":       {ShareDocumentFeedbackReq{NodeID: "n", Content: " \n\x00", CaptchaToken: "t"}, false},
		"no document":         {ShareDocumentFeedbackReq{Content: "x", CaptchaToken: "t"}, false},
		"no captcha":          {ShareDocumentFeedbackReq{NodeID: "n", Content: "x"}, false},
	} {
		tc.req.Normalize()
		if err := v.Struct(&tc.req); (err == nil) != tc.ok {
			t.Errorf("%s: %v", name, err)
		}
	}
}
