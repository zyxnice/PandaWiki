package usecase

import "testing"

// thinkingStreamFilter gives the same answer however the stream is cut: the
// thinking at its start is left out, everything else is kept as it is.
func TestThinkingStreamFilter(t *testing.T) {
	for in, want := range map[string]string{
		"<think>secret</think>\nStep one\ntwo ":      "Step one\ntwo ",
		"\n <think>\nsecret < </thin </think>\n\n答案": "答案",
		"<think></think>答案":                          "答案",
		"<think>secret":                              "", // cut off while thinking
		"<think>a</think>\n<think>b</think>\n答案":     "答案",
		"<think>a</think> <th":                       "<th",
		"<think>secret</think>\n":                    "",
		"":                                           "",
		" \n答案":                                      " \n答案",
		"<b>bold</b>":                                "<b>bold</b>",
		"<th":                                        "<th",
		"<thinker> <think>x</think>":                 "<thinker> <think>x</think>",
		"<think>a</think>b <think>c</think> d":       "b <think>c</think> d",
	} {
		// in two pieces cut anywhere, and byte by byte
		for cut := range len(in) + 1 {
			f := newThinkingStreamFilter()
			if got := f.Append(in[:cut]) + f.Append(in[cut:]) + f.Flush(); got != want {
				t.Errorf("%q cut at %d: %q, want %q", in, cut, got, want)
			}
		}
		f := newThinkingStreamFilter()
		got := ""
		for i := range len(in) {
			got += f.Append(in[i : i+1])
		}
		if got += f.Flush(); got != want {
			t.Errorf("%q byte by byte: %q, want %q", in, got, want)
		}
	}
}
