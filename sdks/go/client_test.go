package guardrail_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	guardrail "github.com/alibaba/open-guardrail/sdks/go"
	"github.com/alibaba/open-guardrail/sdks/go/openapi"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func jsonResp(status int, body any) *http.Response {
	b, _ := json.Marshal(body)
	h := make(http.Header)
	h.Set("Content-Type", "application/json")
	h.Set("X-Trace-ID", "0123456789abcdef0123456789abcdef")
	return &http.Response{
		StatusCode: status,
		Header:     h,
		Body:       io.NopCloser(bytes.NewReader(b)),
	}
}

func TestClientWorkspaceRoutingAndScopeDerivation(t *testing.T) {
	var paths []string
	var queries []string
	var csrfVals []string
	var idempVals []string
	var authVals []string

	hc := &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			paths = append(paths, r.URL.Path)
			queries = append(queries, r.URL.RawQuery)
			csrfVals = append(csrfVals, r.Header.Get("X-Guardrail-CSRF"))
			idempVals = append(idempVals, r.Header.Get("Idempotency-Key"))
			authVals = append(authVals, r.Header.Get("Authorization"))

			switch r.URL.Path {
			case "/runtime/v1alpha1/workspaces/ws-1/runs":
				return jsonResp(http.StatusCreated, map[string]any{
					"run": map[string]any{
						"id": "run-1", "sceneKey": "deploy", "policyId": "pol-1", "policyRevisionId": "rev-1",
						"specDigest": "sha256:abc", "status": "OPEN", "changeSet": map[string]any{"app": "checkout"},
						"changeSetDigest": "sha256:def", "runTtlSeconds": 900, "deadlineAt": 2000,
						"latestSubmissionNo": 0, "createdAt": 1000,
					},
					"submissionCredential": map[string]any{
						"runId": "run-1", "token": "sub-tok-1", "expiresAt": 2000,
					},
				}), nil
			case "/runtime/v1alpha1/workspaces/ws-1/runs/run-1/submissions":
				return jsonResp(http.StatusCreated, map[string]any{
					"id": "sub-1", "runId": "run-1", "submissionNo": 1, "baseSubmissionNo": 0,
					"verdict": "PASS", "summary": "all good", "finishRun": true, "createdAt": 1005,
				}), nil
			case "/runtime/v1alpha1/workspaces/ws-1/runs/run-1":
				return jsonResp(http.StatusOK, map[string]any{
					"id": "run-1", "sceneKey": "deploy", "policyId": "pol-1", "policyRevisionId": "rev-1",
					"specDigest": "sha256:abc", "status": "FINISHED", "changeSet": map[string]any{"app": "checkout"},
					"changeSetDigest": "sha256:def", "runTtlSeconds": 900, "deadlineAt": 2000,
					"latestSubmissionNo": 1, "createdAt": 1000, "result": "PASS", "decision": "ALLOW", "decisionExpiresAt": time.Now().Add(time.Minute).Unix(),
				}), nil
			case "/api/v1alpha1/workspaces/ws-2/scenes":
				return jsonResp(http.StatusOK, []any{}), nil
			default:
				return jsonResp(http.StatusNotFound, map[string]any{
					"code": "NOT_FOUND", "message": "not found", "traceId": "0123456789abcdef0123456789abcdef",
				}), nil
			}
		}),
	}

	base, err := guardrail.NewClient("https://guardrail.test", guardrail.WithHTTPClient(hc))
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	client := base.WithScope("ws-1", "proj-a")
	other := base.WithScope("ws-2", "proj-b")

	ctx := context.Background()
	handle, err := client.StartRun(ctx, "deploy", map[string]any{"app": "checkout"}, nil)
	if err != nil {
		t.Fatalf("StartRun: %v", err)
	}
	run, err := handle.SubmitFinal(ctx, openapi.PASS, "all good", []openapi.SnapshotCheck{
		{
			CheckId: "batch-health",
			Verdict: openapi.PASS,
			Summary: "healthy",
			Evidence: []openapi.SnapshotEvidence{
				{
					RequirementId: "metrics",
					ObservedAt:    time.Date(2026, 12, 2, 8, 0, 0, 0, time.UTC),
					QuerySummary:  "error_rate",
					ResultSummary: "0.01%",
				},
			},
		},
	}, nil)
	if err != nil {
		t.Fatalf("SubmitFinal: %v", err)
	}
	if err := handle.EnsureAllowed(); err != nil {
		t.Fatalf("EnsureAllowed: %v", err)
	}
	if run.Decision == nil || *run.Decision != openapi.ALLOW {
		t.Fatalf("expected ALLOW, got %+v", run.Decision)
	}

	if _, err := other.ListScenes(ctx); err != nil {
		t.Fatalf("other.ListScenes: %v", err)
	}

	if paths[0] != "/runtime/v1alpha1/workspaces/ws-1/runs" || queries[0] != "projectId=proj-a" {
		t.Fatalf("unexpected create run target: path=%s query=%s", paths[0], queries[0])
	}
	if csrfVals[0] != "1" || !strings.HasPrefix(idempVals[0], "og-") {
		t.Fatalf("expected CSRF=1 and auto Idempotency-Key, got csrf=%q idemp=%q", csrfVals[0], idempVals[0])
	}
	if authVals[1] != "Bearer sub-tok-1" {
		t.Fatalf("expected submission bearer token, got %q", authVals[1])
	}
	if paths[3] != "/api/v1alpha1/workspaces/ws-2/scenes" || queries[3] != "projectId=proj-b" {
		t.Fatalf("unexpected derived scope target: path=%s query=%s", paths[3], queries[3])
	}

	_, err = client.GetScene(ctx, "missing")
	if !guardrail.IsAPIError(err, "NOT_FOUND") {
		t.Fatalf("expected NOT_FOUND APIError, got %v", err)
	}
	var apiErr *guardrail.APIError
	if !errors.As(err, &apiErr) || apiErr.TraceID != "0123456789abcdef0123456789abcdef" {
		t.Fatalf("expected traceId on APIError, got %+v", apiErr)
	}
}

func TestClientIdempotentReplayAndGetOpenAPI(t *testing.T) {
	hc := &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			if r.URL.Path == "/openapi.yaml" {
				h := make(http.Header)
				h.Set("Content-Type", "application/yaml")
				h.Set("X-Trace-ID", "0123456789abcdef0123456789abcdef")
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     h,
					Body:       io.NopCloser(strings.NewReader("openapi: 3.0.3\n")),
				}, nil
			}
			// Simulate 200 OK idempotent replay on CreateRun (no submissionCredential reissued).
			return jsonResp(http.StatusOK, map[string]any{
				"id": "run-replayed", "sceneKey": "deploy", "policyId": "pol-1", "policyRevisionId": "rev-1",
				"specDigest": "sha256:abc", "status": "OPEN", "changeSet": map[string]any{},
				"changeSetDigest": "sha256:def", "runTtlSeconds": 900, "deadlineAt": 2000,
				"latestSubmissionNo": 0, "createdAt": 1000,
			}), nil
		}),
	}

	client, err := guardrail.NewClient("https://guardrail.test", guardrail.WithHTTPClient(hc), guardrail.WithWorkspace("ws-1"))
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	ctx := context.Background()

	spec, err := client.GetOpenAPI(ctx)
	if err != nil || !strings.Contains(spec, "openapi: 3.0.3") {
		t.Fatalf("GetOpenAPI: spec=%q err=%v", spec, err)
	}

	res, err := client.CreateRun(ctx, openapi.CreatePolicyRunRequest{
		SceneKey:  "deploy",
		ChangeSet: json.RawMessage(`{}`),
	}, &guardrail.RequestOptions{IdempotencyKey: "fixed-key-1"})
	if err != nil {
		t.Fatalf("CreateRun replay: %v", err)
	}
	if !res.Replayed || res.SubmissionCredential != nil || res.Run.Id != "run-replayed" {
		t.Fatalf("unexpected replay result: %+v", res)
	}
}

func TestClientSafeRetryPreservesIdempotencyKey(t *testing.T) {
	var attempts atomic.Int32
	var seenKeys []string

	hc := &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			seenKeys = append(seenKeys, r.Header.Get("Idempotency-Key"))
			if attempts.Add(1) < 3 {
				return jsonResp(http.StatusServiceUnavailable, map[string]any{
					"code": "RUN_UNAVAILABLE", "message": "temporary", "traceId": "0123456789abcdef0123456789abcdef",
				}), nil
			}
			return jsonResp(http.StatusCreated, map[string]any{
				"run": map[string]any{
					"id": "run-retried", "sceneKey": "deploy", "policyId": "pol-1", "policyRevisionId": "rev-1",
					"specDigest": "sha256:abc", "status": "OPEN", "changeSet": map[string]any{},
					"changeSetDigest": "sha256:def", "runTtlSeconds": 900, "deadlineAt": 2000,
					"latestSubmissionNo": 0, "createdAt": 1000,
				},
				"submissionCredential": map[string]any{
					"runId": "run-retried", "token": "tok-r", "expiresAt": 2000,
				},
			}), nil
		}),
	}

	client, err := guardrail.NewClient(
		"https://guardrail.test",
		guardrail.WithHTTPClient(hc),
		guardrail.WithMaxRetries(2),
		guardrail.WithRetryBaseDelay(time.Millisecond),
	)
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}

	res, err := client.CreateRun(context.Background(), openapi.CreatePolicyRunRequest{
		SceneKey:  "deploy",
		ChangeSet: json.RawMessage(`{}`),
	}, nil)
	if err != nil {
		t.Fatalf("CreateRun with retry: %v", err)
	}
	if res.Run.Id != "run-retried" {
		t.Fatalf("unexpected run id: %s", res.Run.Id)
	}
	if len(seenKeys) != 3 || seenKeys[0] == "" || seenKeys[0] != seenKeys[1] || seenKeys[1] != seenKeys[2] {
		t.Fatalf("expected identical Idempotency-Key across 3 attempts, got %v", seenKeys)
	}
}

func TestLiveServerE2E(t *testing.T) {
	baseURL := os.Getenv("OPEN_GUARDRAIL_TEST_URL")
	if baseURL == "" {
		t.Skip("set OPEN_GUARDRAIL_TEST_URL to run live E2E test")
	}
	ctx := context.Background()
	client, err := guardrail.NewClient(baseURL)
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}

	// 1) Health, Meta & OpenAPI
	live, err := client.Liveness(ctx)
	if err != nil || live.Status != openapi.Alive {
		t.Fatalf("Liveness: live=%+v err=%v", live, err)
	}
	ready, err := client.Readiness(ctx)
	if err != nil || ready.Status != openapi.Ready {
		t.Fatalf("Readiness: ready=%+v err=%v", ready, err)
	}
	if _, err := client.Version(ctx); err != nil {
		t.Fatalf("Version: %v", err)
	}
	if _, err := client.Capabilities(ctx); err != nil {
		t.Fatalf("Capabilities: %v", err)
	}
	specText, err := client.GetOpenAPI(ctx)
	if err != nil || !strings.Contains(specText, "openapi:") {
		t.Fatalf("GetOpenAPI: len=%d err=%v", len(specText), err)
	}
	if _, err := client.ListWorkspaces(ctx); err != nil && !guardrail.IsAPIError(err, "WORKSPACES_NOT_CONFIGURED") {
		t.Fatalf("ListWorkspaces: %v", err)
	}

	specYAML := `apiVersion: guardrail.open/v1alpha1
kind: GuardrailSpec
metadata:
  name: sdk-go-spec
spec:
  description: Go SDK E2E test spec.
  instructions: Verify service health before proceeding.
  validForSeconds: 600
  checks:
    - id: health-check
      displayName: Service Health
      description: Check error rate.
      instructions: Query error rate for the target service.
      criteria:
        pass: Error rate is below 1 percent.
        block: Error rate is at or above 1 percent.
        unknown: Metrics unavailable.
      evidenceRequirements:
        - id: metrics
          description: Error rate metric snapshot.
          appliesToVerdicts: [PASS, BLOCKED, UNKNOWN]
`
	// 2) Scene & Policy Draft/Publish/Binding lifecycle
	initRes, err := client.InitializeScene(ctx, "sdk-go-scene", openapi.InitializeSceneRequest{
		Name:              "Go SDK Scene",
		DefaultPolicyName: "Go SDK Policy",
		Yaml:              specYAML,
	}, nil)
	if err != nil {
		t.Fatalf("InitializeScene: %v", err)
	}
	if initRes.Scene.Key != "sdk-go-scene" {
		t.Fatalf("unexpected scene key: %s", initRes.Scene.Key)
	}
	if _, err := client.GetScene(ctx, "sdk-go-scene"); err != nil {
		t.Fatalf("GetScene: %v", err)
	}
	if _, err := client.SavePolicyDraft(ctx, initRes.Policy.Id, openapi.PolicyDraftRequest{Yaml: specYAML}); err != nil {
		t.Fatalf("SavePolicyDraft: %v", err)
	}
	if _, err := client.GetPolicyDraft(ctx, initRes.Policy.Id); err != nil {
		t.Fatalf("GetPolicyDraft: %v", err)
	}
	rev2, err := client.PublishPolicyDraft(ctx, initRes.Policy.Id, openapi.PolicyDraftRequest{Yaml: specYAML}, nil)
	if err != nil {
		t.Fatalf("PublishPolicyDraft: %v", err)
	}
	if _, err := client.ActivatePolicyRevision(ctx, initRes.Policy.Id, openapi.ActivatePolicyRevisionRequest{
		PolicyRevisionId:         rev2.Id,
		ExpectedActiveRevisionId: initRes.Policy.ActiveRevisionId,
	}); err != nil {
		t.Fatalf("ActivatePolicyRevision: %v", err)
	}
	if _, err := client.PutBinding(ctx, "sdk-go-scene", "service", "checkout", openapi.PutBindingRequest{
		PolicyId: initRes.Policy.Id,
	}, nil); err != nil {
		t.Fatalf("PutBinding: %v", err)
	}
	if err := client.DeleteBinding(ctx, "sdk-go-scene", "service", "checkout"); err != nil {
		t.Fatalf("DeleteBinding: %v", err)
	}

	// 3) ALLOW flow with credential rotation + intermediate + final submission
	handle, err := client.StartRun(ctx, "sdk-go-scene", map[string]any{"service": "checkout", "batch": 1}, nil)
	if err != nil {
		t.Fatalf("StartRun(allow): %v", err)
	}
	if _, err := handle.RotateCredential(ctx); err != nil {
		t.Fatalf("RotateCredential: %v", err)
	}
	if _, err := handle.SubmitIntermediate(ctx, openapi.UNKNOWN, "Collecting metrics", []openapi.SnapshotCheck{
		{
			CheckId: "health-check",
			Verdict: openapi.UNKNOWN,
			Summary: "Pending final metric window",
			Evidence: []openapi.SnapshotEvidence{
				{
					RequirementId: "metrics",
					ObservedAt:    time.Date(2026, 12, 2, 7, 59, 0, 0, time.UTC),
					QuerySummary:  "initial probe",
					ResultSummary: "in progress",
				},
			},
		},
	}, nil); err != nil {
		t.Fatalf("SubmitIntermediate: %v", err)
	}
	run, err := handle.SubmitFinal(ctx, openapi.PASS, "Metrics healthy", []openapi.SnapshotCheck{
		{
			CheckId: "health-check",
			Verdict: openapi.PASS,
			Summary: "Error rate 0.05%",
			Evidence: []openapi.SnapshotEvidence{
				{
					RequirementId: "metrics",
					ObservedAt:    time.Date(2026, 12, 2, 8, 0, 0, 0, time.UTC),
					QuerySummary:  "sum(errors)/sum(requests) over 5m",
					ResultSummary: "0.05% across 4 pods",
				},
			},
		},
	}, nil)
	if err != nil {
		t.Fatalf("SubmitFinal(allow): %v", err)
	}
	if err := handle.EnsureAllowed(); err != nil {
		t.Fatalf("EnsureAllowed: %v", err)
	}
	if run.Decision == nil || *run.Decision != openapi.ALLOW {
		t.Fatalf("expected ALLOW, got %+v", run.Decision)
	}
	if _, err := handle.GetPolicyRevision(ctx); err != nil {
		t.Fatalf("GetPolicyRevision: %v", err)
	}
	if subs, err := handle.ListSubmissions(ctx, 10, 0); err != nil || len(subs.Items) != 2 {
		t.Fatalf("ListSubmissions: subs=%+v err=%v", subs, err)
	}
	if report, err := handle.GetReport(ctx); err != nil || report.Run.Id != handle.ID() {
		t.Fatalf("GetReport: report=%+v err=%v", report, err)
	}

	// 4) DENY flow
	denyHandle, err := client.StartRun(ctx, "sdk-go-scene", map[string]any{"service": "checkout", "batch": 2}, nil)
	if err != nil {
		t.Fatalf("StartRun(deny): %v", err)
	}
	_, err = denyHandle.SubmitFinal(ctx, openapi.BLOCKED, "Error rate spiked", []openapi.SnapshotCheck{
		{
			CheckId: "health-check",
			Verdict: openapi.BLOCKED,
			Summary: "Error rate 5.2%",
			Evidence: []openapi.SnapshotEvidence{
				{
					RequirementId: "metrics",
					ObservedAt:    time.Date(2026, 12, 2, 8, 5, 0, 0, time.UTC),
					QuerySummary:  "sum(errors)/sum(requests) over 5m",
					ResultSummary: "5.2% across 4 pods",
				},
			},
		},
	}, nil)
	if err != nil {
		t.Fatalf("SubmitFinal(deny): %v", err)
	}
	var deniedErr *guardrail.DeniedError
	if err := denyHandle.EnsureAllowed(); !errors.As(err, &deniedErr) {
		t.Fatalf("expected DeniedError, got %v", err)
	}

	// 5) Audit & Error TraceID
	if audit, err := client.ListAuditEvents(ctx, &guardrail.AuditFilter{Limit: 10}); err != nil || len(audit.Items) == 0 {
		t.Fatalf("ListAuditEvents: audit=%+v err=%v", audit, err)
	}
	_, err = client.GetScene(ctx, "does-not-exist-go")
	if !guardrail.IsAPIError(err, "NOT_FOUND") {
		t.Fatalf("expected NOT_FOUND, got %v", err)
	}
}
