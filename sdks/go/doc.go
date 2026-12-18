// Package guardrail provides a thin, idiomatic Go SDK for the OpenGuardrail
// v1alpha1 HTTP API.
//
// This standalone Go 1.22 module has no third-party runtime dependencies.
// Its openapi package is generated from the server's canonical contract.
// It adds:
//
//   - Transparent workspace and project scoping (/workspaces/{workspaceId} and ?projectId=...)
//   - Automatic X-Guardrail-CSRF and Idempotency-Key management
//   - Opt-in retry, bounded responses, and caller-supplied authentication adapters
//   - Structured *APIError (with TraceID) and *DeniedError types
//   - High-level RunHandle for managing Run-scoped SubmissionCredential and CAS submissions
//
// Client is safe for concurrent use. RunHandle requires serialized access.
// Use CheckRun or RunHandle.CheckAllowed for a fresh, input-bound decision before
// execution. Resource authorization, business idempotency, and gateway user
// interaction belong to the integrating application, not to this SDK.
package guardrail
