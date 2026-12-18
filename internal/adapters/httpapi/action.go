package httpapi

import (
	"net/http"
	"net/url"

	contract "github.com/alibaba/open-guardrail/api/openapi"
	"github.com/alibaba/open-guardrail/extension/resource"
	runapp "github.com/alibaba/open-guardrail/internal/application/run"
	rundomain "github.com/alibaba/open-guardrail/internal/domain/run"
)

func (s *server) CheckAction(w http.ResponseWriter, r *http.Request, params contract.CheckActionParams) {
	w.Header().Set("Cache-Control", "no-store")
	scope, ok := s.runScope(w, r)
	if !ok {
		return
	}
	var in contract.CheckActionRequest
	if !s.decodeModel(w, r, &in, rundomain.MaxChangeSetBytes+(64<<10),
		"sceneKey", "businessId") {
		return
	}
	if !modelSceneKey.MatchString(string(in.SceneKey)) {
		s.modelRunError(w, r, runapp.ErrInvalid)
		return
	}
	var resources []resource.Reference
	if in.Resources != nil {
		if len(*in.Resources) == 0 {
			s.modelRunError(w, r, runapp.ErrInvalid)
			return
		}
		resources = make([]resource.Reference, len(*in.Resources))
		for i, ref := range *in.Resources {
			resources[i] = resource.Reference{Kind: ref.Kind, ID: ref.Id}
		}
	}
	var references []resource.RunReference
	if in.References != nil {
		references = make([]resource.RunReference, len(*in.References))
		for i, ref := range *in.References {
			references[i] = resource.RunReference{Kind: ref.Kind, ID: ref.Id}
		}
	}
	var changeSet []byte
	if in.ChangeSet != nil {
		changeSet = *in.ChangeSet
	}
	out, err := s.options.ModelRuns.CheckAction(r.Context(), scope, runapp.CheckActionInput{SceneKey: string(in.SceneKey), BusinessID: in.BusinessId, Resources: resources, References: references, ChangeSet: changeSet})
	if err != nil {
		s.modelRunError(w, r, err)
		return
	}
	if out.Outcome == "NEED_EVIDENCE" && out.Run != nil {
		// Relative URLs avoid reflecting an untrusted Host into credential targets.
		// Keep the workspace/project scope from this exact authenticated request.
		requested := requestWorkspaceScope(r)
		prefix := "/runtime/v1alpha1/"
		if requested.workspaceID != "default" || requested.projectID != "default" {
			prefix += "workspaces/" + url.PathEscape(scope.WorkspaceID) + "/"
		}
		out.SubmissionURL = prefix + "runs/" + url.PathEscape(out.Run.ID) + "/submissions"
		if scope.ProjectID != "default" {
			out.SubmissionURL += "?projectId=" + url.QueryEscape(scope.ProjectID)
		}
	}
	writeJSON(w, http.StatusOK, out)
}
