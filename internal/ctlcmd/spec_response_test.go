package ctlcmd

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestCoreResponseLimit(t *testing.T) {
	for _, tc := range []struct {
		method, path string
		want         int64
	}{
		{"GET", "/api/v1alpha1/policy-revisions/rev", SpecResponseLimit},
		{"GET", "/api/v1alpha1/policies/p/draft", SpecResponseLimit},
		{"POST", "/api/v1alpha1/policies/p/revisions", SpecResponseLimit},
		{"GET", "/runtime/v1alpha1/runs/r/policy-revision", SpecResponseLimit},
		{"GET", "/api/v1alpha1/policies/p/revisions", 2 << 20},
		{"GET", "/runtime/v1alpha1/runs/r", 2 << 20},
	} {
		if got := CoreResponseLimit(tc.method, tc.path); got != tc.want {
			t.Errorf("%s %s: got %d, want %d", tc.method, tc.path, got, tc.want)
		}
	}
}

func TestPublicCoreEscapedSpecResponse(t *testing.T) {
	yaml := "#" + strings.Repeat("<", (1<<20)-1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]string{"yaml": yaml})
	}))
	defer server.Close()
	c := &publicCoreTransport{server: server.URL, compatible: true, workspace: "team"}
	for _, tc := range []struct{ method, path string }{
		{"POST", "/api/v1alpha1/scenes/test:initialize"},
		{"PUT", "/api/v1alpha1/policies/p/draft"},
		{"POST", "/api/v1alpha1/policies/p/draft:publish"},
		{"GET", "/runtime/v1alpha1/runs/r/policy-revision"},
	} {
		raw, err := c.request(context.Background(), tc.method, tc.path, nil, true, "")
		var response struct{ YAML string }
		if err != nil || json.Unmarshal(raw, &response) != nil || response.YAML != yaml {
			t.Fatalf("%s: expected complete Spec, got %d bytes, err=%v", tc.path, len(raw), err)
		}
	}
}
