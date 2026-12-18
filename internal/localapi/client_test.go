package localapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestCurrentRevisionWithEscapedSpec(t *testing.T) {
	yaml := "#" + strings.Repeat(">", (1<<20)-1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1alpha1/meta/capabilities":
			w.Write([]byte(`{"apiVersions":["v1alpha1"],"cli":{"minimumVersion":"0.0.1","maximumVersionExclusive":"99.0.0"}}`))
		case "/api/v1alpha1/scenes/test":
			w.Write([]byte(`{"key":"test","defaultPolicyId":"pol"}`))
		case "/api/v1alpha1/policies/pol":
			w.Write([]byte(`{"id":"pol","activeRevisionId":"rev"}`))
		case "/api/v1alpha1/policy-revisions/rev":
			_ = json.NewEncoder(w).Encode(map[string]string{"id": "rev", "policyId": "pol", "status": "PUBLISHED", "digest": "digest", "yaml": yaml})
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()
	ctx := context.Background()
	client, err := New(ctx, server.URL)
	if err != nil {
		t.Fatal(err)
	}
	rev, err := client.CurrentRevision(ctx, "test")
	if err != nil || rev.Yaml != yaml {
		t.Fatalf("expected full revision, got %d YAML bytes, err=%v", len(rev.Yaml), err)
	}
}
