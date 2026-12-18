package guardrail

import (
	"errors"
	"fmt"

	"github.com/alibaba/open-guardrail/sdks/go/openapi"
)

// APIError represents an error response returned by the OpenGuardrail server.
type APIError struct {
	StatusCode     int
	Code           string
	Message        string
	TraceID        string
	IdempotencyKey string
}

// RequestError reports a transport/read failure. A dispatched write may already
// have succeeded. Reconcile it and reuse IdempotencyKey before retrying.
type RequestError struct {
	Method         string
	Path           string
	IdempotencyKey string
	OutcomeUnknown bool
	Err            error
}

func (e *RequestError) Error() string {
	return fmt.Sprintf("open-guardrail: %s %s: %v", e.Method, e.Path, e.Err)
}

func (e *RequestError) Unwrap() error { return e.Err }

// FinalizationError means the final Submission was accepted, but the subsequent
// Run read failed. Recover with Refresh/GetRun instead of submitting again.
type FinalizationError struct {
	Submission openapi.SnapshotSubmission
	Err        error
}

func (e *FinalizationError) Error() string {
	return fmt.Sprintf("open-guardrail: final submission %s accepted; refresh Run: %v", e.Submission.Id, e.Err)
}

func (e *FinalizationError) Unwrap() error { return e.Err }

func (e *APIError) Error() string {
	if e.TraceID != "" {
		return fmt.Sprintf("open-guardrail: HTTP %d %s: %s (traceId=%s)", e.StatusCode, e.Code, e.Message, e.TraceID)
	}
	if e.Code != "" {
		return fmt.Sprintf("open-guardrail: HTTP %d %s: %s", e.StatusCode, e.Code, e.Message)
	}
	return fmt.Sprintf("open-guardrail: HTTP %d: %s", e.StatusCode, e.Message)
}

// IsAPIError reports whether err is an APIError with the given server error code.
func IsAPIError(err error, code string) bool {
	var apiErr *APIError
	if !errors.As(err, &apiErr) {
		return false
	}
	return apiErr.Code == code
}

// DeniedError is returned by EnsureAllowed when a Run does not end with Decision ALLOW.
type DeniedError struct {
	RunID    string
	Status   openapi.PolicyRunStatus
	Result   *openapi.RunResult
	Decision *openapi.Decision
	Reason   string
}

func (e *DeniedError) Error() string {
	res := ""
	if e.Result != nil {
		res = string(*e.Result)
	}
	dec := ""
	if e.Decision != nil {
		dec = string(*e.Decision)
	}
	return fmt.Sprintf("open-guardrail: run %s not allowed (status=%s, result=%s, decision=%s, reason=%s)", e.RunID, e.Status, res, dec, e.Reason)
}
