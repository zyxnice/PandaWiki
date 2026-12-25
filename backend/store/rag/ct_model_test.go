package rag

import (
	"bytes"
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/chaitin/panda-wiki/domain"
	"github.com/chaitin/panda-wiki/log"
	raglite "github.com/chaitin/raglite-go-sdk"
)

func TestGetDefaultEmbeddingModel(t *testing.T) {
	for _, tc := range []struct {
		name, body    string
		fail, missing bool
	}{
		{"select default using model name", `{"models":[{"model_type":"embedding","model_name":"historical","is_default":false},{"model_type":"chat","is_default":true},{"name":"display label","model_name":"bge-m3","model_type":"embedding","provider":"BaiZhiCloud","is_default":true,"config":{"api_base":"https://example.com/v1","api_version":"v2"}}]}`, false, false},
		{"no default", `{"models":[{"model_type":"embedding","is_default":false}]}`, false, true},
		{"failure", `{}`, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Query().Get("model_type") != "embedding" {
					t.Errorf("missing embedding filter: %s", r.URL)
				}
				w.Header().Set("Content-Type", "application/json")
				if tc.fail {
					w.WriteHeader(http.StatusInternalServerError)
					_, _ = w.Write([]byte(`{"code":500,"message":"failure"}`))
					return
				}
				_, _ = w.Write([]byte(`{"success":true,"data":` + tc.body + `}`))
			}))
			defer server.Close()
			client, err := raglite.NewClient(server.URL)
			if err != nil {
				t.Fatal(err)
			}
			s := &CTRAG{client: client}
			m, err := s.GetDefaultEmbeddingModel(context.Background())
			if tc.fail {
				if err == nil {
					t.Fatal("expected error")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if tc.missing {
				if m != nil {
					t.Fatal("non-default model selected")
				}
				return
			}
			if m == nil || m.Model != "bge-m3" || m.Provider != domain.ModelProviderBrandBaiZhiCloud || m.BaseURL != "https://example.com/v1" || m.APIVersion != "v2" {
				t.Fatalf("unexpected model: %+v", m)
			}
		})
	}
}

// What was searched for is logged for debugging only.
func TestQueryRecordsLog(t *testing.T) {
	const query = "机密词"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"success":true,"data":{"query":"` + query + `","results":[]}}`))
	}))
	defer server.Close()
	client, err := raglite.NewClient(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	var logs bytes.Buffer
	s := &CTRAG{client: client, logger: &log.Logger{Logger: slog.New(slog.NewTextHandler(&logs, nil))}}
	if q, _, err := s.QueryRecords(context.Background(), &QueryRecordsRequest{DatasetID: "ds", Query: query}); err != nil || q != query {
		t.Fatalf("%q %v", q, err)
	}
	if !strings.Contains(logs.String(), "retrieve chunks result") || strings.Contains(logs.String(), query) {
		t.Errorf("logged: %s", &logs)
	}
}
