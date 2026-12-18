package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/alibaba/open-guardrail/internal/adapters/storage"
	"github.com/alibaba/open-guardrail/internal/application/spec"
	"github.com/alibaba/open-guardrail/internal/config"
)

func TestTrustedOperatorSeparatesSpecMaintainers(t *testing.T) {
	store, err := storage.Open(context.Background(), config.Config{DataDir: t.TempDir(), Database: config.Database{Driver: "sqlite"}})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	handler := New(store, Options{TrustedOperatorNamespace: "example", Origin: "https://guardrail.example", ModelSpecs: spec.New(store.Specs())})
	call := func(method, path, user string, body any, edit func(*http.Request)) *httptest.ResponseRecorder {
		t.Helper()
		var data []byte
		if body != nil {
			data, _ = json.Marshal(body)
			var fields map[string]any
			json.Unmarshal(data, &fields)
			fields["operator"] = user
			data, _ = json.Marshal(fields)
		}
		request := httptest.NewRequest(method, "https://guardrail.example"+path, bytes.NewReader(data))
		request.Header.Set("Content-Type", "application/json")
		request.Header.Set("X-Guardrail-CSRF", "1")
		if body == nil {
			request.Header.Set("X-Operator", user)
		}
		request.Header.Set("Idempotency-Key", strings.ReplaceAll(user+path, "/", "-"))
		if edit != nil {
			edit(request)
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
	for _, user := range []string{"", " bad ", "a:b", strings.Repeat("1", 65)} {
		expect(call("GET", "/api/v1alpha1/scenes", user, nil, nil), 400)
	}
	// No caller registry or token verification: any valid supplied operator is trusted.
	expect(call("GET", "/api/v1alpha1/scenes", "other-user", nil, func(r *http.Request) {
		r.Header.Set("Authorization", "Bearer ignored")
		r.Header.Set("identity-account-name", "not-registered")
		r.Header.Set("identity-account-token", "not-verified")
	}), 200)
	expect(call("GET", "/api/v1alpha1/scenes", "100001", nil, func(r *http.Request) { r.Header.Add("X-Operator", "100002") }), 400)
	expect(call("POST", "/api/v1alpha1/scenes/recovery:initialize", "100001", map[string]string{"name": "Recovery"}, func(r *http.Request) { r.Header.Set("X-Operator", "100002") }), 400)
	expect(call("POST", "/api/v1alpha1/scenes/recovery:initialize", "100001", map[string]string{"name": "Recovery"}, func(r *http.Request) {
		r.Body = io.NopCloser(strings.NewReader(`{"operator":"100001","operator":"100002"}`))
	}), 400)
	expect(call("GET", "/api/v1alpha1/auth/session", "100001", nil, nil), 404)
	capabilities := call("GET", "/api/v1alpha1/meta/capabilities", "", nil, nil)
	expect(capabilities, 200)
	if !strings.Contains(capabilities.Body.String(), `"trusted-operator"`) || strings.Contains(capabilities.Body.String(), `"external-identity"`) || strings.Contains(capabilities.Body.String(), `"local-administrator"`) {
		t.Fatal("incorrect access mode advertised")
	}

	initialized := call("POST", "/api/v1alpha1/scenes/recovery:initialize", "100001", map[string]string{"name": "Recovery", "defaultPolicyName": "Default", "yaml": sampleHTTPSpec}, nil)
	expect(initialized, 201)
	var scene spec.InitializedScene
	if json.Unmarshal(initialized.Body.Bytes(), &scene) != nil || !scene.Policy.CanMaintain("100001") || scene.Policy.CanMaintain("100002") {
		t.Fatalf("wrong creator: %s", initialized.Body.String())
	}
	created := call("POST", "/api/v1alpha1/scenes/recovery/policies", "100002", map[string]string{"name": "Bob's Spec"}, func(r *http.Request) {
		r.Header.Set("X-Operator", "100002")
		r.Body = io.NopCloser(strings.NewReader(`{"name":"Bob's Spec"}`))
	})
	expect(created, 201)
	var bobPolicy spec.Policy
	if err := json.Unmarshal(created.Body.Bytes(), &bobPolicy); err != nil || !bobPolicy.CanMaintain("100002") || bobPolicy.CanMaintain("100001") {
		t.Fatalf("new policy should belong to its creator: %s: %v", created.Body.String(), err)
	}
	boundCreated := call("POST", "/api/v1alpha1/scenes/recovery/policies", "100002", map[string]any{
		"name":     "Bob's Bound Spec",
		"resource": map[string]string{"kind": "application", "id": "7"},
	}, func(r *http.Request) {
		r.Header.Set("Idempotency-Key", "bob-bound-policy")
	})
	expect(boundCreated, 201)
	var bobBoundPolicy spec.Policy
	if err := json.Unmarshal(boundCreated.Body.Bytes(), &bobBoundPolicy); err != nil || !bobBoundPolicy.CanMaintain("100002") || bobBoundPolicy.CanMaintain("100001") {
		t.Fatalf("new bound policy should belong to its creator: %s: %v", boundCreated.Body.String(), err)
	}
	expect(call("PUT", "/api/v1alpha1/scenes/recovery/bindings/application/7", "100002", map[string]string{"policyId": bobPolicy.ID}, nil), 200)
	expect(call("DELETE", "/api/v1alpha1/scenes/recovery/bindings/application/7", "100002", nil, nil), 204)
	expect(call("PUT", "/api/v1alpha1/scenes/recovery/default-policy", "100002", map[string]any{
		"policyId":                bobPolicy.ID,
		"expectedDefaultPolicyId": scene.Policy.ID,
	}, nil), 403)
	aPath := "/api/v1alpha1/policies/" + scene.Policy.ID
	expect(call("PUT", aPath+"/draft", "100002", map[string]string{"yaml": sampleHTTPSpec}, nil), 403)
	expect(call("POST", aPath+"/revisions", "100002", map[string]string{"yaml": sampleHTTPSpec}, nil), 403)
	expect(call("PUT", aPath+"/active-revision", "100002", map[string]any{"policyRevisionId": scene.Revision.ID, "expectedActiveRevisionId": scene.Revision.ID}, nil), 403)
	expect(call("PUT", aPath+"/maintainers", "100002", map[string]any{"maintainers": []string{"100002"}}, nil), 403)
	expect(call("PUT", aPath+"/maintainers", "100001", map[string]any{"maintainers": []string{"100001", "100002"}}, nil), 200)
	expect(call("PUT", aPath+"/draft", "100002", map[string]string{"yaml": sampleHTTPSpec}, nil), 200)
	expect(call("PUT", aPath+"/maintainers", "100001", map[string]any{"maintainers": []string{"100001"}}, nil), 200)
	expect(call("PUT", aPath+"/draft", "100002", map[string]string{"yaml": sampleHTTPSpec}, nil), 403)
}

func TestTrustedOperatorSpecRequestSize(t *testing.T) {
	store, err := storage.Open(context.Background(), config.Config{DataDir: t.TempDir(), Database: config.Database{Driver: "sqlite"}})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	handler := New(store, Options{TrustedOperatorNamespace: "example", Origin: "https://guardrail.example", ModelSpecs: spec.New(store.Specs())})
	call := func(method, path string, body map[string]string, want int) []byte {
		t.Helper()
		data, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest(method, "https://guardrail.example/api/v1alpha1/workspaces/default"+path, bytes.NewReader(data))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Guardrail-CSRF", "1")
		req.Header.Set("X-Operator", "100001")
		req.Header.Set("Idempotency-Key", strings.ReplaceAll(path, "/", "-")[1:])
		out := httptest.NewRecorder()
		handler.ServeHTTP(out, req)
		if out.Code != want {
			t.Fatalf("%s %s: got %d, want %d", method, path, out.Code, want)
		}
		return out.Body.Bytes()
	}
	prefix := sampleHTTPSpec + "\n# 中文"
	yaml := prefix + strings.Repeat("x", (1<<20)-len(prefix))
	raw := call("POST", "/scenes/size:initialize", map[string]string{"name": "Size", "defaultPolicyName": "Default", "yaml": yaml}, 201)
	var scene spec.InitializedScene
	if err := json.Unmarshal(raw, &scene); err != nil || scene.Revision.YAML != yaml {
		t.Fatal("initialization did not return the full Spec")
	}
	path := "/policies/" + scene.Policy.ID
	call("PUT", path+"/draft", map[string]string{"yaml": yaml}, 200)
	call("POST", path+"/draft:publish", map[string]string{"yaml": yaml}, 201)
	call("POST", path+"/revisions", map[string]string{"yaml": yaml + "x"}, 422)
}

func TestTrustedOperatorUsesRawOperatorID(t *testing.T) {
	ctx := context.Background()
	store, err := storage.Open(ctx, config.Config{DataDir: t.TempDir(), Database: config.Database{Driver: "sqlite"}})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	models := spec.New(store.Specs())
	handler := New(store, Options{TrustedOperatorNamespace: "example", Origin: "https://guardrail.example", ModelSpecs: models})
	call := func(method, path, operator string, body any) *httptest.ResponseRecorder {
		t.Helper()
		var data []byte
		if body != nil {
			data, _ = json.Marshal(body)
		}
		request := httptest.NewRequest(method, "https://guardrail.example"+path, bytes.NewReader(data))
		request.Header.Set("Content-Type", "application/json")
		request.Header.Set("X-Operator", operator)
		request.Header.Set("X-Guardrail-CSRF", "1")
		request.Header.Set("Idempotency-Key", "operator-id-1")
		out := httptest.NewRecorder()
		handler.ServeHTTP(out, request)
		return out
	}
	if out := call("GET", "/api/v1alpha1/scenes", "service-account", nil); out.Code != 200 {
		t.Fatalf("valid operator rejected: %d", out.Code)
	}
	initialized := call("POST", "/api/v1alpha1/scenes/recovery:initialize", "100001",
		map[string]string{"name": "Recovery", "defaultPolicyName": "Default", "yaml": sampleHTTPSpec})
	if initialized.Code != 201 {
		t.Fatalf("initialize returned %d: %s", initialized.Code, initialized.Body.String())
	}
	var scene spec.InitializedScene
	if err := json.Unmarshal(initialized.Body.Bytes(), &scene); err != nil {
		t.Fatal(err)
	}
	if !scene.Policy.CanMaintain("100001") || scene.Policy.CanMaintain("100002") || scene.Policy.CanMaintain("example:100001") ||
		scene.Scene.CreatedBy == nil || *scene.Scene.CreatedBy != "100001" || scene.Revision.UpdatedBy != "100001" {
		t.Fatalf("creator is not the supplied operator: %s", initialized.Body.String())
	}
	path := "/api/v1alpha1/policies/" + scene.Policy.ID
	if out := call("PUT", path+"/maintainers", "100001", map[string]any{"maintainers": []string{"example:100001"}}); out.Code != 400 {
		t.Fatalf("namespaced maintainer accepted: %d", out.Code)
	}
	if _, err := models.SetPolicyMaintainers(ctx, spec.Scope{WorkspaceID: "default", ProjectID: "default", ActorID: "100001"},
		scene.Policy.ID, []string{"example:100001"}); err != nil {
		t.Fatal(err)
	}
	stored := call("GET", path, "100001", nil)
	var policy spec.Policy
	if stored.Code != 200 || json.Unmarshal(stored.Body.Bytes(), &policy) != nil || len(policy.Maintainers) != 1 || policy.Maintainers[0] != "example:100001" {
		t.Fatalf("stored maintainer was rewritten: %d: %s", stored.Code, stored.Body.String())
	}
	if _, err := models.SetResourceAdmins(ctx, spec.Scope{WorkspaceID: "default", ProjectID: "default", ActorID: "100001"},
		spec.Target{ResourceType: spec.ResourceScene, ResourceID: "default:recovery"}, []string{"100002"}); err != nil {
		t.Fatal(err)
	}
	if out := call("PUT", path+"/draft", "100001", map[string]string{"yaml": sampleHTTPSpec}); out.Code != 403 {
		t.Fatalf("prefixed maintainer unexpectedly authorized bare operator: %d: %s", out.Code, out.Body.String())
	}
}
