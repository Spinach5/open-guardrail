package guardrail

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/alibaba/open-guardrail/sdks/go/openapi"
)

// CheckAction observes current business inputs and lets the service choose the
// assessment generation. It neither executes an action nor grants base resource
// authorization. No application Idempotency-Key is used: every call rechecks
// current enablement and configured ChangeSet SPI state. opts.IdempotencyKey
// is ignored. WithMaxRetries may return a replay without a new credential.
func (c *Client) CheckAction(ctx context.Context, req CheckActionRequest, opts *RequestOptions) (*ActionCheckResult, error) {
	if strings.TrimSpace(req.SceneKey) == "" || strings.TrimSpace(req.BusinessID) == "" {
		return nil, fmt.Errorf("open-guardrail: sceneKey and businessId are required")
	}
	var out ActionCheckResult
	body := struct {
		SceneKey   string                      `json:"sceneKey"`
		BusinessID string                      `json:"businessId"`
		Resources  []openapi.ResourceReference `json:"resources,omitempty"`
		ChangeSet  json.RawMessage             `json:"changeSet,omitempty"`
		References []openapi.RunReference      `json:"references,omitempty"`
	}{req.SceneKey, req.BusinessID, req.Resources, nil, req.References}
	if req.ChangeSet != nil {
		raw, err := marshalChangeSet(req.ChangeSet)
		if err != nil {
			return nil, err
		}
		body.ChangeSet = raw
	}
	_, err := c.doJSON(ctx, http.MethodPost, "/runtime/v1alpha1/actions:check", nil, body, &out, requestMeta{csrf: true, retrySafe: true, opts: opts})
	if err != nil {
		return nil, err
	}
	if err := out.validate(req.SceneKey, req.BusinessID); err != nil {
		return nil, err
	}
	return &out, nil
}

func (out *ActionCheckResult) validate(scene, businessID string) error {
	if out.Outcome == openapi.ActionCheckNotEnabled {
		if out.Run != nil || out.PolicyRevision != nil || out.SubmissionCredential != nil || out.FinalSubmission != nil || out.SubmissionUrl != nil || out.Replayed {
			return fmt.Errorf("open-guardrail: inconsistent disabled action response")
		}
		return nil
	}
	run := out.Run
	if run == nil || run.Id == "" || run.SceneKey != scene || run.BusinessId == nil || *run.BusinessId != businessID {
		return fmt.Errorf("open-guardrail: inconsistent action assessment identity")
	}
	if rev := out.PolicyRevision; rev != nil && (rev.Id != run.PolicyRevisionId || rev.PolicyId != run.PolicyId) {
		return fmt.Errorf("open-guardrail: policy revision belongs to another assessment")
	}
	if final := out.FinalSubmission; final != nil && (final.RunId != run.Id || run.FinalSubmissionId == nil || final.Id != *run.FinalSubmissionId) {
		return fmt.Errorf("open-guardrail: final evidence belongs to another assessment")
	}
	if out.Outcome == openapi.ActionCheckNeedEvidence {
		return out.validatePending()
	}
	if out.SubmissionCredential != nil || out.SubmissionUrl != nil {
		return fmt.Errorf("open-guardrail: terminal assessment contains submission fields")
	}
	switch out.Outcome {
	case openapi.ActionCheckAllow:
		return EnsureAllowed(run)
	case openapi.ActionCheckDeny:
		if run.Status != openapi.PolicyRunStatusFINISHED || run.Decision == nil || *run.Decision != openapi.DENY || out.FinalSubmission == nil {
			return fmt.Errorf("open-guardrail: invalid denied action assessment")
		}
		return nil
	default:
		return fmt.Errorf("open-guardrail: unknown action outcome %q", out.Outcome)
	}
}

func (out *ActionCheckResult) validatePending() error {
	// OPEN blocks execution. Only the server's clock determines its expiry.
	run := out.Run
	if out.PolicyRevision == nil || run.Status != openapi.PolicyRunStatusOPEN || run.DeadlineAt <= 0 || out.SubmissionUrl == nil || *out.SubmissionUrl == "" {
		return fmt.Errorf("open-guardrail: invalid pending action assessment")
	}
	cred := out.SubmissionCredential
	if out.Replayed {
		if cred != nil {
			return fmt.Errorf("open-guardrail: unexpected replay credential")
		}
		return nil
	}
	if cred == nil || cred.Token == "" {
		return fmt.Errorf("open-guardrail: missing action credential")
	}
	if cred.RunId != run.Id || cred.ExpiresAt <= 0 || cred.ExpiresAt > run.DeadlineAt {
		return fmt.Errorf("open-guardrail: invalid action credential for Run")
	}
	return nil
}

// CheckActionRequest describes a business operation; the trusted Scene identifies
// its action and the complete ChangeSet identifies its current business batch.
type CheckActionRequest struct {
	SceneKey   string
	BusinessID string
	Resources  []openapi.ResourceReference
	ChangeSet  any
	References []openapi.RunReference
}
type ActionCheckResult struct{ openapi.ActionCheckResponse }

func (r *ActionCheckResult) IsNotEnabled() bool {
	return r != nil && r.Outcome == openapi.ActionCheckNotEnabled
}
func (r *ActionCheckResult) NeedsEvidence() bool {
	return r != nil && r.Outcome == openapi.ActionCheckNeedEvidence
}
func (r *ActionCheckResult) IsDenied() bool { return r != nil && r.Outcome == openapi.ActionCheckDeny }

// IsAllowed rechecks expiry at use time. There is no clock-skew grace period.
func (r *ActionCheckResult) IsAllowed() bool {
	return r != nil && r.Outcome == openapi.ActionCheckAllow && EnsureAllowed(r.Run) == nil
}
func (r *ActionCheckResult) HasCredential() bool {
	return r != nil && r.SubmissionCredential != nil && r.SubmissionCredential.Token != ""
}
