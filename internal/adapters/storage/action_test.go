package storage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/alibaba/open-guardrail/extension/resource"
	runapp "github.com/alibaba/open-guardrail/internal/application/run"
	"github.com/alibaba/open-guardrail/internal/application/spec"
	rundomain "github.com/alibaba/open-guardrail/internal/domain/run"
)

// Advance only the creation clock so expiry tests preserve immutable Run rows.
type actionClock struct {
	*Runs
	now int64
}

func (r actionClock) CreatePolicyRun(ctx context.Context, scope runapp.Scope, input runapp.PolicyRunCreateInput) (runapp.PolicyRun, bool, error) {
	input.Now = r.now
	return r.Runs.CreatePolicyRun(ctx, scope, input)
}

func TestActionChecksPersistentGenerations(t *testing.T) {
	for _, backend := range registeredDrivers() {
		t.Run(backend.name, func(t *testing.T) {
			store := identityStore(t, backend.name)
			ctx := context.Background()
			for _, query := range []string{
				"INSERT INTO workspace(workspace_id,name) VALUES('w','w')",
				"INSERT INTO project(project_id,workspace_id,name) VALUES('p',(SELECT id FROM workspace WHERE workspace_id='w'),'p')",
			} {
				if _, err := store.db.ExecContext(ctx, query); err != nil {
					t.Fatal(err)
				}
			}
			scope := runapp.Scope{WorkspaceID: "w", ProjectID: "p", ActorID: "actor"}
			rules := []resource.Reference{{Kind: "application", ID: "7"}}
			if _, _, err := spec.New(store.Specs()).InitializeSceneWithPlugins(ctx,
				spec.Scope{WorkspaceID: "w", ProjectID: "p", ActorID: "actor", Unrestricted: true},
				"recovery", "Recovery", "default", sampleSpec, "init", nil); err != nil {
				t.Fatal(err)
			}
			lookup := func(ctx context.Context, scope runapp.Scope, scene string) (runapp.ScenePlugins, error) {
				return runapp.ScenePlugins{}, nil
			}
			service := runapp.New(store.Runs()).WithScenePlugins(lookup)
			input := runapp.CheckActionInput{SceneKey: "recovery", Resources: []resource.Reference{rules[0]}, BusinessID: "release-1", ChangeSet: json.RawMessage(`{"version":1}`)}
			first, err := service.CheckAction(ctx, scope, input)
			if err != nil || first.Outcome != "NEED_EVIDENCE" || first.Replayed || first.SubmissionCredential == nil || first.Run == nil {
				t.Fatalf("first: %+v %v", first, err)
			}
			// Ordinary creates must not replay the action even for an identical request digest.
			ordinary := runapp.CreateInput{SceneKey: input.SceneKey, BusinessID: input.BusinessID, ChangeSet: input.ChangeSet, IdempotencyKey: "ordinary-1"}
			plain, created, token, err := service.Create(ctx, scope, ordinary)
			if err != nil || !created || token == "" || plain.ID == first.Run.ID {
				t.Fatalf("ordinary create after action: created=%t err=%v", created, err)
			}
			// A fresh service instance must reuse durable state without rotating tokens.
			restarted := runapp.New(store.Runs()).WithScenePlugins(lookup)
			replay, err := restarted.CheckAction(ctx, scope, input)
			if err != nil || !replay.Replayed || replay.Run.ID != first.Run.ID || replay.SubmissionCredential != nil {
				t.Fatalf("restart: %+v %v", replay, err)
			}
			otherOpen := scope
			otherOpen.ActorID = "other-operator"
			sharedOpen, err := restarted.CheckAction(ctx, otherOpen, input)
			if err != nil || !sharedOpen.Replayed || sharedOpen.Run.ID != first.Run.ID || sharedOpen.SubmissionCredential != nil {
				t.Fatalf("open assessment cross-operator reuse: %+v %v", sharedOpen, err)
			}
			submissionScope, err := service.Authenticate(ctx, first.Run.ID, first.SubmissionCredential.Token)
			if err != nil {
				t.Fatal(err)
			}
			_, _, err = service.Submit(ctx, submissionScope, first.Run.ID, "final", rundomain.SubmissionSnapshot{
				FinishRun: true, Verdict: "PASS", Summary: "Healthy",
				Checks: []rundomain.CheckSnapshot{{CheckID: "readiness", Verdict: "PASS", Summary: "Healthy", Evidence: []rundomain.Observation{{RequirementID: "health", ObservedAt: time.Now().UTC().Format(time.RFC3339Nano), QuerySummary: "health", ResultSummary: "healthy"}}}},
			})
			if err != nil {
				t.Fatal(err)
			}
			allowed, err := service.CheckAction(ctx, scope, input)
			if err != nil || allowed.Outcome != "ALLOW" || allowed.FinalSubmission != nil || allowed.Run.ID != first.Run.ID {
				t.Fatalf("allow: %+v %v", allowed, err)
			}
			for _, change := range []string{`{"batch":2}`, `{"version":2}`} {
				changed := input
				changed.ChangeSet = json.RawMessage(change)
				out, err := service.CheckAction(ctx, scope, changed)
				if err != nil || out.Outcome != "NEED_EVIDENCE" || out.Run.ID == first.Run.ID {
					t.Fatalf("changed identity: %+v %v", out, err)
				}
			}
			// Both endpoints share a business ID. Only the caller key replays this ordinary Run.
			got, created, token, err := service.Create(ctx, scope, ordinary)
			if err != nil || created || token != "" || got.ID != plain.ID {
				t.Fatalf("ordinary retry: %s %t %v", got.ID, created, err)
			}
			ordinary.IdempotencyKey = "ordinary-2"
			if got, created, _, err := service.Create(ctx, scope, ordinary); err != nil || !created || got.ID == plain.ID || got.ID == first.Run.ID {
				t.Fatalf("new key: %s %t %v", got.ID, created, err)
			}
			var key string
			if err := store.db.QueryRowContext(ctx, "SELECT idempotency_key FROM guardrail_run WHERE run_id=$1", first.Run.ID).Scan(&key); err != nil {
				t.Fatal(err)
			}
			ordinary.IdempotencyKey = key
			if _, _, _, err := service.Create(ctx, scope, ordinary); !errors.Is(err, runapp.ErrInvalid) {
				t.Fatalf("reserved key: %v", err)
			}
			// A missing fallback disables even a cached ALLOW.
			if _, err := store.db.ExecContext(ctx, "UPDATE scene SET default_policy_id=NULL WHERE scene_key=$1", input.SceneKey); err != nil {
				t.Fatal(err)
			}
			specScope := spec.Scope{WorkspaceID: "w", ProjectID: "p", ActorID: "actor", Unrestricted: true}
			defaultID := first.Run.PolicyID
			disabled, err := service.CheckAction(ctx, scope, input)
			if err != nil || disabled.Outcome != "NOT_ENABLED" || disabled.Run != nil {
				t.Fatalf("cleared default must disable cached allow: %+v %v", disabled, err)
			}
			if _, err := spec.New(store.Specs()).PutBinding(ctx, specScope, "recovery", spec.Binding{Resource: rules[0], PolicyID: defaultID}); err != nil {
				t.Fatal(err)
			}
			followed, err := service.CheckAction(ctx, scope, input)
			if err != nil || followed.Outcome != "ALLOW" || followed.Run.ID != first.Run.ID {
				t.Fatalf("explicit policy binding: %+v %v", followed, err)
			}
			// Expiry creates just one successor, even with simultaneous requests.
			clock := actionClock{Runs: store.Runs(), now: *allowed.Run.DecisionExpiresAt}
			const workers = 8
			results := make(chan string, workers)
			credentials := make(chan struct{}, workers)
			failures := make(chan error, workers)
			var wg sync.WaitGroup
			for n := 0; n < workers; n++ {
				wg.Add(1)
				go func() {
					defer wg.Done()
					attempt := input
					attempt.References = []resource.RunReference{{Kind: "request", ID: fmt.Sprintf("request-%d", n)}}
					out, err := runapp.New(clock).WithScenePlugins(lookup).CheckAction(ctx, scope, attempt)
					if err != nil {
						failures <- err
						return
					}
					if out.Run == nil {
						failures <- fmt.Errorf("missing Run")
						return
					}
					results <- out.Run.ID
					if out.SubmissionCredential != nil {
						credentials <- struct{}{}
					}
				}()
			}
			wg.Wait()
			close(results)
			close(failures)
			for err := range failures {
				t.Error(err)
			}
			winner := ""
			for id := range results {
				if winner != "" && id != winner {
					t.Fatalf("multiple generations: %s %s", winner, id)
				}
				winner = id
			}
			if winner == "" {
				t.Fatal("no successful concurrent check")
			}
			if len(credentials) != 1 {
				t.Fatalf("concurrent creation issued %d credentials", len(credentials))
			}

			if winner == first.Run.ID {
				t.Fatal("expired decision was reused")
			}
			pending, err := service.Get(ctx, scope, winner)
			if err != nil {
				t.Fatal(err)
			}
			clock.now = pending.DeadlineAt
			renewed, err := runapp.New(clock).WithScenePlugins(lookup).CheckAction(ctx, scope, input)
			if err != nil || renewed.Run == nil || renewed.Run.ID == winner || renewed.Replayed || renewed.SubmissionCredential == nil {
				t.Fatalf("expired OPEN: %v", err)
			}
			persisted, err := service.Get(ctx, scope, winner)
			if err != nil || persisted.Status != "EXPIRED" {
				t.Fatalf("previous generation: %s %v", persisted.Status, err)
			}
		})
	}
}

func TestActionChecksSeparatePolicyAssessments(t *testing.T) {
	for _, backend := range registeredDrivers() {
		t.Run(backend.name, func(t *testing.T) {
			store := identityStore(t, backend.name)
			ctx := context.Background()
			scope := spec.Scope{WorkspaceID: "default", ProjectID: "default", ActorID: "admin"}
			specs := spec.New(store.Specs())
			initial, _, err := specs.InitializeScene(ctx, scope, "recovery", "Recovery", "default", sampleSpec, "init")
			if err != nil {
				t.Fatal(err)
			}
			other, _, err := specs.CreatePolicy(ctx, scope, "recovery", "other", "other-policy")
			if err != nil {
				t.Fatal(err)
			}
			otherRev, _, err := specs.PublishPolicyRevision(ctx, scope, other.ID, strings.Replace(sampleSpec, "name: recovery", "name: other", 1), "other-revision", false)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := specs.ActivatePolicyRevision(ctx, scope, other.ID, otherRev.ID, nil); err != nil {
				t.Fatal(err)
			}
			a := resource.Reference{Kind: "application", ID: "a"}
			b := resource.Reference{Kind: "application", ID: "b"}
			for _, binding := range []spec.Binding{{Resource: a, PolicyID: initial.Policy.ID}, {Resource: b, PolicyID: other.ID}} {
				if _, err := specs.PutBinding(ctx, scope, "recovery", binding); err != nil {
					t.Fatal(err)
				}
			}
			service := runapp.New(store.Runs()).WithScenePlugins(func(context.Context, runapp.Scope, string) (runapp.ScenePlugins, error) {
				return runapp.ScenePlugins{}, nil
			})
			runScope := runapp.Scope{WorkspaceID: scope.WorkspaceID, ProjectID: scope.ProjectID, ActorID: "operator"}
			in := runapp.CheckActionInput{SceneKey: "recovery", BusinessID: "same-deployment", Resources: []resource.Reference{a}, ChangeSet: json.RawMessage(`{"batch":1}`)}
			first, err := service.CheckAction(ctx, runScope, in)
			if err != nil || first.Run == nil || first.SubmissionCredential == nil {
				t.Fatalf("first: %+v %v", first, err)
			}
			secondInput := in
			secondInput.Resources = []resource.Reference{b}
			second, err := service.CheckAction(ctx, runScope, secondInput)
			if err != nil || second.Run == nil || second.Run.PolicyID != other.ID || second.Run.ID == first.Run.ID || second.Outcome != "NEED_EVIDENCE" || second.Replayed || second.SubmissionCredential == nil {
				t.Fatalf("expected separate assessment for policy B: %v", err)
			}
			submissionScope, err := service.Authenticate(ctx, first.Run.ID, first.SubmissionCredential.Token)
			if err != nil {
				t.Fatal(err)
			}
			if _, _, err := service.Submit(ctx, submissionScope, first.Run.ID, "final", rundomain.SubmissionSnapshot{FinishRun: true, Verdict: "PASS", Summary: "healthy", Checks: []rundomain.CheckSnapshot{{CheckID: "readiness", Verdict: "PASS", Summary: "healthy", Evidence: []rundomain.Observation{{RequirementID: "health", ObservedAt: time.Now().UTC().Format(time.RFC3339Nano), QuerySummary: "health", ResultSummary: "healthy"}}}}}); err != nil {
				t.Fatal(err)
			}
			if out, err := service.CheckAction(ctx, runScope, secondInput); err != nil || out.Outcome != "NEED_EVIDENCE" || !out.Replayed || out.Run == nil || out.Run.ID != second.Run.ID || out.SubmissionCredential != nil {
				t.Fatalf("cross-policy ALLOW reuse: %+v %v", out, err)
			}
			// Different lookup resources selecting the same policy remain compatible.
			same := in
			same.Resources = []resource.Reference{{Kind: "application", ID: "unbound"}}
			if out, err := service.CheckAction(ctx, runScope, same); err != nil || out.Outcome != "ALLOW" || out.Run.ID != first.Run.ID {
				t.Fatalf("compatible fallback: %+v %v", out, err)
			}
			// Active-revision movement does not silently replace a frozen revision.
			next, _, err := specs.PublishPolicyRevision(ctx, scope, initial.Policy.ID, sampleSpec, "next-revision", false)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := specs.ActivatePolicyRevision(ctx, scope, initial.Policy.ID, next.ID, &initial.Revision.ID); err != nil {
				t.Fatal(err)
			}
			if out, err := service.CheckAction(ctx, runScope, in); err != nil || out.Outcome != "ALLOW" || out.Run.PolicyRevisionID != initial.Revision.ID {
				t.Fatalf("unpinned policy replaced frozen revision: %+v %v", out, err)
			}
			if _, err := specs.PutBinding(ctx, scope, "recovery", spec.Binding{Resource: a, PolicyID: initial.Policy.ID, PolicyRevisionID: &next.ID}); err != nil {
				t.Fatal(err)
			}
			pinned, err := service.CheckAction(ctx, runScope, in)
			if err != nil || pinned.Outcome != "NEED_EVIDENCE" || pinned.Replayed || pinned.SubmissionCredential == nil || pinned.Run == nil || pinned.Run.PolicyRevisionID != next.ID || pinned.Run.ID == first.Run.ID {
				t.Fatalf("expected new pinned assessment: %v", err)
			}
			if _, err := specs.PutBinding(ctx, scope, "recovery", spec.Binding{Resource: a, PolicyID: initial.Policy.ID, PolicyRevisionID: &initial.Revision.ID}); err != nil {
				t.Fatal(err)
			}
			if out, err := service.CheckAction(ctx, runScope, in); err != nil || out.Outcome != "NEED_EVIDENCE" || out.Replayed || out.Run == nil || out.Run.PolicyRevisionID != initial.Revision.ID || out.Run.ID == first.Run.ID || out.Run.ID == pinned.Run.ID {
				t.Fatalf("changing a pin must not replay the unpinned ALLOW: %v", err)
			}
			secondInput.ChangeSet = json.RawMessage(`{"target":"b","batch":2}`)
			if out, err := service.CheckAction(ctx, runScope, secondInput); err != nil || out.Outcome != "NEED_EVIDENCE" || out.Run.PolicyID != other.ID || out.Run.ID == first.Run.ID {
				t.Fatalf("new business context: %+v %v", out, err)
			}
			if _, err := specs.PutBinding(ctx, scope, "recovery", spec.Binding{Resource: a, PolicyID: other.ID}); err != nil {
				t.Fatal(err)
			}
			if out, err := service.CheckAction(ctx, runScope, in); err != nil || !out.Replayed || out.Run == nil || out.Run.ID != second.Run.ID || out.SubmissionCredential != nil {
				t.Fatalf("rebind: %v", err)
			}
		})
	}
}
