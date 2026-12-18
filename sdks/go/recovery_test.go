package guardrail_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	guardrail "github.com/alibaba/open-guardrail/sdks/go"
	"github.com/alibaba/open-guardrail/sdks/go/openapi"
)

func allowedRun() openapi.PolicyRun {
	result, decision := openapi.PASS, openapi.ALLOW
	expires := time.Now().Add(time.Minute).Unix()
	return openapi.PolicyRun{
		Id: "run-1", SceneKey: "deploy", PolicyId: "pol-1", PolicyRevisionId: "rev-1",
		SpecDigest: "spec-1", ChangeSetDigest: "change-1", ChangeSet: json.RawMessage(`{}`),
		Status: openapi.PolicyRunStatusFINISHED, Result: &result, Decision: &decision, DecisionExpiresAt: &expires,
	}
}

func TestDecisionValidityAndInputMatching(t *testing.T) {
	for _, scenario := range []string{"allowed", "expired", "missing-expiry", "blocked", "open"} {
		t.Run(scenario, func(t *testing.T) {
			run := allowedRun()
			switch scenario {
			case "expired":
				expired := time.Now().Add(-time.Second).Unix()
				run.DecisionExpiresAt = &expired
			case "missing-expiry":
				run.DecisionExpiresAt = nil
			case "blocked":
				blocked := openapi.BLOCKED
				run.Result = &blocked
			case "open":
				run.Status = openapi.PolicyRunStatusOPEN
			}
			err := guardrail.EnsureAllowed(&run)
			if (err == nil) != (scenario == "allowed") {
				t.Fatalf("EnsureAllowed: %v", err)
			}
		})
	}
	reads := 0
	client, err := guardrail.NewClient("https://guardrail.test", guardrail.WithHTTPClient(&http.Client{
		Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
			reads++
			return jsonResp(http.StatusOK, allowedRun()), nil
		}),
	}))
	if err != nil {
		t.Fatal(err)
	}
	expected := guardrail.RunExpectation{RunID: "run-1", SceneKey: "deploy", ChangeSetDigest: "change-1", SpecDigest: "spec-1"}
	if _, err := client.CheckRun(context.Background(), expected); err != nil {
		t.Fatal(err)
	}
	expected.ChangeSetDigest = "different-batch"
	var denied *guardrail.DeniedError
	if _, err := client.CheckRun(context.Background(), expected); !errors.As(err, &denied) {
		t.Fatalf("changed input must be denied: %v", err)
	}
	if reads != 2 {
		t.Fatalf("expected fresh reads, got %d", reads)
	}
}

func TestReplayAndAttachDoNotRotateCredentials(t *testing.T) {
	requests := 0
	client, err := guardrail.NewClient("https://guardrail.test", guardrail.WithHTTPClient(&http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			requests++
			if strings.Contains(r.URL.Path, "rotate") {
				t.Fatal("implicit credential rotation")
			}
			return jsonResp(http.StatusOK, allowedRun()), nil
		}),
	}))
	if err != nil {
		t.Fatal(err)
	}
	handle, err := client.StartRun(context.Background(), "deploy", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !handle.Replayed || handle.HasCredential() {
		t.Fatal("replay must expose missing credential")
	}
	attached, err := client.AttachRun(context.Background(), handle.ID(), "saved-token")
	if err != nil {
		t.Fatal(err)
	}
	if !attached.HasCredential() || attached.SubmissionToken() != "saved-token" || requests != 2 {
		t.Fatal("AttachRun must only read and attach the saved credential")
	}
}

func TestDefaultWriteFailurePreservesRecoveryKey(t *testing.T) {
	attempts := 0
	client, err := guardrail.NewClient("https://guardrail.test", guardrail.WithHTTPClient(&http.Client{
		Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
			attempts++
			return nil, io.ErrUnexpectedEOF
		}),
	}))
	if err != nil {
		t.Fatal(err)
	}
	_, err = client.CreateRun(context.Background(), openapi.CreatePolicyRunRequest{SceneKey: "deploy", ChangeSet: json.RawMessage(`{}`)}, nil)
	var requestErr *guardrail.RequestError
	if !errors.As(err, &requestErr) || !requestErr.OutcomeUnknown || requestErr.IdempotencyKey == "" || !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatalf("missing uncertain-write recovery details: %v", err)
	}
	if attempts != 1 {
		t.Fatalf("default must not retry writes: %d", attempts)
	}
}

func TestRequestEditorsAndReservedHeaders(t *testing.T) {
	client, err := guardrail.NewClient("https://guardrail.test",
		guardrail.WithRequestEditor(func(_ context.Context, req *http.Request) error {
			req.Header.Set("X-Operator", "verified-operator")
			return nil
		}),
		guardrail.WithHTTPClient(&http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			if r.Header.Get("X-Operator") != "verified-operator" || r.Header.Get("Idempotency-Key") != "stable-key" ||
				r.Header.Get("Authorization") != "Bearer run-token" || r.Header.Get("X-Guardrail-CSRF") != "" {
				t.Fatal("custom headers replaced authoritative protocol fields")
			}
			return jsonResp(http.StatusCreated, openapi.SnapshotSubmission{
				Id: "sub-1", RunId: "run-1", SubmissionNo: 1, BaseSubmissionNo: 0, FinishRun: true, Verdict: openapi.PASS,
			}), nil
		})}),
	)
	if err != nil {
		t.Fatal(err)
	}
	_, err = client.SubmitSnapshot(context.Background(), "run-1", "run-token", openapi.SnapshotSubmitRequest{FinishRun: true, Verdict: openapi.PASS}, &guardrail.RequestOptions{
		IdempotencyKey: "stable-key", Headers: map[string]string{"Idempotency-Key": "wrong-key", "Authorization": "Bearer wrong-token", "X-Guardrail-CSRF": "1"},
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestFinalizationRetainsAcceptedReceipt(t *testing.T) {
	submissions := 0
	client, err := guardrail.NewClient("https://guardrail.test", guardrail.WithHTTPClient(&http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			if strings.HasSuffix(r.URL.Path, "/submissions") {
				submissions++
				return jsonResp(http.StatusCreated, openapi.SnapshotSubmission{
					Id: "sub-final", RunId: "run-1", SubmissionNo: 1, FinishRun: true, Verdict: openapi.PASS,
				}), nil
			}
			if r.Method == http.MethodPost {
				run := allowedRun()
				run.Status = openapi.PolicyRunStatusOPEN
				return jsonResp(http.StatusCreated, openapi.PolicyRunCreation{
					Run: run, SubmissionCredential: openapi.RunSubmissionCredential{RunId: "run-1", Token: "secret"},
				}), nil
			}
			return jsonResp(http.StatusServiceUnavailable, map[string]string{"code": "RUN_UNAVAILABLE", "message": "retry read"}), nil
		}),
	}))
	if err != nil {
		t.Fatal(err)
	}
	handle, err := client.StartRun(context.Background(), "deploy", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	_, err = handle.SubmitFinal(context.Background(), openapi.PASS, "done", nil, nil)
	var finalErr *guardrail.FinalizationError
	if !errors.As(err, &finalErr) || finalErr.Submission.Id != "sub-final" || submissions != 1 {
		t.Fatalf("accepted submission must remain distinguishable from failed write: %v", err)
	}
}

func TestScopeAndResponseBounds(t *testing.T) {
	dispatched := 0
	client, err := guardrail.NewClient("https://guardrail.test", guardrail.WithProject("project-1"), guardrail.WithMaxResponseBytes(32), guardrail.WithHTTPClient(&http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			dispatched++
			if r.URL.Path != "/api/v1alpha1/workspaces/default/scenes" || r.URL.Query().Get("projectId") != "project-1" {
				t.Fatalf("project must use a workspace resource path: %s", r.URL)
			}
			return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(strings.Repeat("x", 64)))}, nil
		}),
	}))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := client.ListAuditEvents(context.Background(), nil); err == nil || dispatched != 0 {
		t.Fatal("unsupported audit scope must fail before dispatch")
	}
	if _, err := client.ListScenes(context.Background()); err == nil || dispatched != 1 {
		t.Fatal("oversized response must fail")
	}
}

func TestOriginValidationAndRedirects(t *testing.T) {
	withUserInfo, err := url.Parse("https://guardrail.test")
	if err != nil {
		t.Fatal(err)
	}
	withUserInfo.User = url.UserPassword("user", "password")
	for _, origin := range []string{"/relative", "ftp://guardrail.test", withUserInfo.String(), "https://guardrail.test?token=x", "https://guardrail.test#fragment"} {
		if _, err := guardrail.NewClient(origin); err == nil || strings.Contains(err.Error(), "password") {
			t.Fatalf("invalid origin accepted or secret exposed: %s", origin)
		}
	}
	attempts := 0
	httpClient := &http.Client{Timeout: time.Second, Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		attempts++
		response := jsonResp(http.StatusFound, map[string]string{})
		response.Header.Set("Location", "https://other.test")
		return response, nil
	})}
	client, err := guardrail.NewClient("https://guardrail.test", guardrail.WithHTTPClient(httpClient), guardrail.WithTimeout(2*time.Second), guardrail.WithBearerToken("gateway-token"))
	if err != nil {
		t.Fatal(err)
	}
	if httpClient.Timeout != time.Second || httpClient.CheckRedirect != nil {
		t.Fatal("caller-owned http.Client was mutated")
	}
	if _, err := client.Readiness(context.Background()); err == nil || attempts != 1 {
		t.Fatal("redirect must not forward credentials")
	}
}

func TestRunReviewRequiresMatchingFinalEvidence(t *testing.T) {
	for _, mismatched := range []bool{false, true} {
		client, err := guardrail.NewClient("https://guardrail.test", guardrail.WithHTTPClient(&http.Client{
			Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				switch {
				case strings.HasSuffix(r.URL.Path, "/policy-revision"):
					return jsonResp(http.StatusOK, openapi.PolicyRevision{Id: "rev-1", PolicyId: "pol-1", Yaml: "frozen"}), nil
				case strings.Contains(r.URL.Path, "/submissions/"):
					submission := openapi.StoredSubmission{Id: "sub-1", RunId: "run-1", FinishRun: true, Verdict: openapi.PASS}
					if mismatched {
						submission.RunId = "another-run"
					}
					return jsonResp(http.StatusOK, submission), nil
				default:
					run := allowedRun()
					finalID := "sub-1"
					run.FinalSubmissionId = &finalID
					return jsonResp(http.StatusOK, run), nil
				}
			}),
		}))
		if err != nil {
			t.Fatal(err)
		}
		review, err := client.GetRunReview(context.Background(), "run-1")
		if mismatched {
			if err == nil {
				t.Fatal("accepted evidence must belong to the reviewed Run")
			}
		} else if err != nil || review.FinalSubmission == nil || review.PolicyRevision.Yaml != "frozen" {
			t.Fatalf("review must contain frozen inputs and final evidence: %v", err)
		}
	}
}
