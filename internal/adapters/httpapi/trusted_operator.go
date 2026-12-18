package httpapi

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"regexp"

	"github.com/alibaba/open-guardrail/internal/application/spec"
	"github.com/alibaba/open-guardrail/internal/application/workspace"
)

var operatorIdentifier = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.@-]{0,63}$`)

// This API-only mode explicitly trusts the caller's operator. No provider,
// credential verification or local user record is involved.
func (s *server) trustedOperator(w http.ResponseWriter, r *http.Request) (string, bool) {
	reject := func() (string, bool) {
		writeError(w, r, http.StatusBadRequest, "INVALID_ARGUMENT", "A single operator identifier is required")
		return "", false
	}
	values := r.Header.Values("X-Operator")
	if len(values) > 1 || (len(values) == 1 && values[0] == "") {
		return reject()
	}
	operator := ""
	if len(values) == 1 {
		operator = values[0]
	}
	if r.Body != nil && r.ContentLength != 0 && r.Method != http.MethodGet && r.Method != http.MethodHead {
		var fields map[string]json.RawMessage
		// Workspace paths have already been normalized by the router. Use the
		// same envelope limit as the handler only on routes carrying Spec YAML.
		limit := int64(1 << 20)
		switch r.Pattern {
		case "POST /api/v1alpha1/scenes/{key}:initialize",
			"PUT /api/v1alpha1/policies/{policyId}/draft",
			"POST /api/v1alpha1/policies/{policyId}/draft:publish",
			"POST /api/v1alpha1/policies/{policyId}/revisions":
			limit = maxSpecRequestBytes
		}
		if !decodeJSON(w, r, &fields, limit) {
			writeError(w, r, http.StatusBadRequest, "INVALID_ARGUMENT", "Invalid JSON request")
			return "", false
		}
		if raw, exists := fields["operator"]; exists {
			var bodyOperator string
			if json.Unmarshal(raw, &bodyOperator) != nil || bodyOperator == "" || (operator != "" && operator != bodyOperator) {
				return reject()
			}
			operator = bodyOperator
			delete(fields, "operator")
		}
		body, err := json.Marshal(fields)
		if err != nil {
			return reject()
		}
		r.Body = io.NopCloser(bytes.NewReader(body))
		r.ContentLength = int64(len(body))
	}
	if !operatorIdentifier.MatchString(operator) {
		return reject()
	}
	return operator, true
}

func (s *server) trustedOperatorScope(w http.ResponseWriter, r *http.Request) (spec.Scope, bool) {
	operator, ok := s.trustedOperator(w, r)
	if !ok {
		return spec.Scope{}, false
	}
	scope := spec.Scope{WorkspaceID: "default", ProjectID: "default",
		ActorID: operator, Operator: operator}
	if s.options.Workspaces == nil {
		return scope, true
	}
	requested := requestWorkspaceScope(r)
	projectID, err := s.options.Workspaces.WorkspaceProject(r.Context(), requested.workspaceID, requested.projectID)
	if errors.Is(err, workspace.ErrNotFound) {
		writeError(w, r, http.StatusNotFound, "WORKSPACE_NOT_FOUND", "Workspace or project not found")
		return spec.Scope{}, false
	}
	if errors.Is(err, workspace.ErrProjectRequired) {
		writeError(w, r, http.StatusConflict, "WORKSPACE_PROJECT_REQUIRED", "Select a project with projectId")
		return spec.Scope{}, false
	}
	if err != nil {
		writeError(w, r, http.StatusServiceUnavailable, "WORKSPACES_UNAVAILABLE", "Workspace directory unavailable")
		return spec.Scope{}, false
	}
	scope.WorkspaceID, scope.ProjectID = requested.workspaceID, projectID
	return scope, true
}
