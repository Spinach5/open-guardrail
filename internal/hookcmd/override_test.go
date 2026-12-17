package hookcmd

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	contract "github.com/alibaba/open-guardrail/api/openapi"
	"github.com/alibaba/open-guardrail/internal/localapi"
)

type overrideFixture struct {
	record   Override
	issued   Issued
	denied   contract.PolicyRun
	audit    contract.PolicyRun
	failRead bool
}

func TestOverrideRequiresCurrentExactAuditedException(t *testing.T) {
	cases := []struct {
		name   string
		change func(*overrideFixture)
		allow  bool
		reads  int32
	}{
		{"valid", func(*overrideFixture) {}, true, 1},
		{"expired exception", func(f *overrideFixture) { f.record.ExpiresAt = 1 }, false, 0},
		{"different fingerprint", func(f *overrideFixture) { f.record.Fingerprint = "other" }, false, 0},
		{"different denied run", func(f *overrideFixture) { f.record.BlockedRunID = "other" }, false, 0},
		{"different server", func(f *overrideFixture) { f.record.Server = "http://127.0.0.1:1" }, false, 0},
		{"different repository", func(f *overrideFixture) { f.record.Repo = "/other" }, false, 0},
		{"different pack", func(f *overrideFixture) { f.record.PackName = "other" }, false, 0},
		{"unfinished denied run", func(f *overrideFixture) { f.denied.Status = "OPEN" }, false, 0},
		{"missing DENY", func(f *overrideFixture) { f.denied.Decision = nil }, false, 0},
		{"failed audit read", func(f *overrideFixture) { f.failRead = true }, false, 1},
		{"unfinished audit", func(f *overrideFixture) { f.audit.Status = "OPEN" }, false, 1},
		{"expired audit", func(f *overrideFixture) { value := int64(1); f.audit.DecisionExpiresAt = &value }, false, 1},
		{"missing audit decision", func(f *overrideFixture) { f.audit.Decision = nil }, false, 1},
		{"missing audit PASS", func(f *overrideFixture) { f.audit.Result = nil }, false, 1},
		{"different audit spec", func(f *overrideFixture) { f.audit.SpecDigest = "other" }, false, 1},
		{"different audit scene", func(f *overrideFixture) { f.audit.SceneKey = "other" }, false, 1},
		{"different frozen exception", func(f *overrideFixture) { f.audit.ChangeSet = json.RawMessage(`{"id":"other"}`) }, false, 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewUnstartedServer(nil)
			origin := "http://" + server.Listener.Addr().String()
			deny, allow := contract.Decision("DENY"), contract.Decision("ALLOW")
			pass, expiry := contract.RunResult("PASS"), time.Now().Unix()+200
			f := overrideFixture{
				record: Override{ID: "exception", BlockedRunID: "denied", AuditRunID: "audit", Server: origin,
					Repo: "/repo", PackName: "pack", Fingerprint: "fingerprint", ExpiresAt: expiry, Reason: "local manual confirmation"},
				issued: Issued{Repo: "/repo", PackName: "pack", Action: Action{Fingerprint: "fingerprint"}},
				denied: contract.PolicyRun{Id: "denied", Status: "FINISHED", Decision: &deny},
				audit: contract.PolicyRun{Id: "audit", Status: "FINISHED", SceneKey: auditPack().SceneKey(),
					SpecDigest: auditPack().SpecDigest, Result: &pass, Decision: &allow, DecisionExpiresAt: &expiry},
			}
			frozen := f.record
			frozen.AuditRunID = ""
			f.audit.ChangeSet, _ = json.Marshal(frozen)
			tc.change(&f)
			var reads atomic.Int32
			server.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				if strings.HasSuffix(r.URL.Path, "/capabilities") {
					_, _ = w.Write([]byte(`{"apiVersions":["v1alpha1"],"cli":{"minimumVersion":"0.1.0-alpha.0","maximumVersionExclusive":"0.2.0"},"features":[],"storage":{"supportLevel":"official-local","multiInstance":false}}`))
					return
				}
				if r.URL.Path != "/runtime/v1alpha1/runs/audit" {
					http.NotFound(w, r)
					return
				}
				reads.Add(1)
				if f.failRead {
					w.WriteHeader(http.StatusServiceUnavailable)
					return
				}
				_ = json.NewEncoder(w).Encode(f.audit)
			})
			server.Start()
			defer server.Close()
			client, err := localapi.New(t.Context(), origin)
			if err != nil {
				t.Fatal(err)
			}
			got := validOverride(t.Context(), client, Ledger{Overrides: []Override{f.record}}, f.issued, f.denied)
			if got != tc.allow || reads.Load() != tc.reads {
				t.Fatalf("override allowed=%v audit reads=%d; wanted %v/%d", got, reads.Load(), tc.allow, tc.reads)
			}
		})
	}
}
