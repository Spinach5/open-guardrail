package guardrail

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/alibaba/open-guardrail/sdks/go/openapi"
)

// RunHandle wraps a created Run together with its Run-scoped SubmissionCredential
// and tracks latestSubmissionNo for sequential CAS submissions.
// A RunHandle is not safe for concurrent use. Serialize all access, including
// Refresh, credential rotation and submissions; Client itself is concurrent-safe.
type RunHandle struct {
	// Replayed reports whether StartRun reused an existing Run. Such a replay
	// does not reissue a submission credential. Check HasCredential before submitting.
	Replayed        bool
	client          *Client
	run             openapi.PolicyRun
	submissionToken string
	expected        RunExpectation
}

// StartRun creates a new Run and returns a RunHandle bound to its submission credential.
// An Idempotency-Key replay returns a readable handle without a credential.
// Reattach a securely saved credential with AttachRun, or explicitly RotateCredential
// while the Run is OPEN. StartRun never rotates a credential automatically.
func (c *Client) StartRun(ctx context.Context, sceneKey string, changeSet any, opts *StartRunOptions) (*RunHandle, error) {
	rawCS, err := marshalChangeSet(changeSet)
	if err != nil {
		return nil, err
	}
	req := openapi.CreatePolicyRunRequest{
		SceneKey:  sceneKey,
		ChangeSet: rawCS,
	}
	var reqOpts *RequestOptions
	if opts != nil {
		if opts.BusinessID != "" {
			bid := opts.BusinessID
			req.BusinessId = &bid
		}
		req.PolicySelection = opts.PolicySelection
		if len(opts.References) > 0 {
			refs := opts.References
			req.References = &refs
		}
		reqOpts = opts.RequestOptions
	}
	created, err := c.CreateRun(ctx, req, reqOpts)
	if err != nil {
		return nil, err
	}
	token := ""
	if created.SubmissionCredential != nil {
		token = created.SubmissionCredential.Token
	}
	return &RunHandle{
		Replayed:        created.Replayed,
		client:          c,
		run:             created.Run,
		submissionToken: token,
		expected:        expectationFor(created.Run),
	}, nil
}

// AttachRun reads an existing Run and attaches an optional, securely saved
// submission credential. It does not create a Run or rotate credentials.
func (c *Client) AttachRun(ctx context.Context, runID, submissionToken string) (*RunHandle, error) {
	run, err := c.GetRun(ctx, runID)
	if err != nil {
		return nil, err
	}
	return &RunHandle{client: c, run: *run, submissionToken: submissionToken, expected: expectationFor(*run)}, nil
}

// StartRunOptions configures StartRun.
type StartRunOptions struct {
	// BusinessID groups Runs. Reuse RequestOptions.IdempotencyKey to retry a creation.
	BusinessID      string
	PolicySelection *openapi.PolicySelection
	References      []openapi.RunReference
	RequestOptions  *RequestOptions
}

// ID returns the Run ID.
func (h *RunHandle) ID() string { return h.run.Id }

// Run returns the last known PolicyRun state.
func (h *RunHandle) Run() openapi.PolicyRun { return h.run }

// SubmissionToken returns the current Run-scoped submission token.
// Treat it as a secret; the SDK does not log or persist it.
func (h *RunHandle) SubmissionToken() string { return h.submissionToken }

// HasCredential reports whether this handle has a submission token. Only the
// server can determine whether that token is still valid.
func (h *RunHandle) HasCredential() bool { return h.submissionToken != "" }

// RotateCredential rotates the Run's submission credential and updates the handle.
func (h *RunHandle) RotateCredential(ctx context.Context) (*openapi.RunSubmissionCredential, error) {
	cred, err := h.client.RotateSubmissionCredential(ctx, h.run.Id)
	if err != nil {
		return nil, err
	}
	h.submissionToken = cred.Token
	return cred, nil
}

// Submit submits a SnapshotSubmitRequest directly using the handle's submission credential.
func (h *RunHandle) Submit(ctx context.Context, req openapi.SnapshotSubmitRequest, opts *RequestOptions) (*openapi.SnapshotSubmission, error) {
	sub, err := h.client.SubmitSnapshot(ctx, h.run.Id, h.submissionToken, req, opts)
	if err != nil {
		return nil, err
	}
	if sub.SubmissionNo > h.run.LatestSubmissionNo {
		h.run.LatestSubmissionNo = sub.SubmissionNo
	}
	return sub, nil
}

// SubmitIntermediate submits a non-final snapshot (finishRun=false) using the tracked baseSubmissionNo.
func (h *RunHandle) SubmitIntermediate(ctx context.Context, verdict openapi.RunResult, summary string, checks []openapi.SnapshotCheck, opts *RequestOptions) (*openapi.SnapshotSubmission, error) {
	return h.Submit(ctx, openapi.SnapshotSubmitRequest{
		BaseSubmissionNo: h.run.LatestSubmissionNo,
		FinishRun:        false,
		Verdict:          verdict,
		Summary:          summary,
		Checks:           checks,
	}, opts)
}

// SubmitFinal submits the final snapshot (finishRun=true), refreshes the Run, and returns the frozen PolicyRun.
// A FinalizationError carries the accepted Submission if only the refresh failed.
// In that case retry Refresh, not SubmitFinal.
func (h *RunHandle) SubmitFinal(ctx context.Context, verdict openapi.RunResult, summary string, checks []openapi.SnapshotCheck, opts *RequestOptions) (*openapi.PolicyRun, error) {
	sub, err := h.Submit(ctx, openapi.SnapshotSubmitRequest{
		BaseSubmissionNo: h.run.LatestSubmissionNo,
		FinishRun:        true,
		Verdict:          verdict,
		Summary:          summary,
		Checks:           checks,
	}, opts)
	if err != nil {
		return nil, err
	}
	run, err := h.Refresh(ctx)
	if err != nil {
		return nil, &FinalizationError{Submission: *sub, Err: err}
	}
	return run, nil
}

// Refresh fetches the latest PolicyRun from the server and updates the handle.
func (h *RunHandle) Refresh(ctx context.Context) (*openapi.PolicyRun, error) {
	run, err := h.client.GetRun(ctx, h.run.Id)
	if err != nil {
		return nil, err
	}
	if !h.expected.matches(run) {
		return nil, fmt.Errorf("open-guardrail: refreshed Run changed its immutable identity")
	}
	h.run = *run
	return run, nil
}

// GetPolicyRevision fetches the frozen PolicyRevision bound to this Run.
func (h *RunHandle) GetPolicyRevision(ctx context.Context) (*openapi.PolicyRevision, error) {
	return h.client.GetRunPolicyRevision(ctx, h.run.Id)
}

// GetSubmission fetches a stored Submission of this Run.
func (h *RunHandle) GetSubmission(ctx context.Context, submissionID string) (*openapi.StoredSubmission, error) {
	return h.client.GetRunSubmission(ctx, h.run.Id, submissionID)
}

// GetReport fetches the structured diagnostic report for this Run.
func (h *RunHandle) GetReport(ctx context.Context) (*openapi.RunReport, error) {
	return h.client.GetRunReport(ctx, h.run.Id)
}

// ListSubmissions lists submission metadata for this Run via the management API.
func (h *RunHandle) ListSubmissions(ctx context.Context, limit int, before int64) (*openapi.SubmissionPage, error) {
	return h.client.ListManagedRunSubmissions(ctx, h.run.Id, limit, before)
}

// EnsureAllowed validates the cached Run and its decision expiry. It does not
// read the server or verify current business state. Use CheckAllowed before execution.
func (h *RunHandle) EnsureAllowed() error {
	return EnsureAllowed(&h.run)
}

// EnsureAllowed validates a supplied snapshot: FINISHED, PASS, ALLOW, and an
// unexpired decision. Use Client.CheckRun for a fresh authoritative read and
// immutable input matching. Neither method grants business authorization.
func EnsureAllowed(run *openapi.PolicyRun) error {
	if run == nil {
		return fmt.Errorf("open-guardrail: run is nil")
	}
	if run.Id != "" && run.Status == openapi.PolicyRunStatusFINISHED &&
		run.Result != nil && *run.Result == openapi.PASS &&
		run.Decision != nil && *run.Decision == openapi.ALLOW &&
		run.DecisionExpiresAt != nil && *run.DecisionExpiresAt > time.Now().Unix() {
		return nil
	}
	return &DeniedError{
		RunID:    run.Id,
		Status:   run.Status,
		Result:   run.Result,
		Decision: run.Decision,
		Reason:   "requires FINISHED/PASS/ALLOW and an unexpired decision",
	}
}

// RunExpectation identifies the frozen assessment inputs expected by an executor.
// Populate it from trusted stored state, not from evaluator-supplied output.
type RunExpectation struct {
	RunID           string
	SceneKey        string
	ChangeSetDigest string
	SpecDigest      string
}

func expectationFor(run openapi.PolicyRun) RunExpectation {
	return RunExpectation{RunID: run.Id, SceneKey: run.SceneKey, ChangeSetDigest: run.ChangeSetDigest, SpecDigest: run.SpecDigest}
}

func (expected RunExpectation) matches(run *openapi.PolicyRun) bool {
	return run != nil && run.Id == expected.RunID && run.SceneKey == expected.SceneKey &&
		run.ChangeSetDigest == expected.ChangeSetDigest && run.SpecDigest == expected.SpecDigest
}

// CheckRun reads the current Run, checks its immutable inputs against expected,
// and requires an unexpired FINISHED/PASS/ALLOW decision. It does not execute
// an action, choose/reuse Runs, or bypass the resource platform's own checks.
func (c *Client) CheckRun(ctx context.Context, expected RunExpectation) (*openapi.PolicyRun, error) {
	if expected.RunID == "" || expected.SceneKey == "" || expected.ChangeSetDigest == "" || expected.SpecDigest == "" {
		return nil, fmt.Errorf("open-guardrail: Run ID, Scene, ChangeSet digest and Spec digest are required")
	}
	run, err := c.GetRun(ctx, expected.RunID)
	if err != nil {
		return nil, err
	}
	if !expected.matches(run) {
		return run, &DeniedError{RunID: run.Id, Status: run.Status, Result: run.Result, Decision: run.Decision, Reason: "assessment input mismatch"}
	}
	return run, EnsureAllowed(run)
}

// CheckAllowed refreshes this handle's Run and validates its original frozen
// inputs and current decision. Invoke it immediately before executing an action.
func (h *RunHandle) CheckAllowed(ctx context.Context) error {
	run, err := h.client.CheckRun(ctx, h.expected)
	if run != nil && h.expected.matches(run) {
		h.run = *run
	}
	return err
}

// RunReview contains the frozen inputs and accepted evidence for a review UI.
// A review is an observation, not an authorization or execution claim.
type RunReview struct {
	Run             openapi.PolicyRun
	PolicyRevision  openapi.PolicyRevision
	FinalSubmission *openapi.StoredSubmission
}

// GetRunReview composes the existing Run-scoped read endpoints. It preserves
// original risk verdicts and evidence without introducing a gateway-specific protocol.
func (c *Client) GetRunReview(ctx context.Context, runID string) (*RunReview, error) {
	run, err := c.GetRun(ctx, runID)
	if err != nil {
		return nil, err
	}
	revision, err := c.GetRunPolicyRevision(ctx, runID)
	if err != nil {
		return nil, err
	}
	if revision.Id != run.PolicyRevisionId || revision.PolicyId != run.PolicyId {
		return nil, fmt.Errorf("open-guardrail: frozen Revision does not belong to Run")
	}
	review := &RunReview{Run: *run, PolicyRevision: *revision}
	if run.Status == openapi.PolicyRunStatusFINISHED && (run.FinalSubmissionId == nil || *run.FinalSubmissionId == "") {
		return nil, fmt.Errorf("open-guardrail: finished Run has no final Submission")
	}
	if run.FinalSubmissionId != nil {
		submission, err := c.GetRunSubmission(ctx, runID, *run.FinalSubmissionId)
		if err != nil {
			return nil, err
		}
		if submission.RunId != runID || submission.Id != *run.FinalSubmissionId {
			return nil, fmt.Errorf("open-guardrail: final Submission does not belong to Run")
		}
		review.FinalSubmission = submission
	}
	return review, nil
}

func marshalChangeSet(v any) (json.RawMessage, error) {
	if v == nil {
		return json.RawMessage(`{}`), nil
	}
	if raw, ok := v.(json.RawMessage); ok {
		v = []byte(raw)
	}
	raw, ok := v.([]byte)
	if ok {
		raw = bytes.Trim(raw, " \t\r\n")
		if len(raw) == 0 {
			return json.RawMessage(`{}`), nil
		}
		if !json.Valid(raw) {
			return nil, fmt.Errorf("open-guardrail: invalid changeSet JSON")
		}
	} else {
		var err error
		raw, err = json.Marshal(v)
		if err != nil {
			return nil, fmt.Errorf("open-guardrail: marshal changeSet: %w", err)
		}
	}
	if raw[0] != '{' {
		return nil, fmt.Errorf("open-guardrail: changeSet must be a JSON object")
	}
	return json.RawMessage(raw), nil
}
