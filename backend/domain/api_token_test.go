package domain

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/chaitin/panda-wiki/consts"
)

func TestStoredAPIToken(t *testing.T) {
	raw := APITokenPrefix + "abcdefghijklmnopqrstuvwxyz0123456789ABCDEFG"
	stored := StoredAPIToken(raw)
	if strings.Contains(stored, raw) || strings.Contains(stored, "abcdefgh") {
		t.Fatalf("the stored form contains the token: %s", stored)
	}
	// an older image takes a bearer with a dot for a login session: what is
	// in the database must not work as an unhashed token there
	if !strings.Contains(stored, ".") {
		t.Fatalf("stored form without a dot: %s", stored)
	}
	if len(stored) > 191 {
		t.Fatalf("stored form does not fit api_tokens.token: %d", len(stored))
	}
	if StoredAPIToken(raw) != stored || StoredAPIToken(raw+"x") == stored {
		t.Fatal("stored form does not identify the token")
	}
	if tail, legacy := APITokenTail(stored); tail != "DEFG" || legacy {
		t.Fatalf("tail %q, legacy %v", tail, legacy)
	}
	// tokens of older builds are stored as they are
	if s := StoredAPIToken("0123456789abcdef0123"); s != "0123456789abcdef0123" {
		t.Fatalf("legacy stored as %q", s)
	}
	if tail, legacy := APITokenTail("0123456789abcdef0123"); tail != "0123" || !legacy {
		t.Fatalf("legacy tail %q, legacy %v", tail, legacy)
	}
	if tail, _ := APITokenTail("short-secret"); tail != "" {
		t.Fatalf("short token shows %q", tail)
	}
	// never part of a response
	b, err := json.Marshal(APIToken{Token: stored})
	if err != nil || strings.Contains(string(b), "sha256") {
		t.Fatalf("marshalled with the stored form: %s %v", b, err)
	}
}

func TestEffectiveAPITokenPerm(t *testing.T) {
	const (
		null = consts.UserKBPermissionNull
		full = consts.UserKBPermissionFullControl
		doc  = consts.UserKBPermissionDocManage
		data = consts.UserKBPermissionDataOperate
	)
	for _, c := range []struct{ token, creator, want consts.UserKBPermission }{
		{full, full, full}, {doc, full, doc}, {data, full, data},
		{full, doc, doc}, {full, data, data}, // demoted with the creator
		{doc, doc, doc}, {data, data, data},
		{doc, data, null}, {data, doc, null}, // neither covers the other
		{full, null, null}, {doc, null, null}, {data, null, null},
		{null, full, null}, {"owner", full, null}, {full, "owner", null},
		{consts.UserKBPermissionNotNull, full, null}, {full, consts.UserKBPermissionNotNull, null},
	} {
		if got := EffectiveAPITokenPerm(c.token, c.creator); got != c.want {
			t.Errorf("token %q, creator %q: %q, want %q", c.token, c.creator, got, c.want)
		}
	}
}
