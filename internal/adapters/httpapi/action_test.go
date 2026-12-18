package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/alibaba/open-guardrail/extension/resource"
	"github.com/alibaba/open-guardrail/internal/adapters/storage"
	runapp "github.com/alibaba/open-guardrail/internal/application/run"
	"github.com/alibaba/open-guardrail/internal/application/spec"
	"github.com/alibaba/open-guardrail/internal/config"
)

func TestActionCheckHTTPConfigurationAndCredentialReplay(t *testing.T) {
	ctx := context.Background()
	store, err := storage.Open(ctx, config.Config{DataDir: t.TempDir(), Database: config.Database{Driver: "sqlite"}})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	runs := runapp.New(store.Runs()).WithScenePlugins(func(ctx context.Context, scope runapp.Scope, scene string) (runapp.ScenePlugins, error) {
		_, err := store.Specs().GetSceneModel(ctx, spec.Scope{WorkspaceID: scope.WorkspaceID, ProjectID: scope.ProjectID}, scene)
		if errors.Is(err, spec.ErrNotFound) {
			return runapp.ScenePlugins{}, runapp.ErrNotFound
		}
		if err != nil {
			return runapp.ScenePlugins{}, err
		}
		return runapp.ScenePlugins{}, nil
	})
	handler := New(store, Options{Origin: "http://example.com", TrustedOperatorNamespace: "example", ModelSpecs: spec.New(store.Specs()), ModelRuns: runs})
	call := func(method, path string, body any) *httptest.ResponseRecorder {
		data, _ := json.Marshal(body)
		r := httptest.NewRequest(method, "http://example.com"+path, bytes.NewReader(data))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("X-Guardrail-CSRF", "1")
		r.Header.Set("X-Operator", "100001")
		r.Header.Set("Idempotency-Key", "init")
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		return w
	}
	if w := call("POST", "/api/v1alpha1/scenes/recovery:initialize", map[string]any{"name": "Recovery", "defaultPolicyName": "default", "yaml": sampleHTTPSpec}); w.Code != 201 {
		t.Fatalf("init: %d %s", w.Code, w.Body)
	}
	body := map[string]any{"sceneKey": "recovery", "resources": []map[string]string{{"kind": "app", "id": "7"}}, "businessId": "release-1", "changeSet": map[string]any{}}
	body["sceneKey"] = "missing"
	if w := call("POST", "/runtime/v1alpha1/actions:check", body); w.Code != 404 || !strings.Contains(w.Body.String(), "Scene not found") {
		t.Fatalf("missing Scene: %d %s", w.Code, w.Body)
	}
	body["sceneKey"] = "recovery"
	w := call("POST", "/runtime/v1alpha1/workspaces/default/actions:check", body)
	var first runapp.CheckActionResult
	if err := json.Unmarshal(w.Body.Bytes(), &first); err != nil || w.Code != 200 || first.Outcome != "NEED_EVIDENCE" || first.SubmissionCredential == nil || first.Run == nil || first.Run.CreatedBy != "100001" || first.PolicyRevision == nil {
		t.Fatalf("first: %d %s %v", w.Code, w.Body, err)
	}
	if w.Header().Get("Cache-Control") != "no-store" || first.SubmissionURL != "/runtime/v1alpha1/runs/"+first.Run.ID+"/submissions" {
		t.Fatalf("unsafe response: %+v %v", first, w.Header())
	}
	for _, auth := range []struct {
		name    string
		handler http.Handler
		status  int
	}{
		{"local-run-token", New(store, Options{Origin: "http://example.com", ModelRuns: runs}), 401},
		{"trusted-operator-required", handler, 400},
	} {
		t.Run(auth.name, func(t *testing.T) {
			data, _ := json.Marshal(body)
			r := httptest.NewRequest("POST", "http://example.com/runtime/v1alpha1/actions:check", bytes.NewReader(data))
			r.Header.Set("Content-Type", "application/json")
			r.Header.Set("X-Guardrail-CSRF", "1")
			r.Header.Set("Authorization", "Bearer "+first.SubmissionCredential.Token)
			w := httptest.NewRecorder()
			auth.handler.ServeHTTP(w, r)
			if w.Code != auth.status {
				t.Fatalf("Run credential changed caller authentication: %d %s", w.Code, w.Body)
			}
		})
	}
	w = call("POST", "/runtime/v1alpha1/actions:check", body)
	var replay runapp.CheckActionResult
	if json.Unmarshal(w.Body.Bytes(), &replay) != nil || w.Code != 200 || !replay.Replayed || replay.Run.ID != first.Run.ID || replay.SubmissionCredential != nil {
		t.Fatalf("replay: %d %s", w.Code, w.Body)
	}
	body["actorId"] = "forged"
	if w := call("POST", "/runtime/v1alpha1/actions:check", body); w.Code != 400 {
		t.Fatalf("accepted body actor: %d %s", w.Code, w.Body)
	}
	delete(body, "actorId")
	specScope := spec.Scope{WorkspaceID: "default", ProjectID: "default", ActorID: "100001", Unrestricted: true}
	specs := spec.New(store.Specs())
	other, _, err := specs.CreatePolicy(ctx, specScope, "recovery", "other", "other-policy")
	if err != nil {
		t.Fatal(err)
	}
	otherRev, _, err := specs.PublishPolicyRevision(ctx, specScope, other.ID, strings.Replace(sampleHTTPSpec, "name: recovery", "name: other", 1), "other-revision", false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := specs.ActivatePolicyRevision(ctx, specScope, other.ID, otherRev.ID, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := specs.PutBinding(ctx, specScope, "recovery", spec.Binding{Resource: resource.Reference{Kind: "app", ID: "8"}, PolicyID: other.ID}); err != nil {
		t.Fatal(err)
	}
	body["resources"] = []map[string]string{{"kind": "app", "id": "8"}}
	w = call("POST", "/runtime/v1alpha1/actions:check", body)
	var reassessed runapp.CheckActionResult
	if err := json.Unmarshal(w.Body.Bytes(), &reassessed); err != nil || w.Code != 200 || reassessed.Outcome != "NEED_EVIDENCE" || reassessed.Replayed || reassessed.SubmissionCredential == nil || reassessed.Run == nil || reassessed.Run.ID == first.Run.ID || reassessed.Run.PolicyID != other.ID {
		t.Fatalf("expected fresh assessment for new policy: status=%d err=%v", w.Code, err)
	}
	unknown := New(store, Options{Origin: "http://example.com"})
	r := httptest.NewRequest("POST", "http://example.com/runtime/v1alpha1/actions:check", nil)
	w = httptest.NewRecorder()
	unknown.ServeHTTP(w, r)
	if w.Code != 404 {
		t.Fatalf("unconfigured API exposed generated validation: %d", w.Code)
	}
}
