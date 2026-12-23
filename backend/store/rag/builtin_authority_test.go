package rag

import (
	"testing"

	"github.com/chaitin/panda-wiki/consts"
)

// Who may ask about a published document, as the retrieval's final check
// reads it: open is everyone, partial the granted groups (none: nobody),
// anything else (closed, empty, unknown) nobody.
func TestAnswerableACL(t *testing.T) {
	if acl := answerableACL(consts.NodeAccessPermOpen, nil); !acl.Open {
		t.Errorf("open: %+v", acl)
	}
	if acl := answerableACL(consts.NodeAccessPermPartial, []int{3}); acl.Open || len(acl.Groups) != 1 || acl.Groups[0] != 3 {
		t.Errorf("partial: %+v", acl)
	}
	for _, perm := range []consts.NodeAccessPerm{consts.NodeAccessPermPartial, consts.NodeAccessPermClosed, "", "inherit"} {
		acl := answerableACL(perm, nil)
		if acl.Open || acl.Groups == nil || len(acl.Groups) != 0 {
			t.Errorf("%q: %+v, want nobody", perm, acl)
		}
	}
}
