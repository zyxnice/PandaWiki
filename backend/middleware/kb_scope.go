package middleware

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/labstack/echo/v4"
)

// Knowledge base fields: the request field a route's handler reads the
// knowledge base id from. Every route checked by ValidateKBUserPerm names
// its field explicitly, so the permission check and the handler always use
// the same value.
const (
	KBFieldKBID = "kb_id" // all routes except the knowledge base itself
	KBFieldID   = "id"    // /api/v1/knowledge_base/detail
)

// CtxKeyKBID is the echo context key holding the knowledge base id the
// permission check was made for.
const CtxKeyKBID = "pw_checked_kb_id"

var errKBMissing = errors.New("knowledge base id is required")

// kbIDError is a request the knowledge base id cannot be read from
// unambiguously; it is answered with 400 (415 for an unsupported body).
type kbIDError struct {
	status int
	msg    string
}

func (e *kbIDError) Error() string { return e.msg }

func badKBRequest(format string, args ...any) error {
	return &kbIDError{status: http.StatusBadRequest, msg: fmt.Sprintf(format, args...)}
}

// ResolveKBID reads the knowledge base id from field the same way the
// handler's binding does (echo's DefaultBinder through MyBinder):
//
//   - GET/DELETE/HEAD: the query string;
//   - POST/PUT/PATCH: the JSON body. No checked route binds a form body,
//     so other content types are refused (a form would bind nothing and
//     the handler would run without the checked id).
//
// Struct binding matches names case-insensitively (encoding/json and echo's
// query/form binding: bytes.EqualFold / strings.EqualFold) and the last or
// an arbitrary occurrence wins, while a map lookup is exact. So anything
// that two parsers could read differently is rejected instead of guessed:
// a repeated field, any spelling of its name but the exact one, a
// non-string value, a value in the query string as well, invalid
// JSON or trailing data after it, and (for the id field) a kb_id that
// differs. A missing or empty id is rejected too.
func ResolveKBID(c echo.Context, field string) (string, error) {
	req := c.Request()
	switch req.Method {
	case http.MethodGet, http.MethodDelete, http.MethodHead:
		return kbIDFromValues(c.QueryParams(), field)
	case http.MethodPost, http.MethodPut, http.MethodPatch:
		return kbIDFromBody(c, field)
	default:
		return "", badKBRequest("method %s not supported", req.Method)
	}
}

// kbIDFromValues reads field from query or form values.
func kbIDFromValues(values url.Values, field string) (string, error) {
	id, found, err := singleValue(values, field)
	if err != nil {
		return "", err
	}
	if !found || id == "" {
		return "", errKBMissing
	}
	if field != KBFieldKBID {
		other, found, err := singleValue(values, KBFieldKBID)
		if err != nil {
			return "", err
		}
		if found && other != id {
			return "", badKBRequest("%s and %s differ", field, KBFieldKBID)
		}
	}
	return id, nil
}

// singleValue returns the only value of field; a key matching it only
// case-insensitively, several keys, or several values are an error.
func singleValue(values url.Values, field string) (string, bool, error) {
	var got []string
	keys := 0
	for k, v := range values {
		if strings.EqualFold(k, field) {
			if k != field {
				// struct binding would read it, c.QueryParam would not
				return "", false, badKBRequest("%s must be spelled exactly", field)
			}
			keys++
			got = append(got, v...)
		}
	}
	if keys == 0 {
		return "", false, nil
	}
	if keys > 1 || len(got) != 1 {
		return "", false, badKBRequest("%s must be given exactly once", field)
	}
	return got[0], true, nil
}

func kbIDFromBody(c echo.Context, field string) (string, error) {
	req := c.Request()
	if req.ContentLength == 0 {
		// echo's BindBody does not bind an empty body
		return "", errKBMissing
	}
	ctype := req.Header.Get(echo.HeaderContentType)
	base, _, _ := strings.Cut(ctype, ";")
	switch strings.TrimSpace(base) { // compared exactly, like echo's BindBody
	case echo.MIMEApplicationJSON:
		// the handler binds only the body: a knowledge base id in the query
		// string would be a second, unchecked value
		if hasFold(c.QueryParams(), field) || (field != KBFieldKBID && hasFold(c.QueryParams(), KBFieldKBID)) {
			return "", badKBRequest("%s must be in the request body", field)
		}
		body, err := io.ReadAll(req.Body)
		if err != nil {
			return "", badKBRequest("read request body: %v", err)
		}
		req.Body = io.NopCloser(bytes.NewReader(body))
		return kbIDFromJSON(body, field)
	default:
		return "", &kbIDError{status: http.StatusUnsupportedMediaType, msg: "unsupported content type"}
	}
}

func hasFold(values url.Values, field string) bool {
	for k := range values {
		if strings.EqualFold(k, field) {
			return true
		}
	}
	return false
}

// kbIDFromJSON reads field from a JSON object body. encoding/json matches
// object keys to struct fields with bytes.EqualFold after unescaping, so
// every key equal to field under that rule counts.
func kbIDFromJSON(body []byte, field string) (string, error) {
	dec := json.NewDecoder(bytes.NewReader(body))
	if tok, err := dec.Token(); err != nil || tok != json.Delim('{') {
		return "", badKBRequest("request body must be a JSON object")
	}
	var id, kbID string
	var idCount, kbIDCount int
	for dec.More() {
		tok, err := dec.Token()
		if err != nil {
			return "", badKBRequest("invalid JSON body")
		}
		key, _ := tok.(string)
		var raw json.RawMessage
		if err := dec.Decode(&raw); err != nil {
			return "", badKBRequest("invalid JSON body")
		}
		isField := strings.EqualFold(key, field)
		isKBID := field != KBFieldKBID && strings.EqualFold(key, KBFieldKBID)
		if !isField && !isKBID {
			continue
		}
		if key != field && key != KBFieldKBID {
			return "", badKBRequest("%s must be spelled exactly", key)
		}
		var s string
		if err := json.Unmarshal(raw, &s); err != nil || bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
			return "", badKBRequest("%s must be a string", key)
		}
		if isField {
			idCount++
			id = s
		} else {
			kbIDCount++
			kbID = s
		}
	}
	if tok, err := dec.Token(); err != nil || tok != json.Delim('}') {
		return "", badKBRequest("invalid JSON body")
	}
	if _, err := dec.Token(); err != io.EOF {
		return "", badKBRequest("unexpected data after the JSON body")
	}
	if idCount > 1 || kbIDCount > 1 {
		return "", badKBRequest("%s must be given exactly once", field)
	}
	if idCount == 0 || id == "" {
		return "", errKBMissing
	}
	if kbIDCount == 1 && kbID != id {
		return "", badKBRequest("%s and %s differ", field, KBFieldKBID)
	}
	return id, nil
}
