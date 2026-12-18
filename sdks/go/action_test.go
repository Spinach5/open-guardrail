package guardrail_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"testing"
	"time"

	guardrail "github.com/alibaba/open-guardrail/sdks/go"
	"github.com/alibaba/open-guardrail/sdks/go/openapi"
)

func TestCheckActionUsesFreshScopedPOST(t *testing.T) {
	client, err := guardrail.NewClient("https://guardrail.test", guardrail.WithWorkspace("workspace-1"), guardrail.WithProject("project-1"), guardrail.WithHTTPClient(&http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.Method != "POST" || r.URL.Path != "/runtime/v1alpha1/workspaces/workspace-1/actions:check" || r.URL.Query().Get("projectId") != "project-1" || r.Header.Get("X-Guardrail-CSRF") != "1" || r.Header.Get("Idempotency-Key") != "" {
			t.Fatalf("unexpected request: %s %s %v", r.Method, r.URL, r.Header)
		}
		var body guardrail.CheckActionRequest
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.BusinessID != "release" {
			t.Fatalf("body: %+v %v", body, err)
		}
		return jsonResp(200, map[string]any{"outcome": "NOT_ENABLED", "replayed": false}), nil
	})}))
	if err != nil {
		t.Fatal(err)
	}
	out, err := client.CheckAction(context.Background(), guardrail.CheckActionRequest{SceneKey: "deploy", Resources: []openapi.ResourceReference{{Kind: "app", Id: "7"}}, BusinessID: "release", ChangeSet: json.RawMessage(`{}`)}, nil)
	if err != nil || !out.IsNotEnabled() || out.Run != nil || out.IsAllowed() || out.HasCredential() {
		t.Fatalf("result: %+v %v", out, err)
	}
}

func TestCheckActionRejectsUnknownOrInconsistentOutcomes(t *testing.T) {
	for _, body := range []map[string]any{
		{"outcome": "FUTURE_ALLOW", "replayed": false},
		{"outcome": "ALLOW", "replayed": true},
		{"outcome": "NOT_ENABLED", "replayed": false, "run": map[string]any{"id": "unexpected"}},
	} {
		client, err := guardrail.NewClient("https://guardrail.test", guardrail.WithHTTPClient(&http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) { return jsonResp(200, body), nil })}))
		if err != nil {
			t.Fatal(err)
		}
		if out, err := client.CheckAction(context.Background(), guardrail.CheckActionRequest{SceneKey: "deploy", BusinessID: "release"}, nil); err == nil || out != nil {
			t.Fatalf("accepted inconsistent action outcome: %+v %v", out, err)
		}
	}
}

func TestCheckActionExpiryBoundaries(t *testing.T) {
	pending := allowedRun()
	pending.Status = openapi.PolicyRunStatusOPEN
	pending.Result, pending.Decision, pending.DecisionExpiresAt = nil, nil, nil
	// A server clock behind the client's can produce an OPEN deadline that
	// looks expired locally. NEED_EVIDENCE must remain a blocking result.
	pending.DeadlineAt = 100
	missingDeadline := pending
	missingDeadline.DeadlineAt = 0
	expired := allowedRun()
	expiry := int64(1)
	expired.DecisionExpiresAt = &expiry
	for _, test := range []struct {
		name, outcome string
		run           openapi.PolicyRun
		wantError     bool
	}{
		{"pending-server-clock-behind", "NEED_EVIDENCE", pending, false},
		{"new-pending", "NEED_EVIDENCE", pending, false},
		{"shorter-credential-ttl", "NEED_EVIDENCE", pending, false},
		{"credential-past-deadline", "NEED_EVIDENCE", pending, true},
		{"credential-zero-expiry", "NEED_EVIDENCE", pending, true},
		{"terminal-with-revision", "ALLOW", allowedRun(), false},
		{"terminal-with-wrong-revision", "ALLOW", allowedRun(), true},
		{"pending-missing-deadline", "NEED_EVIDENCE", missingDeadline, true},
		{"expired-allow", "ALLOW", expired, true},
		{"valid-allow", "ALLOW", allowedRun(), false},
		{"allow-with-url", "ALLOW", allowedRun(), true},
		{"replay-with-credential", "NEED_EVIDENCE", pending, true},
		{"valid-deny", "DENY", allowedRun(), false},
		{"wrong-business", "ALLOW", allowedRun(), true},
	} {
		t.Run(test.name, func(t *testing.T) {
			businessID := "release"
			if test.name == "wrong-business" {
				businessID = "other"
			}
			test.run.BusinessId = &businessID
			body := map[string]any{
				"outcome": test.outcome, "replayed": true, "run": test.run,
			}
			switch test.name {
			case "valid-deny":
				result, decision, id := openapi.BLOCKED, openapi.DENY, "sub-1"
				test.run.Result, test.run.Decision, test.run.FinalSubmissionId = &result, &decision, &id
				body["run"] = test.run
				body["finalSubmission"] = map[string]any{"id": id, "runId": test.run.Id}
			case "allow-with-url":
				body["submissionUrl"] = "/unexpected"
			case "replay-with-credential":
				body["submissionCredential"] = map[string]any{"runId": test.run.Id, "token": "unexpected", "expiresAt": test.run.DeadlineAt}
			}
			if test.outcome == "NEED_EVIDENCE" {
				body["policyRevision"] = map[string]any{"id": test.run.PolicyRevisionId, "policyId": test.run.PolicyId, "status": "PUBLISHED"}
				body["submissionUrl"] = "/runtime/v1alpha1/runs/run-1/submissions"
			}
			if test.name == "new-pending" || test.name == "shorter-credential-ttl" || test.name == "credential-past-deadline" || test.name == "credential-zero-expiry" {
				body["replayed"] = false
				body["submissionCredential"] = map[string]any{"runId": test.run.Id, "token": "test-credential", "expiresAt": test.run.DeadlineAt}
			}
			if test.name == "shorter-credential-ttl" {
				body["submissionCredential"].(map[string]any)["expiresAt"] = int64(1)
			}
			if test.name == "credential-past-deadline" {
				body["submissionCredential"].(map[string]any)["expiresAt"] = test.run.DeadlineAt + 1
			}
			if test.name == "credential-zero-expiry" {
				body["submissionCredential"].(map[string]any)["expiresAt"] = int64(0)
			}
			if test.name == "terminal-with-revision" || test.name == "terminal-with-wrong-revision" {
				id := test.run.PolicyRevisionId
				if test.name == "terminal-with-wrong-revision" {
					id = "other-revision"
				}
				body["policyRevision"] = map[string]any{"id": id, "policyId": test.run.PolicyId, "status": "PUBLISHED"}
			}
			client, err := guardrail.NewClient("https://guardrail.test", guardrail.WithHTTPClient(&http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) { return jsonResp(200, body), nil })}))
			if err != nil {
				t.Fatal(err)
			}
			out, err := client.CheckAction(context.Background(), guardrail.CheckActionRequest{SceneKey: "deploy", BusinessID: "release"}, nil)
			if (err != nil) != test.wantError {
				t.Fatalf("expiry boundary: %+v %v", out, err)
			}
			if !test.wantError && (out == nil || string(out.Outcome) != test.outcome) {
				t.Fatalf("lost pending result: %+v", out)
			}
			if !test.wantError {
				if out.IsDenied() != (test.outcome == "DENY") || out.NeedsEvidence() != (test.outcome == "NEED_EVIDENCE") ||
					out.IsAllowed() != (test.outcome == "ALLOW") || out.HasCredential() != (body["submissionCredential"] != nil) || out.IsNotEnabled() {
					t.Fatalf("incorrect helpers for %s", test.outcome)
				}
				if test.name == "valid-allow" {
					*out.Run.DecisionExpiresAt = time.Now().Unix()
					if out.IsAllowed() {
						t.Fatal("allowed at expiry")
					}
				}
			}
			if test.name == "expired-allow" {
				var denied *guardrail.DeniedError
				if !errors.As(err, &denied) || out != nil {
					t.Fatalf("expired execution decision not denied: %+v %v", out, err)
				}
			}
		})
	}
}

func TestCheckActionInput(t *testing.T) {
	for _, tc := range []struct {
		scene, business string
		change          any
		want            string
		invalid         bool
	}{
		{" ", "release", nil, "", true},
		{"deploy", "", nil, "", true},
		{"deploy", "release", nil, "", false},
		{"deploy", "release", []byte{}, "{}", false},
		{"deploy", "release", json.RawMessage(""), "{}", false},
		{"deploy", "release", json.RawMessage("  \n"), "{}", false},
		{"deploy", "release", []byte(`{"id":1}`), `{"id":1}`, false},
		{"deploy", "release", json.RawMessage(" \n{}\t"), "{}", false},
		{"deploy", "release", map[string]int{"id": 1}, `{"id":1}`, false},
		{"deploy", "release", []byte("{"), "", true},
		{"deploy", "release", json.RawMessage("bad"), "", true},
	} {
		client, err := guardrail.NewClient("https://guardrail.test", guardrail.WithHTTPClient(&http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			var body map[string]json.RawMessage
			if tc.invalid || json.NewDecoder(r.Body).Decode(&body) != nil || string(body["changeSet"]) != tc.want {
				t.Fatalf("unexpected request for %+v: %s", tc, body["changeSet"])
			}
			return jsonResp(200, map[string]any{"outcome": "NOT_ENABLED"}), nil
		})}))
		if err != nil {
			t.Fatal(err)
		}
		_, err = client.CheckAction(context.Background(), guardrail.CheckActionRequest{SceneKey: tc.scene, BusinessID: tc.business, ChangeSet: tc.change}, nil)
		if (err != nil) != tc.invalid {
			t.Fatalf("input %+v: %v", tc, err)
		}
	}
}

func TestChangeSetRequiresObject(t *testing.T) {
	client, err := guardrail.NewClient("https://guardrail.test", guardrail.WithHTTPClient(&http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		t.Fatal("non-object changeSet reached the transport")
		return nil, nil
	})}))
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	for _, change := range []any{json.RawMessage("123"), []byte(" [1,2]"), json.RawMessage("null"), true, "text", []int{1}, map[string]int(nil)} {
		req := guardrail.CheckActionRequest{SceneKey: "deploy", BusinessID: "release", ChangeSet: change}
		if _, err := client.CheckAction(ctx, req, nil); err == nil {
			t.Errorf("CheckAction accepted %T", change)
		}
		if _, err := client.StartRun(ctx, "deploy", change, nil); err == nil {
			t.Errorf("StartRun accepted %T", change)
		}
	}
}

func TestCheckActionRetries(t *testing.T) {
	for _, tc := range []struct {
		status, retries, attempts int
	}{
		{503, 0, 1}, {400, 2, 1}, {429, 1, 2}, {502, 1, 2}, {503, 2, 3}, {504, 1, 2}, {0, 1, 2},
	} {
		calls := 0
		hc := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			calls++
			if r.Header.Get("Idempotency-Key") != "" {
				t.Fatal("unexpected idempotency key")
			}
			if tc.status == 0 {
				if calls == 1 {
					return nil, errors.New("connection reset")
				}
				return jsonResp(200, map[string]any{"outcome": "NOT_ENABLED"}), nil
			}
			return jsonResp(tc.status, map[string]any{}), nil
		})}
		client, err := guardrail.NewClient("https://guardrail.test", guardrail.WithHTTPClient(hc), guardrail.WithMaxRetries(tc.retries), guardrail.WithRetryBaseDelay(time.Millisecond))
		if err != nil {
			t.Fatal(err)
		}
		out, err := client.CheckAction(context.Background(), guardrail.CheckActionRequest{SceneKey: "deploy", BusinessID: "release"}, &guardrail.RequestOptions{IdempotencyKey: "ignored"})
		if calls != tc.attempts || (err == nil) != (tc.status == 0) || (err == nil && !out.IsNotEnabled()) {
			t.Fatalf("%+v: calls=%d err=%v", tc, calls, err)
		}
	}
}

func TestTimeoutOptionOrder(t *testing.T) {
	hc := &http.Client{Timeout: time.Minute, Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		deadline, ok := r.Context().Deadline()
		if !ok || time.Until(deadline) > 5*time.Second {
			t.Fatal("explicit timeout ignored")
		}
		return jsonResp(200, map[string]any{"outcome": "NOT_ENABLED"}), nil
	})}
	timeout, custom := guardrail.WithTimeout(5*time.Second), guardrail.WithHTTPClient(hc)
	for _, opts := range [][]guardrail.Option{{timeout, custom}, {custom, timeout}} {
		client, err := guardrail.NewClient("https://guardrail.test", opts...)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := client.CheckAction(context.Background(), guardrail.CheckActionRequest{SceneKey: "deploy", BusinessID: "release"}, nil); err != nil {
			t.Fatal(err)
		}
		if hc.Timeout != time.Minute {
			t.Fatal("caller HTTP client mutated")
		}
	}
}
