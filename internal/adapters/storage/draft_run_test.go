package storage

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	runapp "github.com/alibaba/open-guardrail/internal/application/run"
	"github.com/alibaba/open-guardrail/internal/application/spec"
	"github.com/alibaba/open-guardrail/internal/domain/resource"
	rundomain "github.com/alibaba/open-guardrail/internal/domain/run"
)

func TestDraftBindingRunKeepsItsSpec(t *testing.T) {
	for _, backend := range registeredDrivers() {
		t.Run(backend.name, func(t *testing.T) {
			ctx := context.Background()
			store := identityStore(t, backend.name)
			scope := spec.Scope{WorkspaceID: "default", ProjectID: "default", ActorID: "admin"}
			service := spec.New(store.Specs())
			// A published Run must preserve YAML beyond the old MySQL TEXT limit.
			source := sampleSpec + "\n# " + strings.Repeat("中", 24000)
			initial, _, err := service.InitializeScene(ctx, scope, "recovery", "Recovery", "Policy", source, "init")
			if err != nil {
				t.Fatal(err)
			}
			runScope := runapp.Scope{WorkspaceID: "default", ProjectID: "default", ActorID: "admin"}
			published, created, err := store.Runs().CreatePolicyRun(ctx, runScope, runapp.PolicyRunCreateInput{
				SceneKey: "recovery", ChangeSetJSON: "{}", ChangeSetDigest: strings.Repeat("a", 64),
				RequestDigest: strings.Repeat("b", 64), SubmissionTokenHash: strings.Repeat("e", 64),
				IdempotencyKey: "published", Now: time.Now().Unix(),
			})
			if err != nil || !created {
				t.Fatalf("published Run: %+v created=%v err=%v", published, created, err)
			}
			var canonical string
			if err := store.db.QueryRowContext(ctx, "SELECT canonical_json FROM policy_revision WHERE policy_revision_id=$1", initial.Revision.ID).Scan(&canonical); err != nil {
				t.Fatal(err)
			}
			var publishedYAML, publishedCanonical string
			if err := store.db.QueryRowContext(ctx, "SELECT spec_yaml,spec_canonical_json FROM guardrail_run WHERE run_id=$1", published.ID).Scan(&publishedYAML, &publishedCanonical); err != nil || publishedYAML != source || publishedCanonical != canonical {
				t.Fatalf("published Run Spec was not frozen: err=%v", err)
			}
			firstYAML := sampleSpec
			secondYAML := strings.Replace(sampleSpec, "id: readiness", "id: readiness-new", 1)
			draft, err := service.SavePolicyDraft(ctx, scope, initial.Policy.ID, firstYAML)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := store.db.ExecContext(ctx, "UPDATE policy_revision SET updated_by=$1,updated_at=$2,metadata_json=$3 WHERE policy_revision_id=$4", "editor-a", store.driver.storedTime(11), `{"source":"draft-a"}`, draft.ID); err != nil {
				t.Fatal(err)
			}
			ref := resource.Reference{Kind: "application", ID: "test-app"}
			binding := spec.Binding{Resource: ref, PolicyID: initial.Policy.ID, PolicyRevisionID: &draft.ID}
			if _, err := store.Specs().PutBindingWithOptions(ctx, scope, "recovery", binding, spec.BindingWriteOptions{}); !errors.Is(err, spec.ErrInvalid) {
				t.Fatalf("draft bound without opt-in: %v", err)
			}
			if _, err := store.Specs().PutBindingWithOptions(ctx, scope, "recovery", binding, spec.BindingWriteOptions{AllowDraft: true}); err != nil {
				t.Fatal(err)
			}
			create := func(key string) runapp.PolicyRun {
				t.Helper()
				tokenHash := strings.Repeat("c", 64)
				if key == "second" {
					tokenHash = strings.Repeat("d", 64)
				}
				run, created, err := store.Runs().CreatePolicyRun(ctx, runScope, runapp.PolicyRunCreateInput{
					SceneKey: "recovery", ResourceGroups: [][]resource.Reference{{ref}}, ChangeSetJSON: "{}",
					ChangeSetDigest: strings.Repeat("a", 64), RequestDigest: strings.Repeat("b", 64),
					SubmissionTokenHash: tokenHash, IdempotencyKey: key, Now: time.Now().Unix(),
				})
				if err != nil || !created || run.Selection == nil || run.Selection.RevisionStatus != "DRAFT" {
					t.Fatalf("draft Run: %+v created=%v err=%v", run, created, err)
				}
				return run
			}
			first := create("first")
			if _, err := store.db.ExecContext(ctx, "UPDATE guardrail_run SET `spec_yaml`=$1 WHERE run_id=$2", secondYAML, first.ID); err == nil {
				t.Fatal("quoted frozen YAML assignment was accepted")
			}
			if _, err := store.db.ExecContext(ctx, "UPDATE guardrail_run SET `spec_canonical_json`=$1 WHERE run_id=$2", "{}", first.ID); err == nil {
				t.Fatal("quoted frozen canonical Spec assignment was accepted")
			}
			if _, err := service.SavePolicyDraft(ctx, scope, initial.Policy.ID, secondYAML); err != nil {
				t.Fatal(err)
			}
			if _, err := store.db.ExecContext(ctx, "UPDATE policy_revision SET updated_by=$1,updated_at=$2,metadata_json=$3 WHERE policy_revision_id=$4", "editor-b", store.driver.storedTime(22), `{"source":"draft-b"}`, draft.ID); err != nil {
				t.Fatal(err)
			}
			second := create("second")
			if first.SpecDigest == second.SpecDigest {
				t.Fatal("draft edit did not change the Run snapshot")
			}
			if _, _, err := service.PublishPolicyRevision(ctx, scope, initial.Policy.ID, secondYAML, "publish", true); err != nil {
				t.Fatal(err)
			}
			for _, item := range []struct {
				run  runapp.PolicyRun
				yaml string
			}{{first, firstYAML}, {second, secondYAML}} {
				revision, err := store.Runs().GetRunPolicyRevision(ctx, runScope, item.run.ID)
				if err != nil || revision.Status != "DRAFT" || revision.YAML != item.yaml || revision.Digest == nil || *revision.Digest != item.run.SpecDigest || revision.RevisionNumber != nil || len(revision.Metadata) != 0 {
					t.Fatalf("Run revision changed after publish: %+v %v", revision, err)
				}
				report, err := runapp.New(store.Runs()).Report(ctx, runScope, item.run.ID)
				if err != nil || report.Revision.Status != "DRAFT" || report.Revision.Digest != item.run.SpecDigest {
					t.Fatalf("draft Run report: %+v %v", report, err)
				}
			}
			submissionScope := runScope
			submissionScope.SubmissionCredentialHash = strings.Repeat("c", 64)
			oldCheck := rundomain.SubmissionSnapshot{Verdict: "PASS", Summary: "ok", Checks: []rundomain.CheckSnapshot{{CheckID: "readiness", Verdict: "PASS", Summary: "ok", Evidence: []rundomain.Observation{{RequirementID: "health", ObservedAt: "2026-11-26T00:00:00Z", QuerySummary: "checked", ResultSummary: "ok"}}}}}
			if _, _, err := store.Runs().SubmitSnapshot(ctx, submissionScope, first.ID, runapp.SnapshotSubmitInput{IdempotencyKey: "old", Snapshot: oldCheck, Now: fixedRunTime(time.Now().Unix())}); err != nil {
				t.Fatalf("old Run lost its draft snapshot: %v", err)
			}
			submissionScope.SubmissionCredentialHash = strings.Repeat("d", 64)
			if _, _, err := store.Runs().SubmitSnapshot(ctx, submissionScope, second.ID, runapp.SnapshotSubmitInput{IdempotencyKey: "new", Snapshot: oldCheck, Now: fixedRunTime(time.Now().Unix())}); err == nil {
				t.Fatal("new Run accepted an old draft check")
			}
		})
	}
}
