package domain

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"html"
	"net/url"
	"strings"
	"unicode"
	"unicode/utf8"
)

// ErrInvalidStaticFileKey is returned for empty keys or keys with path traversal.
var ErrInvalidStaticFileKey = errors.New("invalid static file key")

// NormalizeStaticFileKey turns a request path ("/static-file/<key>" or "<key>")
// into an object key, rejecting empty keys, directories and ".." segments.
// Reading an object, deciding who may read it and recording where it is used
// all go through this one function, so they always mean the same object.
func NormalizeStaticFileKey(p string) (string, error) {
	key := strings.TrimPrefix(p, "/")
	key = strings.TrimPrefix(key, Bucket+"/")
	key = strings.TrimLeft(key, "/")
	if key == "" || strings.HasSuffix(key, "/") || strings.ContainsRune(key, '\x00') {
		return "", ErrInvalidStaticFileKey
	}
	for _, seg := range strings.Split(key, "/") {
		if seg == "" || seg == "." || seg == ".." {
			return "", ErrInvalidStaticFileKey
		}
	}
	return key, nil
}

// FileKeyHash is how an object key is stored in the attachment tables: the
// key itself opens the file in mode off, so it is never written there.
func FileKeyHash(key string) string {
	sum := sha256.Sum256([]byte(key))
	return hex.EncodeToString(sum[:])
}

// FileKeyPrefix is the first segment of an object key: the knowledge base
// it was uploaded to, or a random id for uploads made without one.
func FileKeyPrefix(key string) string {
	prefix, _, ok := strings.Cut(key, "/")
	if !ok {
		return ""
	}
	return prefix
}

const (
	fileKeyMarker        = Bucket + "/"
	fileKeyMarkerEncoded = Bucket + "%2f"
	// maxFileKeyLength: object keys are at most 1024 bytes; longer matches
	// are not links to files
	maxFileKeyLength = 1024
)

// ContentMayHaveFiles reports whether text can contain a link to an
// uploaded file at all.
func ContentMayHaveFiles(text string) bool {
	return strings.Contains(text, Bucket)
}

// ExtractFileKeys returns the object keys of the uploaded files that text
// (HTML or Markdown) links to, in order of appearance, without duplicates.
// Any "static-file/<key>" counts, whatever the attribute, host or base path
// in front of it, with the query and fragment removed and the escaping of
// the page (HTML entities) and of the URL (percent encoding) undone, as a
// browser does.
func ExtractFileKeys(text string) []string {
	if !ContentMayHaveFiles(text) {
		return nil
	}
	// "\/" is how JSON embedded in an attribute may write a slash
	text = strings.ReplaceAll(html.UnescapeString(text), `\/`, "/")
	var keys []string
	seen := map[string]bool{}
	for pos := 0; ; {
		i := strings.Index(text[pos:], Bucket)
		if i < 0 {
			return keys
		}
		start := pos + i
		pos = start + len(Bucket)
		rest := text[start:]
		encoded := false
		switch {
		case strings.HasPrefix(rest, fileKeyMarker):
			rest = rest[len(fileKeyMarker):]
		case len(rest) >= len(fileKeyMarkerEncoded) && strings.EqualFold(rest[:len(fileKeyMarkerEncoded)], fileKeyMarkerEncoded):
			// a link carried in a parameter of another link
			encoded = true
			rest = rest[len(fileKeyMarkerEncoded):]
		default:
			continue
		}
		raw := cutFileURL(rest, urlDelimiter(text[:start]))
		if j := strings.IndexAny(raw, "?#"); j >= 0 {
			raw = raw[:j]
		}
		if encoded {
			if j := strings.IndexByte(raw, '&'); j >= 0 {
				raw = raw[:j]
			}
		}
		if len(raw) > 3*maxFileKeyLength {
			continue
		}
		if dec, err := url.PathUnescape(raw); err == nil {
			raw = dec
		}
		key, err := NormalizeStaticFileKey(fileKeyMarker + raw)
		if err != nil || len(key) > maxFileKeyLength || !utf8.ValidString(key) || seen[key] {
			continue
		}
		seen[key] = true
		keys = append(keys, key)
	}
}

// urlDelimiter returns the character in front of the URL that before ends
// in: a quote, "(", "<", or 0 for a bare link.
func urlDelimiter(before string) rune {
	for len(before) > 0 {
		r, size := utf8.DecodeLastRuneInString(before)
		if unicode.IsSpace(r) {
			return 0
		}
		switch r {
		case '"', '\'', '`', '(', '<':
			return r
		case '>', ')', '[', ']', '{', '}', ',':
			return 0
		}
		before = before[:len(before)-size]
	}
	return 0
}

// cutFileURL returns the part of s that belongs to the URL opened by delim.
func cutFileURL(s string, delim rune) string {
	depth := 0
	for i, r := range s {
		if r == '\n' || r == '\r' || r == '\\' {
			return s[:i]
		}
		switch delim {
		case '"', '\'', '`':
			// quoted: spaces and brackets are part of the URL
			if r == delim {
				return s[:i]
			}
			continue
		case '<':
			if r == '>' {
				return s[:i]
			}
			continue
		}
		if unicode.IsSpace(r) {
			return s[:i]
		}
		switch r {
		case '"', '\'', '`', '<', '>', ']', '}':
			return s[:i]
		case '(':
			depth++
		case ')':
			if depth == 0 {
				return s[:i]
			}
			depth--
		}
	}
	return s
}

// ExtractJSONFileKeys returns the object keys linked from any string in the
// JSON form of v (site settings).
func ExtractJSONFileKeys(v any) ([]string, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	if !ContentMayHaveFiles(string(raw)) {
		return nil, nil
	}
	var tree any
	if err := json.Unmarshal(raw, &tree); err != nil {
		return nil, err
	}
	var keys []string
	seen := map[string]bool{}
	var walk func(any)
	walk = func(n any) {
		switch t := n.(type) {
		case string:
			for _, k := range ExtractFileKeys(t) {
				if !seen[k] {
					seen[k] = true
					keys = append(keys, k)
				}
			}
			// a setting that is nothing but a link may contain spaces
			if s := strings.TrimSpace(t); strings.HasPrefix(s, "/"+fileKeyMarker) && !strings.ContainsAny(s, "<>\"'()\n") {
				for _, k := range ExtractFileKeys(`"` + s + `"`) {
					if !seen[k] {
						seen[k] = true
						keys = append(keys, k)
					}
				}
			}
		case []any:
			for _, e := range t {
				walk(e)
			}
		case map[string]any:
			for _, e := range t {
				walk(e)
			}
		}
	}
	walk(tree)
	return keys, nil
}
