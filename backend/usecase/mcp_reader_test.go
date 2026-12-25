package usecase

import (
	"testing"

	"github.com/chaitin/panda-wiki/domain"
)

func TestServesHost(t *testing.T) {
	s := &domain.AccessSettings{BaseURL: "https://Base.example.com:8443/x", Hosts: []string{"wiki.example.com", "*.Team.example.com"}}
	for host, want := range map[string]bool{
		"wiki.example.com":        true,
		"WIKI.example.com:8080":   true,
		"base.example.com":        true,
		"a.team.example.com:443":  true,
		"a.b.team.example.com":    false,
		"team.example.com":        false,
		"xwiki.example.com":       false,
		"wiki.example.com.evil":   false,
		"example.com":             false,
		"":                        false,
		":443":                    false,
		"other.example.com":       false,
		"wiki.example.com@evil.x": false,
	} {
		if got := servesHost(s, host); got != want {
			t.Errorf("%q: %v, want %v", host, got, want)
		}
	}
	if !servesHost(&domain.AccessSettings{Hosts: []string{"*"}}, "10.0.0.1:80") || servesHost(&domain.AccessSettings{}, "") || servesHost(&domain.AccessSettings{}, "x") {
		t.Error("* takes every host, no setting none")
	}
	if !servesHost(&domain.AccessSettings{Hosts: []string{"10.0.0.1"}}, "10.0.0.1:80") {
		t.Error("an address")
	}
}
