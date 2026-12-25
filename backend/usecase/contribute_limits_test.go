package usecase

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"
)

type limitPart struct {
	text  string
	times int
}

func (p *limitPart) UnmarshalJSON(b []byte) error {
	return json.Unmarshal(b, &[]any{&p.text, &p.times})
}

type limitBody []limitPart

func (b limitBody) String() string {
	var out strings.Builder
	for _, p := range b {
		out.WriteString(strings.Repeat(p.text, p.times))
	}
	return out.String()
}

// The same cases as for the page of the submitter and of the reviewer, which
// count what the editor reads (web/app/tests/contribute-check.test.mjs).
func TestContributeLimits(t *testing.T) {
	b, err := os.ReadFile("testdata/contribute_limits.json")
	if err != nil {
		t.Fatal(err)
	}
	var file struct {
		Limits map[string]int
		Cases  []struct {
			Name          string
			Markdown      bool
			Parts, Before limitBody
			Refused       string
			OnlyRead      bool `json:"only_read"`
		}
	}
	if err := json.Unmarshal(b, &file); err != nil {
		t.Fatal(err)
	}
	if len(file.Limits) != len(contributeLimits) || len(file.Cases) < 70 {
		t.Fatalf("%d limits, %d cases", len(file.Limits), len(file.Cases))
	}
	for _, l := range contributeLimits {
		if file.Limits[l.key] != l.max {
			t.Errorf("%s: %v here, %v in the file", l.key, l.max, file.Limits[l.key])
		}
	}
	for _, c := range file.Cases {
		body := c.Parts.String()
		err := checkContributeBody(c.Markdown, c.Before.String(), body)
		if c.OnlyRead {
			// only the editor tells: accepted here, and not possible to approve
			c.Refused = ""
		}
		if c.Refused == "" {
			if err != nil {
				t.Errorf("%s: %v", c.Name, err)
			}
			continue
		}
		var refused *ContributeRefusal
		if !errors.As(err, &refused) || !strings.HasPrefix(refused.Msg, "内容太多或太复杂，不能提交："+c.Refused) {
			t.Errorf("%s: %v, want %s", c.Name, err, c.Refused)
		}
		// what administrators save and what MCP writes is as before: none of
		// these is harmful content
		for _, f := range CheckMCPContent(c.Markdown, c.Before.String(), body) {
			if strings.Contains(f.String(), "最多") {
				t.Errorf("%s: limited outside of contributions: %s", c.Name, f)
			}
		}
	}
}

// Numbers a page reads otherwise than as decimal digits.
func TestContributeSpanValues(t *testing.T) {
	for value, want := range map[string]int{
		"": 1, "0": 1, "-5": 1, "x": 1, "2": 2, " 7 ": 7, "12px": 12, "1e3": 1000, "0x64": 100, "NaN": 1,
	} {
		if got := spanOf(value); got != want {
			t.Errorf("%q: %v, want %v", value, got, want)
		}
	}
	for _, value := range []string{"Infinity", "1e999", strings.Repeat("9", 400), "99999999999999999999"} {
		if got := spanOf(value); got < 1e9 {
			t.Errorf("%.20q: %v", value, got)
		}
	}
	// written with entities, unclosed, without rows or in another table
	for _, body := range []string{
		`<table><tr><td colspan="&#57;999">x</td></tr></table>`,
		`<table><tr><td COLSPAN='999'>x`,
		`<table><td colspan=999>x`,
		`<table><tr><td><table><tr><th colspan="999">x</th></tr></table></td></tr></table>`,
		`<table><tr><td colspan="999" colspan="1">x</td></tr></table>`,
	} {
		if err := checkContributeLimits(false, "", body); err == nil || !strings.Contains(err.Error(), "列") {
			t.Errorf("accepted: %s", body)
		}
		if err := checkContributeLimits(true, "", "a\n\n"+body+"\n"); err == nil {
			t.Errorf("accepted in Markdown: %s", body)
		}
	}
}

// An original that is too long can be changed, not replaced.
func TestContributeLongOriginal(t *testing.T) {
	line := "一段说明，中文和 English 混排。"
	var old strings.Builder
	for i := range 20_000 {
		fmt.Fprintf(&old, "%d %s\n\n", i, line)
	}
	base := old.String()
	for name, c := range map[string]struct {
		body string
		ok   bool
	}{
		"a few words in many places": {strings.ReplaceAll(base, "99 一段", "99 这一段"), true},
		"shorter":                    {base[:len(base)/2], true},
		"different lines":            {strings.ReplaceAll(base, "一段", "这段"), false},
		"much longer":                {base + strings.Repeat("新的一段内容。\n\n", 2000), false},
	} {
		err := checkContributeLimits(true, base, c.body)
		if (err == nil) != c.ok {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// A few letters changed in a long paragraph, in several places as well, are
// told from another text.
func TestContributeChanges(t *testing.T) {
	text := strings.Repeat("一段话和说明文字，a_b。", 400)
	at := func(i int) int { return len(string([]rune(text)[:i])) }
	for name, c := range map[string]struct {
		now  string
		want int
	}{
		"the same":              {text, 0},
		"added":                 {"改了" + text, 2},
		"added in two places":   {text[:at(500)] + "改了" + text[at(500):at(3000)] + "三个字" + text[at(3000):], 5},
		"replaced":              {text[:at(500)] + "换" + text[at(501):], 1},
		"a long part taken out": {text[:at(500)] + text[at(4000):], 1},
		"taken out in places":   {text[:at(500)] + text[at(503):at(3000)] + text[at(3004):], 7},
		"letters everywhere":    {strings.ReplaceAll(text, "一", "二"), 101},
		"another text":          {strings.Repeat("*a ", 2000), 101},
	} {
		if got := contributeChanges(c.now, text, 100); got != c.want {
			t.Errorf("%s: %d, want %d", name, got, c.want)
		}
	}
}

// Counting takes a time that grows with the length of the body, not faster.
func TestContributeLimitsAreFast(t *testing.T) {
	const size = 1 << 17
	for _, unit := range []string{
		"`", "`a ", "``a`", "\\", "[", "](", "<a", "<td>", "<table>", "<table><tr><td rowspan=9999>", "|", "|\n", "a|\n-|\n",
		"\u200b", "a\u200d", "中a", "ب", "ب ", "\xff", "- ", "> ", "a@a.", "```\n", "<p>", "<pre>\n", "\n", "1. a\n",
		"[a](b) ", "[a](", "[![a](b)](c) ", "a|b\n-|-\nc|d\n", "a\\|", "一二三四五六七八九十",
	} {
		body := strings.Repeat(unit, size/len(unit))
		for _, markdown := range []bool{false, true} {
			start := time.Now()
			// the original is counted as well
			_ = checkContributeLimits(markdown, body, body+"x")
			// some 0.1 s, ten times as long with the race detector; whatever
			// goes through the body again and again takes minutes
			if d := time.Since(start); d > 15*time.Second {
				t.Errorf("%q (Markdown %v): %s", unit, markdown, d)
			}
		}
	}
}
