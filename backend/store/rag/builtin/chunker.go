// Package builtin is PandaWiki's own retrieval engine: Markdown-aware
// chunking, embeddings from the configured model, vectors persisted in
// MySQL and searched in process memory, plus an in-process keyword recall.
package builtin

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

// Chunk is one retrievable piece of a document.
type Chunk struct {
	Seq int
	// Path is the heading breadcrumb, e.g. "部署 > 外部 Redis".
	Path string
	// Text is the chunk body (Markdown), without the breadcrumb.
	Text string
}

// ChunkOptions controls the size of chunks, counted in runes.
type ChunkOptions struct {
	// Target is the size a chunk is filled up to.
	Target int
	// Max is the hard limit for one chunk; longer blocks are split.
	Max int
	// Overlap is carried from the end of a hard-split block into the next piece.
	Overlap int
	// MinSection: a section body shorter than this is merged with the
	// following section instead of becoming its own chunk.
	MinSection int
}

var DefaultChunkOptions = ChunkOptions{Target: 600, Max: 1000, Overlap: 80, MinSection: 120}

type section struct {
	path   []string
	blocks []string
}

// SplitMarkdown splits a Markdown document along its structure: headings
// start sections, blank lines separate blocks, fenced code blocks and tables
// stay whole unless they exceed Max. Blocks are packed into chunks of about
// Target runes; a chunk never crosses a heading unless the section is tiny.
func SplitMarkdown(markdown string, opt ChunkOptions) []Chunk {
	if opt.Target <= 0 {
		opt = DefaultChunkOptions
	}
	if opt.Max < opt.Target {
		opt.Max = opt.Target
	}
	sections := parseSections(markdown)

	var chunks []Chunk
	var cur strings.Builder
	var curPath string
	flush := func() {
		text := strings.TrimSpace(cur.String())
		cur.Reset()
		if text == "" {
			return
		}
		chunks = append(chunks, Chunk{Seq: len(chunks), Path: curPath, Text: text})
	}
	add := func(block string) {
		n := runeLen(block)
		if cur.Len() > 0 && runeLen(cur.String())+n+2 > opt.Target {
			flush()
		}
		if n > opt.Max {
			flush()
			for _, piece := range hardSplit(block, opt) {
				cur.WriteString(piece)
				flush()
			}
			return
		}
		if cur.Len() > 0 {
			cur.WriteString("\n\n")
		}
		cur.WriteString(block)
	}

	for i, s := range sections {
		path := strings.Join(s.path, " > ")
		body := runeLen(strings.Join(s.blocks, "\n\n"))
		pending := cur.Len() > 0
		if pending && path != curPath {
			// The previous section was tiny and is waiting to be merged; keep
			// merging only while it stays small, and name the heading inline.
			if runeLen(cur.String())+body > opt.Target {
				flush()
				pending = false
			} else if len(s.path) > 0 {
				cur.WriteString("\n\n")
				cur.WriteString(strings.Repeat("#", min(len(s.path), 6)) + " " + s.path[len(s.path)-1])
			}
		}
		if !pending {
			curPath = path
		}
		for _, b := range s.blocks {
			add(b)
		}
		nextExists := i+1 < len(sections)
		if !nextExists || runeLen(cur.String()) >= opt.MinSection {
			flush()
		}
	}
	flush()
	return chunks
}

func parseSections(markdown string) []section {
	markdown = strings.ReplaceAll(markdown, "\r\n", "\n")
	lines := strings.Split(markdown, "\n")

	var sections []section
	var headings []string // headings[i] is the current level-(i+1) heading
	cur := section{}
	var block []string
	inFence := ""
	endBlock := func() {
		text := strings.TrimRight(strings.Join(block, "\n"), " \t\n")
		block = block[:0]
		if strings.TrimSpace(text) != "" {
			cur.blocks = append(cur.blocks, text)
		}
	}
	startSection := func(level int, title string) {
		endBlock()
		if len(cur.blocks) > 0 {
			sections = append(sections, cur)
		}
		if level > len(headings) {
			for len(headings) < level-1 {
				headings = append(headings, "")
			}
			headings = append(headings, title)
		} else {
			headings = append(headings[:level-1], title)
		}
		path := make([]string, 0, len(headings))
		for _, h := range headings {
			if h != "" {
				path = append(path, h)
			}
		}
		cur = section{path: path}
	}

	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if inFence != "" {
			block = append(block, line)
			if strings.HasPrefix(trimmed, inFence) {
				inFence = ""
				endBlock()
			}
			continue
		}
		if strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "~~~") {
			endBlock()
			inFence = trimmed[:3]
			block = append(block, line)
			continue
		}
		if level, title, ok := atxHeading(trimmed); ok {
			startSection(level, title)
			continue
		}
		if trimmed == "" {
			endBlock()
			continue
		}
		// A table row directly after a non-table line starts a new block, so
		// tables are kept apart from the paragraph introducing them.
		if len(block) > 0 && isTableRow(trimmed) != isTableRow(strings.TrimSpace(block[len(block)-1])) {
			endBlock()
		}
		block = append(block, line)
	}
	endBlock()
	if len(cur.blocks) > 0 {
		sections = append(sections, cur)
	}
	return sections
}

func atxHeading(line string) (int, string, bool) {
	level := 0
	for level < len(line) && line[level] == '#' {
		level++
	}
	if level == 0 || level > 6 || (level < len(line) && line[level] != ' ' && line[level] != '\t') {
		return 0, "", false
	}
	title := strings.TrimSpace(strings.TrimRight(strings.TrimSpace(line[level:]), "#"))
	if title == "" {
		return 0, "", false
	}
	return level, title, true
}

func isTableRow(line string) bool {
	return strings.HasPrefix(line, "|")
}

// hardSplit cuts an oversized block, preferring line and sentence ends, and
// carries opt.Overlap runes into the next piece. Table and code blocks are
// cut at line ends so rows stay intact.
func hardSplit(block string, opt ChunkOptions) []string {
	runes := []rune(block)
	var pieces []string
	start := 0
	for start < len(runes) {
		end := start + opt.Target
		if end >= len(runes) {
			pieces = append(pieces, string(runes[start:]))
			break
		}
		// look back for a good boundary, at most half a chunk
		cut := -1
		for i := end; i > start+opt.Target/2; i-- {
			if runes[i-1] == '\n' {
				cut = i
				break
			}
		}
		if cut < 0 {
			for i := end; i > start+opt.Target/2; i-- {
				if isSentenceEnd(runes[i-1]) {
					cut = i
					break
				}
			}
		}
		if cut < 0 {
			cut = end
		}
		pieces = append(pieces, strings.TrimSpace(string(runes[start:cut])))
		next := cut - opt.Overlap
		if next <= start {
			next = cut
		}
		// start the overlap after a space or sentence end when there is one close by
		for i := next; i < cut && i < next+opt.Overlap/2; i++ {
			if unicode.IsSpace(runes[i]) || isSentenceEnd(runes[i]) {
				next = i + 1
				break
			}
		}
		start = next
	}
	return pieces
}

func isSentenceEnd(r rune) bool {
	switch r {
	case '。', '！', '？', '；', '.', '!', '?', ';', '\n':
		return true
	}
	return false
}

func runeLen(s string) int { return utf8.RuneCountInString(s) }

// EmbeddingText is what is sent to the embedding model for a chunk: the
// document title and heading path give the chunk its context.
func EmbeddingText(title string, c Chunk) string {
	var b strings.Builder
	b.WriteString(title)
	if c.Path != "" {
		b.WriteString(" > ")
		b.WriteString(c.Path)
	}
	b.WriteString("\n")
	b.WriteString(c.Text)
	return b.String()
}
