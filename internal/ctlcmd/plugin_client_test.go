package ctlcmd

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	contract "github.com/alibaba/open-guardrail/api/openapi"
)

func TestPluginClientNegotiatesAnonymouslyAndPreservesResponseLimits(t *testing.T) {
	for _, version := range []string{"v1alpha1", "unsupported"} {
		t.Run(version, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("Authorization") != "" || r.Header.Get("X-Guardrail-CSRF") != "1" {
					t.Error("plugin bypassed the core anonymous negotiation or CSRF header")
				}
				w.Header().Set("Content-Type", "application/json")
				if strings.HasSuffix(r.URL.Path, "/capabilities") {
					_, _ = fmt.Fprintf(w, `{"apiVersions":[%q],"cli":{"minimumVersion":"0.1.0-alpha.0","maximumVersionExclusive":"0.2.0"},"features":[],"storage":{"supportLevel":"official-local","multiInstance":false}}`, version)
					return
				}
				_, _ = fmt.Fprintf(w, `{"version":%q}`, strings.Repeat("x", 2048))
			}))
			defer server.Close()
			client, err := NewPluginClient(t.Context(), server.URL, 1024)
			if version != "v1alpha1" {
				if commandExitCode(err) != exitCompatibility {
					t.Fatalf("unsupported API was accepted: %v", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if _, err := client.API().GetVersionWithResponse(context.Background()); err == nil {
				t.Fatal("plugin bypassed the core response limit")
			}
		})
	}
}

func TestPluginClientDoesNotTreatAcceptedAsCompleted(t *testing.T) {
	client := &PluginClient{client: &apiClient{maxResponseBytes: 1024}}
	result := &contract.GetVersionResponse{HTTPResponse: &http.Response{StatusCode: http.StatusAccepted}, Body: []byte(`{}`)}
	if err := client.Check(result, "create Run", true, 200, 201); err == nil {
		t.Fatal("asynchronous acceptance was treated as a completed mutation")
	}
	if err := client.Check(result, "accept asynchronous task", false, 202); err != nil {
		t.Fatal(err)
	}
}
