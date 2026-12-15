package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/alibaba/open-guardrail/internal/adapters/storage"
	"github.com/alibaba/open-guardrail/internal/adapters/storage/sqlite"
	runapp "github.com/alibaba/open-guardrail/internal/application/run"
	"github.com/alibaba/open-guardrail/internal/application/spec"
	"github.com/alibaba/open-guardrail/internal/application/workspace"
	"github.com/alibaba/open-guardrail/internal/config"
)

func TestRegisteredWorkspaceIsolation(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	store, err := storage.Open(ctx, config.Config{DataDir: dir, Database: config.Database{Driver: "sqlite"}})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	specs := spec.New(store.Specs())
	history, _, err := specs.InitializeScene(ctx,
		spec.Scope{WorkspaceID: "default", ProjectID: "default", ActorID: "manager"},
		"history", "History", "Default", sampleHTTPSpec, "init-history")
	if err != nil {
		t.Fatal(err)
	}
	handler := New(store, Options{Origin: "https://guardrail.example", TrustedOperatorNamespace: "example", Workspaces: store, ModelSpecs: specs, ModelRuns: runapp.New(store.Runs())})
	call := func(method, path, actor, space, key, token string, body any) *httptest.ResponseRecorder {
		t.Helper()
		data, _ := json.Marshal(body)
		if space != "" && path != "/api/v1alpha1/workspaces" {
			path = strings.Replace(path, "/v1alpha1/", "/v1alpha1/workspaces/"+space+"/", 1)
		}
		request := httptest.NewRequest(method, "https://guardrail.example"+path, bytes.NewReader(data))
		request.Header.Set("Content-Type", "application/json")
		request.Header.Set("X-Operator", actor)
		request.Header.Set("X-Guardrail-CSRF", "1")
		if key != "" {
			request.Header.Set("Idempotency-Key", key)
		}
		if token != "" {
			request.Header.Set("Authorization", "Bearer "+token)
		}
		out := httptest.NewRecorder()
		handler.ServeHTTP(out, request)
		return out
	}
	expect := func(out *httptest.ResponseRecorder, status int) {
		t.Helper()
		if out.Code != status {
			t.Fatalf("got %d want %d: %s", out.Code, status, out.Body.String())
		}
	}
	init := map[string]any{"name": "Recovery", "defaultPolicyName": "Default", "yaml": sampleHTTPSpec}
	expect(call("GET", "/api/v1alpha1/scenes", "alice", "shared", "", "", nil), 404)
	expect(call("GET", "/api/v1alpha1/scenes", "alice", "team-sandbox", "", "", nil), 404)
	db, err := sqlite.OpenExisting(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	for _, entry := range []struct{ workspaceID, projectID, name string }{
		{"shared", "shared", "Shared"},
		{"team-sandbox", "team-project", "Team Sandbox"},
	} {
		if _, err := tx.ExecContext(ctx, "INSERT INTO workspace(workspace_id,name) VALUES($1,$2)", entry.workspaceID, entry.name); err != nil {
			t.Fatal(err)
		}
		if _, err := tx.ExecContext(ctx, "INSERT INTO project(project_id,workspace_id,name) SELECT $1,id,$2 FROM workspace WHERE workspace_id=$3", entry.projectID, entry.name, entry.workspaceID); err != nil {
			t.Fatal(err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	expect(call("GET", "/api/v1alpha1/scenes", "alice", "team-sandbox", "", "", nil), 200)
	expect(call("GET", "/api/v1alpha1/scenes/history", "alice", "team-sandbox", "", "", nil), 404)
	expect(call("POST", "/api/v1alpha1/scenes/recovery:initialize", "alice", "team-sandbox", "init-team", "", init), 201)
	expect(call("POST", "/api/v1alpha1/scenes/recovery/policies", "bob", "team-sandbox", "team-policy", "", map[string]string{"name": "Other"}), 201)
	if _, err := specs.GetSceneModel(ctx, spec.Scope{WorkspaceID: "team-sandbox", ProjectID: "team-project"}, "recovery"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, "INSERT INTO workspace(workspace_id,name) VALUES($1,$2)", "empty-space", "Empty Space"); err != nil {
		t.Fatal(err)
	}
	for _, entry := range []struct{ workspaceID, projectID, name string }{
		{"team-sandbox", "team-other", "Other Project"},
		{"default", "default-extra", "Extra Project"},
	} {
		if _, err := db.ExecContext(ctx, "INSERT INTO project(project_id,workspace_id,name) SELECT $1,id,$2 FROM workspace WHERE workspace_id=$3", entry.projectID, entry.name, entry.workspaceID); err != nil {
			t.Fatal(err)
		}
	}
	catalog := call("GET", "/api/v1alpha1/workspaces", "alice", "shared", "", "", nil)
	expect(catalog, 200)
	var entries []workspace.Entry
	if err := json.Unmarshal(catalog.Body.Bytes(), &entries); err != nil {
		t.Fatal(err)
	}
	byID := make(map[string]workspace.Entry, len(entries))
	for _, entry := range entries {
		byID[entry.ID] = entry
	}
	team := byID["team-sandbox"]
	if team.Name != "Team Sandbox" || len(team.Projects) != 2 ||
		team.Projects[0].ID != "team-project" || team.Projects[1] != (workspace.Project{ID: "team-other", Name: "Other Project"}) {
		t.Fatalf("expected both projects under team-sandbox: %s", catalog.Body.String())
	}
	if empty := byID["empty-space"].Projects; empty == nil || len(empty) != 0 {
		t.Fatalf("expected a workspace with an empty project list: %s", catalog.Body.String())
	}
	if len(byID["default"].Projects) != 2 || len(byID["shared"].Projects) != 1 {
		t.Fatalf("expected default and shared with their projects: %s", catalog.Body.String())
	}
	ambiguous := call("GET", "/api/v1alpha1/scenes", "alice", "team-sandbox", "", "", nil)
	expect(ambiguous, 409)
	if !strings.Contains(ambiguous.Body.String(), "WORKSPACE_PROJECT_REQUIRED") {
		t.Fatalf("expected project selection error: %s", ambiguous.Body.String())
	}
	expect(call("GET", "/api/v1alpha1/scenes/recovery?projectId=team-project", "alice", "team-sandbox", "", "", nil), 200)
	expect(call("GET", "/api/v1alpha1/scenes/recovery?projectId=team-other", "alice", "team-sandbox", "", "", nil), 404)
	expect(call("GET", "/api/v1alpha1/scenes?projectId=shared", "alice", "team-sandbox", "", "", nil), 404)
	expect(call("POST", "/api/v1alpha1/scenes/recovery:initialize?projectId=team-other", "alice", "team-sandbox", "init-team", "", init), 201)
	expect(call("GET", "/api/v1alpha1/scenes/recovery?projectId=team-other", "alice", "team-sandbox", "", "", nil), 200)
	expect(call("GET", "/api/v1alpha1/scenes", "alice", "empty-space", "", "", nil), 404)
	expect(call("GET", "/api/v1alpha1/scenes", "alice", "unknown", "", "", nil), 404)
	expect(call("GET", "/api/v1alpha1/scenes", "alice", "legacy-space", "", "", nil), 404)
	expect(call("POST", "/api/v1alpha1/scenes/delegated:initialize", "alice", "default", "init-delegated", "", init), 201)
	empty := map[string]string{"name": "Empty"}
	expect(call("PUT", "/api/v1alpha1/scenes/empty", "manager", "default", "", "", empty), 404)
	expect(call("PUT", "/api/v1alpha1/scenes/empty", "manager", "", "", "", empty), 404)
	expect(call("GET", "/api/v1alpha1/scenes/empty", "manager", "default", "", "", nil), 404)
	expect(call("POST", "/api/v1alpha1/scenes/recovery:initialize", "manager", "default", "init-default", "", init), 201)
	if _, err := specs.SetResourceAdmins(ctx, spec.Scope{WorkspaceID: "default", ProjectID: "default", ActorID: "manager"},
		spec.Target{ResourceType: spec.ResourceScene, ResourceID: "default:recovery"}, []string{"alice", "manager"}); err != nil {
		t.Fatal(err)
	}
	expect(call("POST", "/api/v1alpha1/scenes/recovery:initialize", "manager", "", "init-default", "", init), 200)
	unscoped := call("GET", "/api/v1alpha1/scenes/history", "manager", "", "", "", nil)
	explicit := call("GET", "/api/v1alpha1/scenes/history", "manager", "default", "", "", nil)
	expect(unscoped, 200)
	expect(explicit, 200)
	expect(call("GET", "/api/v1alpha1/scenes/history?projectId=default-extra", "manager", "default", "", "", nil), 404)
	expect(call("GET", "/api/v1alpha1/scenes/history", "manager", "shared", "", "", nil), 404)
	if unscoped.Body.String() != explicit.Body.String() || !strings.Contains(explicit.Body.String(), history.Policy.ID) {
		t.Fatal("unscoped and explicit default paths must reach existing default data")
	}
	expect(call("POST", "/api/v1alpha1/scenes/recovery/policies", "alice", "default", "private-policy", "", map[string]string{"name": "Private"}), 201)
	expect(call("PATCH", "/api/v1alpha1/scenes/recovery", "alice", "default", "", "", map[string]int{"runTtlSeconds": 3600}), 200)
	renamed := call("PATCH", "/api/v1alpha1/scenes/recovery", "alice", "default", "", "", map[string]string{"name": "Renamed"})
	expect(renamed, 200)
	if !strings.Contains(renamed.Body.String(), `"name":"Renamed"`) || !strings.Contains(renamed.Body.String(), `"key":"recovery"`) {
		t.Fatalf("rename must preserve the scene key: %s", renamed.Body.String())
	}
	expect(call("PATCH", "/api/v1alpha1/scenes/recovery", "alice", "default", "", "", map[string]string{"name": " "}), 400)
	expect(call("PATCH", "/api/v1alpha1/scenes/missing", "alice", "default", "", "", map[string]string{"name": "Missing"}), 404)
	// The same key is legal in another workspace.
	createdScene := call("POST", "/api/v1alpha1/scenes/recovery:initialize", "alice", "shared", "init-open", "", init)
	expect(createdScene, 201)
	var initialized spec.InitializedScene
	if err := json.Unmarshal(createdScene.Body.Bytes(), &initialized); err != nil || initialized.Scene.CreatedBy == nil || *initialized.Scene.CreatedBy != "alice" || initialized.Scene.DefaultPolicyID == nil || *initialized.Scene.DefaultPolicyID != initialized.Policy.ID {
		t.Fatalf("Scene lost its creator or default Policy: %s %v", createdScene.Body.String(), err)
	}
	expect(call("POST", "/api/v1alpha1/scenes/anonymous:initialize", "", "shared", "anonymous", "", init), 400)
	forged := map[string]any{"name": "Forged", "defaultPolicyName": "Default", "yaml": sampleHTTPSpec, "createdBy": "example:manager"}
	expect(call("POST", "/api/v1alpha1/scenes/forged:initialize", "alice", "shared", "forged", "", forged), 400)
	expect(call("PATCH", "/api/v1alpha1/scenes/recovery", "bob", "shared", "", "", map[string]int{"runTtlSeconds": 3600}), 403)
	var aliceID, submissionToken string
	for _, actor := range []string{"alice", "bob", "alice"} {
		key := actor + "-run"
		if aliceID != "" && actor == "alice" {
			key += "-second"
		}
		out := call("POST", "/runtime/v1alpha1/runs", actor, "shared", key, "", map[string]any{"sceneKey": "recovery", "changeSet": map[string]string{"target": "test"}})
		expect(out, 201)
		var response struct {
			Run        runapp.PolicyRun `json:"run"`
			Credential struct {
				Token string `json:"token"`
			} `json:"submissionCredential"`
		}
		if err := json.Unmarshal(out.Body.Bytes(), &response); err != nil {
			t.Fatal(err)
		}
		if actor == "alice" && aliceID == "" {
			aliceID = response.Run.ID
			submissionToken = response.Credential.Token
		}
	}
	path := "/api/v1alpha1/runs/" + aliceID
	expect(call("GET", path, "alice", "shared", "", "", nil), 200)
	expect(call("GET", path, "bob", "shared", "", "", nil), 200)
	expect(call("GET", path, "manager", "default", "", "", nil), 404)
	expect(call("GET", path, "manager", "", "", "", nil), 404)
	// A Run credential stays bound to the workspace that owns the Run.
	expect(call("GET", "/runtime/v1alpha1/runs/"+aliceID+"/policy-revision", "alice", "", "", submissionToken, nil), 404)
	expect(call("POST", "/runtime/v1alpha1/runs/"+aliceID+"/submissions", "", "default", "wrong-space", submissionToken, map[string]any{}), 404)
	expect(call("POST", "/runtime/v1alpha1/runs/"+aliceID+"/submissions?projectId=default", "", "shared", "wrong-project", submissionToken, map[string]any{}), 404)
	for _, urlPath := range []string{"/api/v1alpha1/scenes", "/api/v1alpha1/workspaces/shared/scenes"} {
		request := httptest.NewRequest("GET", "https://guardrail.example"+urlPath, nil)
		request.Header.Set("X-Operator", "manager")
		request.Header.Set("X-Workspace-ID", "shared")
		out := httptest.NewRecorder()
		handler.ServeHTTP(out, request)
		expect(out, 400)
	}
	expect(call("GET", path+"/submissions", "bob", "default", "", "", nil), 404)
	expect(call("GET", path+"/report", "bob", "default", "", "", nil), 404)
	expect(call("GET", "/runtime/v1alpha1/runs/"+aliceID+"/policy-revision", "bob", "default", "", "", nil), 404)
	var snapshot any
	json.Unmarshal([]byte(`{"baseSubmissionNo":0,"finishRun":false,"verdict":"PASS","summary":"healthy","checks":[{"checkId":"readiness","verdict":"PASS","summary":"healthy","evidence":[{"requirementId":"health","observedAt":"2026-10-26T00:00:00Z","querySummary":"queried health","resultSummary":"healthy"}]}]}`), &snapshot)
	out := call("POST", "/runtime/v1alpha1/runs/"+aliceID+"/submissions?projectId=shared", "alice", "shared", "evidence", submissionToken, snapshot)
	expect(out, 201)
	var sub struct {
		ID string `json:"id"`
	}
	json.Unmarshal(out.Body.Bytes(), &sub)
	expect(call("GET", path+"/submissions/"+sub.ID, "bob", "default", "", "", nil), 404)
	expect(call("GET", path+"/submissions/"+sub.ID, "bob", "shared", "", "", nil), 200)
	list := func(actor, query string) struct {
		Items []runapp.PolicyRunSummary `json:"items"`
		Next  string                    `json:"nextCursor"`
		Total *int64                    `json:"total"`
	} {
		t.Helper()
		out := call("GET", "/api/v1alpha1/runs"+query, actor, "shared", "", "", nil)
		expect(out, 200)
		var page struct {
			Items []runapp.PolicyRunSummary `json:"items"`
			Next  string                    `json:"nextCursor"`
			Total *int64                    `json:"total"`
		}
		if e := json.Unmarshal(out.Body.Bytes(), &page); e != nil {
			t.Fatal(e)
		}
		return page
	}
	if page := list("bob", ""); len(page.Items) != 3 {
		t.Fatalf("workspace records missing: %+v", page)
	}
	if page := list("bob", "?createdBy=alice"); len(page.Items) != 2 ||
		page.Items[0].CreatedBy != "alice" || page.Items[1].CreatedBy != "alice" {
		t.Fatalf("unexpected Runs for the requested creator: %+v", page)
	}
	if page := list("bob", "?createdBy=example%3Aalice"); len(page.Items) != 0 {
		t.Fatalf("prefixed creator unexpectedly matched: %+v", page)
	}
	first := list("alice", "?limit=1")
	if first.Next == "" || len(first.Items) != 1 {
		t.Fatal("missing cursor")
	}
	if first.Total != nil {
		t.Fatal("total must be opt-in")
	}
	for _, query := range []string{"?limit=1&includeTotal=true", "?limit=1&includeTotal=true&cursor=" + url.QueryEscape(first.Next)} {
		page := list("alice", query)
		if page.Total == nil || *page.Total != 3 {
			t.Fatalf("total must ignore page cursor: %+v", page)
		}
	}
	page := list("alice", "?createdBy=alice&includeTotal=true")
	if page.Total == nil || *page.Total != 2 {
		t.Fatalf("total must respect creator filter: %+v", page)
	}
	next := list("bob", "?limit=1&cursor="+url.QueryEscape(first.Next))
	if len(next.Items) != 1 || next.Items[0].ID == first.Items[0].ID {
		t.Fatal("lost or duplicate page")
	}
	otherSpace := call("GET", "/api/v1alpha1/runs?cursor="+url.QueryEscape(first.Next), "bob", "default", "", "", nil)
	expect(otherSpace, 200)
	if !strings.Contains(otherSpace.Body.String(), `"items":[]`) {
		t.Fatalf("cursor returned Runs from another workspace: %s", otherSpace.Body.String())
	}
	if filtered := list("alice", "?status=FINISHED&cursor="+url.QueryEscape(first.Next)); len(filtered.Items) != 0 {
		t.Fatalf("cursor returned Runs despite the status filter: %+v", filtered)
	}

	t.Run("resume context uses the same business and operation ID", func(t *testing.T) {
		const key = "rr:0123456789abcdef0123456789abcdef"
		const runs = "/runtime/v1alpha1/runs"
		const project = "?projectId=team-project"
		body := map[string]any{"sceneKey": "recovery", "businessId": key, "changeSet": map[string]string{"flowInstId": "42"}, "references": []map[string]string{{"kind": "app", "id": "7"}}}
		create := func() *httptest.ResponseRecorder {
			return call("POST", runs+project, "alice", "team-sandbox", key, "", body)
		}
		// Simulate a lost creation response. Only the initial response carries a token.
		original := create()
		var created struct {
			Run                  runapp.PolicyRun
			SubmissionCredential struct{ Token string }
		}
		if original.Code != 201 || json.Unmarshal(original.Body.Bytes(), &created) != nil || created.Run.ID == "" || created.SubmissionCredential.Token == "" {
			t.Fatal("expected a new Run with a credential")
		}
		id := created.Run.ID
		retry := create()
		var replay runapp.PolicyRun
		if retry.Code != 200 || json.Unmarshal(retry.Body.Bytes(), &replay) != nil || replay.ID != id || replay.Status != "OPEN" || strings.Contains(retry.Body.String(), "submissionCredential") {
			t.Fatal("lost-response retry must replay the original Run without a credential")
		}
		runPath := runs + "/" + id
		rotated := call("POST", runPath+"/submission-credential:rotate"+project, "alice", "team-sandbox", "", "", map[string]any{})
		var credential struct{ RunID, Token string }
		if rotated.Code != 201 || json.Unmarshal(rotated.Body.Bytes(), &credential) != nil || credential.RunID != id || credential.Token == "" || credential.Token == created.SubmissionCredential.Token {
			t.Fatal("credential recovery failed")
		}
		final := snapshot.(map[string]any)
		final["finishRun"] = true
		expect(call("POST", runPath+"/submissions"+project, "alice", "team-sandbox", "finish", credential.Token, final), 201)
		// Query exactly as a resume caller does, and verify limit=1 hides no duplicate.
		query := runs + project + "&sceneKey=recovery&businessId=" + url.QueryEscape(key)
		for _, suffix := range []string{"&limit=1", ""} {
			result := call("GET", query+suffix, "observer", "team-sandbox", "", "", nil)
			var page struct{ Items []runapp.PolicyRunSummary }
			if result.Code != 200 || json.Unmarshal(result.Body.Bytes(), &page) != nil || len(page.Items) != 1 {
				t.Fatal("expected one Run per resume context")
			}
			got := page.Items[0]
			if got.ID != id || got.BusinessID == nil || *got.BusinessID != key || got.SceneKey != "recovery" || got.Status != "FINISHED" || got.Result == nil || *got.Result != "PASS" || got.Decision == nil || *got.Decision != "ALLOW" || got.DecisionExpiresAt == nil {
				t.Fatal("unexpected resume verdict")
			}
		}
	})
}
