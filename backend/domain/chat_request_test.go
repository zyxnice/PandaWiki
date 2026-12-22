package domain

import (
	"encoding/json"
	"testing"
)

// The asker's identity comes from the share session, not from the body.
func TestChatRagOnlyRequestIgnoresBodyIdentity(t *testing.T) {
	var req ChatRagOnlyRequest
	if err := json.Unmarshal([]byte(`{"message":"q","app_type":1,"user_info":{"auth_user_id":7}}`), &req); err != nil {
		t.Fatal(err)
	}
	if req.UserInfo.AuthUserID != 0 || req.Message != "q" {
		t.Fatalf("request %+v", req)
	}
}
