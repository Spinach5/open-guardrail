package storage

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"slices"
	"testing"
	"time"

	"github.com/alibaba/open-guardrail/internal/application/spec"
	"github.com/alibaba/open-guardrail/internal/domain/resource"
)

func TestResourceAdminInheritanceAndIsolation(t *testing.T) {
	for _, backend := range registeredDrivers() {
		t.Run(backend.name, func(t *testing.T) {
			testResourceAdminInheritanceAndIsolation(t, backend.name)
		})
	}
}

func TestSQLiteSceneDatetimeRoundTripInNonUTCZone(t *testing.T) {
	// Start with a non-UTC local zone without racing other goroutines using time.Now.
	if os.Getenv("TZ") != "Asia/Shanghai" {
		cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^"+t.Name()+"$")
		cmd.Env = append(os.Environ(), "TZ=Asia/Shanghai")
		if output, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("non-UTC SQLite test: %v\n%s", err, output)
		}
		return
	}

	store := identityStore(t, "sqlite")
	ctx := context.Background()
	service := spec.New(store.Specs())
	scope := spec.Scope{WorkspaceID: "default", ProjectID: "default", ActorID: "owner"}
	created, _, err := service.InitializeScene(ctx, scope, "local-time", "Local time", "Default", sampleSpec, "local-time")
	if err != nil {
		t.Fatal(err)
	}
	if created.Scene.CreatedAt == nil {
		t.Fatal("initialized scene has no creation time")
	}
	var raw string
	if err := store.db.QueryRowContext(ctx, "SELECT CAST(created_at AS TEXT) FROM scene WHERE scene_key='local-time'").Scan(&raw); err != nil {
		t.Fatal(err)
	}
	instant := time.Unix(*created.Scene.CreatedAt, 0)
	want := instant.In(time.FixedZone("UTC+8", 8*3600)).Format("2006-01-02 15:04:05")
	if raw != want || raw == instant.UTC().Format("2006-01-02 15:04:05") {
		t.Fatalf("SQLite stored %q, want non-UTC wall time %q", raw, want)
	}
	loaded, err := service.GetSceneModel(ctx, scope, "local-time")
	if err != nil || loaded.CreatedAt == nil || *loaded.CreatedAt != *created.Scene.CreatedAt {
		t.Fatalf("local SQLite datetime changed the API instant: %+v %v", loaded, err)
	}
}

func testResourceAdminInheritanceAndIsolation(t *testing.T, driver string) {
	store := identityStore(t, driver)
	ctx := context.Background()
	service := spec.New(store.Specs())
	owner := spec.Scope{WorkspaceID: "default", ProjectID: "default", ActorID: "owner"}
	first, _, err := service.InitializeScene(ctx, owner, "recovery", "Recovery", "Default", sampleSpec, "first")
	if err != nil {
		t.Fatal(err)
	}
	if driver == "sqlite" {
		if first.Scene.CreatedAt == nil {
			t.Fatal("initialized scene has no creation time")
		}
		var sceneCreatedAt string
		if err := store.db.QueryRowContext(ctx, "SELECT CAST(created_at AS TEXT) FROM scene WHERE scene_key='recovery'").Scan(&sceneCreatedAt); err != nil || sceneCreatedAt != time.Unix(*first.Scene.CreatedAt, 0).In(time.Local).Format("2006-01-02 15:04:05") {
			t.Fatalf("SQLite scene time is not stored in the local timezone: %q %v", sceneCreatedAt, err)
		}
		var storedType string
		var storedSecond int64
		if err := store.db.QueryRowContext(ctx, "SELECT typeof(created_at),unixepoch(created_at) FROM resource_admin WHERE resource_type='policy' AND resource_id=$1 AND actor_id='owner'", first.Policy.ID).Scan(&storedType, &storedSecond); err != nil || storedType != "text" || storedSecond <= 0 {
			t.Fatalf("administrator grant time is not a SQLite datetime: %s %d %v", storedType, storedSecond, err)
		}
	}
	second, _, err := service.InitializeScene(ctx, owner, "release", "Release", "Default", sampleSpec, "second")
	if err != nil {
		t.Fatal(err)
	}
	scene := spec.Target{ResourceType: spec.ResourceScene, ResourceID: "default:recovery"}
	policy := spec.Target{ResourceType: spec.ResourcePolicy, ResourceID: first.Policy.ID}
	platform := spec.Target{ResourceType: spec.ResourcePlatform, ResourceID: "platform"}
	workspace := spec.Target{ResourceType: spec.ResourceWorkspace, ResourceID: "default"}
	project := spec.Target{ResourceType: spec.ResourceProject, ResourceID: "default"}
	unrestricted := owner
	unrestricted.Unrestricted = true
	if _, err := service.SetResourceAdmins(ctx, unrestricted, platform, []string{"global"}); err != nil {
		t.Fatal(err)
	}
	if _, err := service.SetResourceAdmins(ctx, unrestricted, workspace, []string{"workspace-admin"}); err != nil {
		t.Fatal(err)
	}
	workspaceAdmin := owner
	workspaceAdmin.ActorID = "workspace-admin"
	if _, err := service.SetResourceAdmins(ctx, workspaceAdmin, project, []string{"project-admin"}); err != nil {
		t.Fatal(err)
	}
	projectAdmin := owner
	projectAdmin.ActorID = "project-admin"
	if _, err := service.SetResourceAdmins(ctx, projectAdmin, scene, []string{"scene-admin"}); err != nil {
		t.Fatal(err)
	}
	if _, err := service.SetResourceAdmins(ctx, unrestricted, policy, []string{"policy-admin"}); err != nil {
		t.Fatal(err)
	}
	global := owner
	global.ActorID = "global"
	if _, err := service.SetPolicyMaintainers(ctx, global, second.Policy.ID, []string{"global"}); err != nil {
		t.Fatal(err)
	}
	sceneAdmin := owner
	sceneAdmin.ActorID = "scene-admin"
	if _, err := service.SetPolicyMaintainers(ctx, sceneAdmin, first.Policy.ID, []string{"policy-admin"}); err != nil {
		t.Fatal(err)
	}
	if _, err := service.SetPolicyMaintainers(ctx, sceneAdmin, second.Policy.ID, []string{"scene-admin"}); !errors.Is(err, spec.ErrForbidden) {
		t.Fatalf("scene admin escaped scene: %v", err)
	}
	policyAdmin := owner
	policyAdmin.ActorID = "policy-admin"
	if _, err := service.SavePolicyDraft(ctx, policyAdmin, first.Policy.ID, sampleSpec); err != nil {
		t.Fatal(err)
	}
	if _, err := service.SetPolicyMaintainers(ctx, policyAdmin, second.Policy.ID, []string{"policy-admin"}); !errors.Is(err, spec.ErrForbidden) {
		t.Fatalf("policy admin escaped policy: %v", err)
	}
	ttl := int64(3600)
	if _, err := service.UpdateScene(ctx, policyAdmin, "recovery", &ttl, nil); !errors.Is(err, spec.ErrForbidden) {
		t.Fatalf("policy admin edited scene: %v", err)
	}
	sibling, created, err := service.CreatePolicy(ctx, policyAdmin, "recovery", "Other", "other")
	if err != nil || !created || !slices.Equal(sibling.Maintainers, []string{"policy-admin"}) {
		t.Fatalf("policy admin could not create unbound sibling: %+v %v", sibling, err)
	}
	bound, created, err := service.CreatePolicy(ctx, policyAdmin, "recovery", "Bound", "bound",
		resource.Reference{Kind: "application", ID: "7"})
	if err != nil || !created || !slices.Equal(bound.Maintainers, []string{"policy-admin"}) {
		t.Fatalf("policy admin could not create bound sibling: %+v %v", bound, err)
	}
	viewer := owner
	viewer.ActorID = "viewer"
	for _, ref := range []resource.Reference{
		{Kind: "application", ID: "7"},
		{Kind: "repository", ID: "team/repo"},
	} {
		if _, err := service.PutBinding(ctx, viewer, "recovery", spec.Binding{Resource: ref, PolicyID: sibling.ID}); err != nil {
			t.Fatalf("binding %s should not require scene administration: %v", ref.Kind, err)
		}
		if err := service.DeleteBinding(ctx, viewer, "recovery", ref); err != nil {
			t.Fatalf("unbinding %s should not require scene administration: %v", ref.Kind, err)
		}
	}
	if ids, err := service.ListResourceAdmins(ctx, scene); err != nil || !slices.Equal(ids, []string{"scene-admin"}) {
		t.Fatalf("direct scene admins: %v %v", ids, err)
	}
	if ids, err := service.ListAdminResources(ctx, "policy-admin", spec.ResourcePolicy); err != nil || len(ids) != 3 || !slices.Contains(ids, first.Policy.ID) || !slices.Contains(ids, sibling.ID) || !slices.Contains(ids, bound.ID) {
		t.Fatalf("reverse lookup: %v %v", ids, err)
	}
	if ok, err := service.CanAdmin(ctx, policyAdmin, spec.PolicyChain(owner, "recovery", first.Policy.ID)); err != nil || !ok {
		t.Fatalf("policy admin denied: %v %v", ok, err)
	}
	var platformAuditCount int
	if err := store.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM audit_event WHERE event_type='resource_admins_updated' AND resource_type='platform' AND workspace_id IS NULL AND project_id IS NULL").Scan(&platformAuditCount); err != nil || platformAuditCount != 1 {
		t.Fatalf("platform audit scope not null: count=%d err=%v", platformAuditCount, err)
	}
	var workspaceAuditCount int
	if err := store.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM audit_event WHERE event_type='resource_admins_updated' AND resource_type='workspace' AND workspace_id IS NOT NULL AND project_id IS NULL").Scan(&workspaceAuditCount); err != nil || workspaceAuditCount != 1 {
		t.Fatalf("workspace audit scope mismatch: count=%d err=%v", workspaceAuditCount, err)
	}
	for _, tc := range []struct {
		eventType    string
		resourceType string
		want         int
	}{
		{"resource_admins_updated", "project", 1},
		{"resource_admins_updated", "scene", 1},
		{"policy_maintainers_updated", "policy", 2},
	} {
		var count int
		if err := store.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM audit_event WHERE event_type=$1 AND resource_type=$2 AND workspace_id IS NOT NULL AND project_id IS NOT NULL", tc.eventType, tc.resourceType).Scan(&count); err != nil || count != tc.want {
			t.Fatalf("%s audit scope mismatch: count=%d want=%d err=%v", tc.resourceType, count, tc.want, err)
		}
	}
}
