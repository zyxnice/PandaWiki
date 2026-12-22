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

// KBScope describes where a route's handler reads the knowledge base id.
type KBScope struct {
	// Field is the request field (KBFieldKBID or KBFieldID).
	Field string
	// Multipart: the body is multipart/form-data (file uploads) instead of
	// JSON. The handler must take the id from CheckedKBID, not FormValue.
	Multipart bool
	// Optional: a request without the field runs without a knowledge base
	// (CheckedKBID returns ""), for a caller with the permission on at
	// least one knowledge base (RequireAnyKBPerm). The handler must then
	// not use any knowledge base.
	Optional bool
}

// multipartMemory bounds the multipart form kept in memory while reading
// the knowledge base id; larger files go to temporary files. The handler
// reuses the parsed form, so the body is read once.
const multipartMemory = 1 << 20

// CheckedKBID returns the knowledge base id the permission check was made
// for ("" for an optional scope without one).
func CheckedKBID(c echo.Context) string {
	id, _ := c.Get(CtxKeyKBID).(string)
	return id
}

// ErrKBMissing: the request has no knowledge base id.
var ErrKBMissing = errors.New("knowledge base id is required")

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
//   - POST/PUT/PATCH: the JSON body. Other content types are refused (a
//     form would bind nothing and the handler would run without the
//     checked id).
//
// Struct binding matches names case-insensitively (encoding/json and echo's
// query/form binding: bytes.EqualFold / strings.EqualFold) and the last or
// an arbitrary occurrence wins, while a map lookup is exact. So anything
// that two parsers could read differently is rejected instead of guessed:
// a repeated field, any spelling of its name but the exact one, a
// non-string value, invalid JSON or trailing data after it, and (for the id
// field) a kb_id that differs. The same field in the query string of a
// body request is accepted only with the same value. A missing or empty id
// is rejected too.
func ResolveKBID(c echo.Context, field string) (string, error) {
	return resolveKBID(c, KBScope{Field: field})
}

// ResolveKBIDScope is ResolveKBID for a route described by scope; it
// returns ErrKBMissing when the request has no id (for an Optional scope
// the request then runs without a knowledge base).
func ResolveKBIDScope(c echo.Context, scope KBScope) (string, error) {
	return resolveKBID(c, scope)
}

func resolveKBID(c echo.Context, scope KBScope) (string, error) {
	req := c.Request()
	switch req.Method {
	case http.MethodGet, http.MethodDelete, http.MethodHead:
		return kbIDFromValues(c.QueryParams(), scope.Field)
	case http.MethodPost, http.MethodPut, http.MethodPatch:
		return kbIDFromBody(c, scope)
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
		return "", ErrKBMissing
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

// queryAlso returns the values of field (and of kb_id for the id field) in
// the query string of a body request; each must be given once, spelled
// exactly.
func queryAlso(query url.Values, field string) ([]string, error) {
	var vals []string
	names := []string{field}
	if field != KBFieldKBID {
		names = append(names, KBFieldKBID)
	}
	for _, name := range names {
		v, found, err := singleValue(query, name)
		if err != nil {
			return nil, err
		}
		if found {
			vals = append(vals, v)
		}
	}
	return vals, nil
}

// sameAsQuery accepts the id read from the body only if every value of the
// field in the query string is the same.
func sameAsQuery(id string, queryVals []string, field string) error {
	for _, v := range queryVals {
		if v != id {
			return badKBRequest("%s in the query string differs from the request body", field)
		}
	}
	return nil
}

func kbIDFromBody(c echo.Context, scope KBScope) (string, error) {
	req := c.Request()
	field := scope.Field
	queryVals, err := queryAlso(c.QueryParams(), field)
	if err != nil {
		return "", err
	}
	if req.ContentLength == 0 {
		// echo's BindBody does not bind an empty body
		if len(queryVals) > 0 {
			return "", badKBRequest("%s must be in the request body", field)
		}
		return "", ErrKBMissing
	}
	ctype := req.Header.Get(echo.HeaderContentType)
	base, _, _ := strings.Cut(ctype, ";")
	base = strings.TrimSpace(base) // compared exactly, like echo's BindBody
	var id string
	switch {
	case !scope.Multipart && base == echo.MIMEApplicationJSON:
		body, err := io.ReadAll(req.Body)
		if err != nil {
			return "", badKBRequest("read request body: %v", err)
		}
		req.Body = io.NopCloser(bytes.NewReader(body))
		id, err = kbIDFromJSON(body, field)
		if err != nil {
			if errors.Is(err, ErrKBMissing) && len(queryVals) > 0 {
				// the handler binds only the body: the query value would
				// be checked but not used
				return "", badKBRequest("%s must be in the request body", field)
			}
			return "", err
		}
	case scope.Multipart && base == echo.MIMEMultipartForm:
		id, err = kbIDFromMultipart(req, field, queryVals)
		if err != nil {
			return "", err
		}
	default:
		return "", &kbIDError{status: http.StatusUnsupportedMediaType, msg: "unsupported content type"}
	}
	if err := sameAsQuery(id, queryVals, field); err != nil {
		return "", err
	}
	return id, nil
}

// kbIDFromMultipart parses the multipart form (files beyond multipartMemory
// go to temporary files, removed when the request ends) and reads field
// from its values. A file part with the field's name is refused. The query
// string counts too: Request.FormValue merges it with the form.
func kbIDFromMultipart(req *http.Request, field string, queryVals []string) (string, error) {
	if err := req.ParseMultipartForm(multipartMemory); err != nil {
		return "", badKBRequest("invalid multipart body")
	}
	form := req.MultipartForm
	for name := range form.File {
		if strings.EqualFold(name, field) || (field != KBFieldKBID && strings.EqualFold(name, KBFieldKBID)) {
			return "", badKBRequest("%s must be a form value", field)
		}
	}
	id, found, err := singleValue(form.Value, field)
	if err != nil {
		return "", err
	}
	if id != "" {
		return id, nil
	}
	for _, v := range queryVals {
		if found && v != "" {
			// FormValue would read the empty form value
			return "", badKBRequest("%s in the query string differs from the request body", field)
		}
		if v != "" {
			return v, nil // FormValue reads the query string
		}
	}
	return "", ErrKBMissing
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
		return "", ErrKBMissing
	}
	if kbIDCount == 1 && kbID != id {
		return "", badKBRequest("%s and %s differ", field, KBFieldKBID)
	}
	return id, nil
}
