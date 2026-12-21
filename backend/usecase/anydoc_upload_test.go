package usecase

import (
	"context"
	"errors"
	"testing"

	"gorm.io/gorm"

	"github.com/chaitin/panda-wiki/domain"
)

type fakeKBLookup map[string]bool

func (f fakeKBLookup) GetKnowledgeBaseByID(_ context.Context, id string) (*domain.KnowledgeBase, error) {
	if f[id] {
		return &domain.KnowledgeBase{ID: id}, nil
	}
	return nil, gorm.ErrRecordNotFound
}

func TestValidateAnydocUploadPath(t *testing.T) {
	const kb = "3f2504e0-4f89-11d3-9a0c-0305e82c3301"
	const other = "6ba7b810-9dad-11d1-80b4-00c04fd430c8"
	u := &FileUsecase{kbRepo: fakeKBLookup{kb: true}}
	ctx := context.Background()

	got, err := u.ValidateAnydocUploadPath(ctx, "/"+kb+"/image/a.png")
	if err != nil || got != kb+"/image/a.png" {
		t.Fatalf("valid path: %q %v", got, err)
	}
	for _, p := range []string{
		"",
		kb + "/a.png",                    // must start with /
		"/" + kb,                         // no object under the kb
		"/" + kb + "/",                   // directory
		"/" + kb + "/../" + other + "/a", // traversal
		"/" + kb + "/./a.png",            // dot segment
		"/" + kb + "//a.png",             // empty segment
		"/not-a-uuid/a.png",              // kb id must be a uuid
		"/" + other + "/a.png",           // unknown kb
		"/static-file/" + kb + "/a.png",  // public prefix is not part of the key
		"/" + kb + "/a\x00.png",          // NUL
	} {
		if _, err := u.ValidateAnydocUploadPath(ctx, p); !errors.Is(err, ErrInvalidAnydocPath) {
			t.Errorf("path %q: err = %v, want ErrInvalidAnydocPath", p, err)
		}
	}
}
