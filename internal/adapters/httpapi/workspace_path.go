package httpapi

import (
	"context"
	"net/http"
	"net/url"
	"strings"

	"github.com/alibaba/open-guardrail/internal/application/workspace"
)

type workspacePathKey struct{}
type workspaceScope struct {
	workspaceID string
	projectID   string
}

func requestWorkspaceScope(r *http.Request) workspaceScope {
	if scope, ok := r.Context().Value(workspacePathKey{}).(workspaceScope); ok {
		return scope
	}
	return workspaceScope{workspaceID: "default", projectID: "default"}
}

func workspacePattern(pattern string) string {
	return strings.Replace(pattern, "/v1alpha1/", "/v1alpha1/workspaces/{workspaceId}/", 1)
}

func isWorkspaceScopedResource(prefix, rest string) bool {
	if prefix == "/runtime/v1alpha1/" {
		return rest == "actions:check" || rest == "runs" || strings.HasPrefix(rest, "runs/")
	}
	return rest == "scenes" || strings.HasPrefix(rest, "scenes/") ||
		strings.HasPrefix(rest, "policies/") ||
		strings.HasPrefix(rest, "policy-revisions/") ||
		rest == "runs" || strings.HasPrefix(rest, "runs/")
}

// withWorkspacePath extracts /workspaces/{workspaceId} from workspace-scoped
// resource URLs and rewrites a cloned request to the single internal route
// table while preserving the original request URL and scoped access-log pattern.
func (s *server) withWorkspacePath(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		api := strings.HasPrefix(r.URL.Path, "/api/v1alpha1/") || strings.HasPrefix(r.URL.Path, "/runtime/v1alpha1/")
		if api && len(r.Header.Values("X-Workspace-ID")) != 0 {
			writeError(w, r, http.StatusBadRequest, "WORKSPACE_HEADER_UNSUPPORTED", "Select the workspace in the URL")
			return
		}
		for _, prefix := range []string{"/api/v1alpha1/", "/runtime/v1alpha1/"} {
			if !strings.HasPrefix(r.URL.Path, prefix+"workspaces/") {
				continue
			}
			tail := strings.TrimPrefix(r.URL.Path, prefix+"workspaces/")
			id, rest, found := strings.Cut(tail, "/")
			escaped := strings.TrimPrefix(r.URL.EscapedPath(), prefix+"workspaces/")
			escapedID, escapedRest, _ := strings.Cut(escaped, "/")
			if !found || !workspace.ValidID(id) || id != escapedID || rest == "" {
				writeError(w, r, http.StatusBadRequest, "INVALID_ARGUMENT", "A valid workspace resource path is required")
				return
			}
			if !isWorkspaceScopedResource(prefix, rest) {
				writeError(w, r, http.StatusNotFound, "NOT_FOUND", "Resource not found")
				return
			}
			query, err := url.ParseQuery(r.URL.RawQuery)
			projects, specified := query["projectId"]
			if err != nil || (specified && (len(projects) != 1 || projects[0] == "")) {
				writeError(w, r, http.StatusBadRequest, "INVALID_ARGUMENT", "Provide a single projectId")
				return
			}
			scope := workspaceScope{workspaceID: id}
			if specified {
				scope.projectID = projects[0]
			} else if id == "default" {
				scope.projectID = "default"
			}
			if s.options.Workspaces == nil && (id != "default" || scope.projectID != "default") {
				writeError(w, r, http.StatusForbidden, "WORKSPACES_NOT_CONFIGURED", "Workspace scope is not configured")
				return
			}
			rewritten := r.Clone(context.WithValue(r.Context(), workspacePathKey{}, scope))
			rewritten.URL.Path = prefix + rest
			if r.URL.RawPath != "" {
				rewritten.URL.RawPath = prefix + escapedRest
			}
			defer func() {
				if rewritten.Pattern != "" {
					r.Pattern = workspacePattern(rewritten.Pattern)
				}
			}()
			next.ServeHTTP(w, rewritten)
			return
		}
		next.ServeHTTP(w, r)
	})
}
