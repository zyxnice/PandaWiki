package anydoc

import "testing"

func TestUploaderURL(t *testing.T) {
	got, err := UploaderURL("", "")
	if err != nil || got != defaultAPIUploaderURL {
		t.Errorf("default = %q, %v", got, err)
	}
	got, err = UploaderURL("http://panda-wiki-api:8000/api/v1/file/upload/anydoc", "a b&c")
	if err != nil || got != "http://panda-wiki-api:8000/api/v1/file/upload/anydoc?token=a+b%26c" {
		t.Errorf("with token = %q, %v", got, err)
	}
	if _, err := UploaderURL("http://[::1", "t"); err == nil {
		t.Error("expected parse error")
	}
}
