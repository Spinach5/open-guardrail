package storage

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	runapp "github.com/alibaba/open-guardrail/internal/application/run"
	"github.com/alibaba/open-guardrail/internal/domain/resource"
	rundomain "github.com/alibaba/open-guardrail/internal/domain/run"
	specdomain "github.com/alibaba/open-guardrail/internal/domain/spec"
)

func TestPolicyRunSubmissionTransactions(t *testing.T) {
	for _, backend := range registeredDrivers() {
		t.Run(backend.name, func(t *testing.T) { testPolicyRunSubmissionTransactionsBackend(t, identityStore(t, backend.name)) })
	}
}
func testPolicyRunSubmissionTransactionsBackend(t *testing.T, store *Store) {
	ctx := context.Background()
	scope := runapp.Scope{WorkspaceID: "w", ProjectID: "p", ActorID: "agent"}
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := store.db.ExecContext(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	digest := strings.Repeat("a", 64)
	canonical, specDigest, err := specdomain.Validate(sampleSpec)
	if err != nil {
		t.Fatal(err)
	}
	exec("INSERT INTO workspace(workspace_id,name) VALUES('w','w')")
	exec("INSERT INTO project(project_id,workspace_id,name) VALUES('p',(SELECT id FROM workspace WHERE workspace_id='w'),'p')")
	exec("INSERT INTO scene(workspace_id,project_id,scene_key,name) VALUES((SELECT id FROM workspace WHERE workspace_id='w'),(SELECT id FROM project WHERE project_id='p'),'recovery','Recovery')")
	exec("INSERT INTO policy(policy_id,workspace_id,project_id,scene_key,name) VALUES('pol-1',(SELECT id FROM workspace WHERE workspace_id='w'),(SELECT id FROM project WHERE project_id='p'),'recovery','default')")
	exec("INSERT INTO policy_revision(policy_revision_id,policy_id,revision_number,yaml,canonical_json,digest,published_at,published_by,status,updated_by,updated_at) VALUES('rev-1',(SELECT id FROM policy WHERE policy_id='pol-1'),1,$1,$2,$3,$4,'admin','PUBLISHED','admin',$5)", sampleSpec, canonical, specDigest, store.driver.storedTime(1000), store.driver.storedTime(1000))
	exec("UPDATE policy SET active_revision_id=(SELECT id FROM policy_revision WHERE policy_revision_id='rev-1') WHERE policy_id='pol-1'")
	exec("UPDATE scene SET default_policy_id=(SELECT id FROM policy WHERE policy_id='pol-1') WHERE scene_key='recovery'")
	in := runapp.PolicyRunCreateInput{SceneKey: "recovery", BusinessID: "release/1001", ChangeSetJSON: "{}", ChangeSetDigest: digest, IdempotencyKey: "create-1", RequestDigest: digest, SubmissionTokenHash: digest, Now: 1000}
	in.References = []resource.RunReference{{Kind: "app", ID: "payment"}, {Kind: "repo", ID: "org/payment"}}
	run, created, err := store.Runs().CreatePolicyRun(ctx, scope, in)
	if err != nil || !created || run.BusinessID == nil || *run.BusinessID != in.BusinessID || run.PolicyRevisionID != "rev-1" || run.DeadlineAt != 87400 {
		t.Fatalf("run=%+v created=%v err=%v", run, created, err)
	}
	if len(run.References) != 2 {
		t.Fatalf("created references=%+v", run.References)
	}
	loaded, err := store.Runs().GetPolicyRun(ctx, scope, run.ID)
	if err != nil || loaded.CreatedAt != in.Now || loaded.DeadlineAt != run.DeadlineAt || len(loaded.References) != 2 || loaded.References[0] != in.References[0] {
		t.Fatalf("loaded references=%+v err=%v", loaded.References, err)
	}
	if store.driver.name == "sqlite" {
		var stored string
		if err := store.db.QueryRowContext(ctx, "SELECT CAST(created_at AS TEXT) FROM guardrail_run WHERE run_id=$1", run.ID).Scan(&stored); err != nil || stored != time.Unix(in.Now, 0).In(time.Local).Format("2006-01-02 15:04:05") {
			t.Fatalf("SQLite run time is not stored in the local timezone: %q %v", stored, err)
		}
	}
	filtered, more, err := store.Runs().ListPolicyRuns(ctx, scope, "recovery", "", "OPEN", "", "", "repo", "org/payment", 1, 0, "", 1000)
	if err != nil || more || len(filtered) != 1 || filtered[0].ID != run.ID || len(filtered[0].References) != 2 {
		t.Fatalf("filtered=%+v more=%v err=%v", filtered, more, err)
	}
	if store.driver.name == "sqlite" {
		plan, err := store.db.QueryContext(ctx, `EXPLAIN QUERY PLAN SELECT gr.run_id FROM run_reference rr
		 JOIN guardrail_run gr ON gr.id=rr.run_id
		 WHERE rr.workspace_id=(SELECT id FROM workspace WHERE workspace_id=$1)
		 AND rr.project_id=(SELECT id FROM project WHERE project_id=$2)
		 AND rr.ref_kind=$3 AND rr.ref_id=$4
		 AND (rr.run_created_at<$5 OR (rr.run_created_at=$6 AND rr.run_key<$7))
		 ORDER BY rr.run_created_at DESC,rr.run_key DESC LIMIT 2`, scope.WorkspaceID, scope.ProjectID, "repo", "org/payment", store.driver.storedTime(run.CreatedAt), store.driver.storedTime(run.CreatedAt), run.ID)
		if err != nil {
			t.Fatal(err)
		}
		defer plan.Close()
		var details string
		for plan.Next() {
			var id, parent, unused int
			var detail string
			if err := plan.Scan(&id, &parent, &unused, &detail); err != nil {
				t.Fatal(err)
			}
			details += detail + "\n"
		}
		if !strings.Contains(details, "run_reference_lookup") || strings.Contains(details, "USE TEMP B-TREE FOR ORDER BY") {
			t.Fatalf("reference page plan: %s", details)
		}
	}
	otherScope := scope
	otherScope.ProjectID = "other"
	for _, test := range []struct {
		name, scene, status, result, creator, kind, id string
		scope                                          runapp.Scope
		now, want                                      int64
	}{
		{name: "all", scope: scope, now: 1000, want: 1},
		{name: "reference and creator", scope: scope, scene: "recovery", status: "OPEN", creator: scope.ActorID, kind: "repo", id: "org/payment", now: 1000, want: 1},
		{name: "other creator", scope: scope, creator: "someone-else", now: 1000},
		{name: "other project", scope: otherScope, now: 1000},
		{name: "expired effective verdict", scope: scope, status: "EXPIRED", result: "UNKNOWN", now: 87401, want: 1},
		{name: "expired no longer open", scope: scope, status: "OPEN", now: 87401},
	} {
		total, err := store.Runs().CountPolicyRuns(ctx, test.scope, test.scene, "", test.status, test.result, test.creator, test.kind, test.id, test.now)
		if err != nil || total != test.want {
			t.Fatalf("count %s = %d, want %d: %v", test.name, total, test.want, err)
		}
	}
	if items, _, err := store.Runs().ListPolicyRuns(ctx, otherScope, "", "", "", "", "", "repo", "org/payment", 10, 0, "", 1000); err != nil || len(items) != 0 {
		t.Fatalf("cross-project references=%+v err=%v", items, err)
	}
	explicit := in
	explicit.BusinessID = ""
	explicit.PolicyRevisionID = "rev-1"
	explicit.CanSelectRevision = true
	explicit.IdempotencyKey = "create-explicit"
	explicit.SubmissionTokenHash = strings.Repeat("b", 64)
	selected, selectedCreated, err := store.Runs().CreatePolicyRun(ctx, scope, explicit)
	if err != nil || !selectedCreated || selected.PolicyRevisionID != "rev-1" {
		t.Fatalf("explicit revision run=%+v created=%v err=%v", selected, selectedCreated, err)
	}
	replay, created, err := store.Runs().CreatePolicyRun(ctx, scope, in)
	if err != nil || created || replay.ID != run.ID || len(replay.References) != 2 {
		t.Fatalf("replay=%+v created=%v err=%v", replay, created, err)
	}
	changed := in
	changed.RequestDigest = strings.Repeat("b", 64)
	if _, _, err := store.Runs().CreatePolicyRun(ctx, scope, changed); !errors.Is(err, runapp.ErrIdempotencyConflict) {
		t.Fatalf("conflicting create: %v", err)
	}
	businessReplay := in
	businessReplay.IdempotencyKey = "create-by-business-id"
	businessReplay.SubmissionTokenHash = strings.Repeat("c", 64)
	if replay, created, err := store.Runs().CreatePolicyRun(ctx, scope, businessReplay); err != nil || created || replay.ID != run.ID {
		t.Fatalf("business replay=%+v created=%v err=%v", replay, created, err)
	}
	businessConflict := businessReplay
	businessConflict.RequestDigest = strings.Repeat("d", 64)
	if _, _, err := store.Runs().CreatePolicyRun(ctx, scope, businessConflict); !errors.Is(err, runapp.ErrBusinessIDConflict) {
		t.Fatalf("conflicting business ID: %v", err)
	}
	if _, err := store.Runs().ReplayPolicyRun(ctx, scope, "new-key", in.SceneKey, in.BusinessID, businessConflict.RequestDigest, in.Now); !errors.Is(err, runapp.ErrBusinessIDConflict) {
		t.Fatalf("replayed business ID conflict: %v", err)
	}
	if _, err := store.Runs().ReplayPolicyRun(ctx, scope, in.IdempotencyKey, in.SceneKey, "", businessConflict.RequestDigest, in.Now); !errors.Is(err, runapp.ErrIdempotencyConflict) {
		t.Fatalf("replayed idempotency conflict: %v", err)
	}
	submissionScope := scope
	submissionScope.SubmissionCredentialHash = digest
	snapshot := rundomain.SubmissionSnapshot{BaseSubmissionNo: 0, FinishRun: false, Verdict: "PASS", Summary: "healthy", Checks: []rundomain.CheckSnapshot{{CheckID: "readiness", Verdict: "PASS", Summary: "healthy", Evidence: []rundomain.Observation{{RequirementID: "health", ObservedAt: "2026-10-26T00:00:00.123456Z", QuerySummary: "checked app health", ResultSummary: "healthy"}, {RequirementID: "health", ObservedAt: "2026-10-26T00:01:00Z", QuerySummary: "checked host health", ResultSummary: "healthy"}}}}}
	first, created, err := store.Runs().SubmitSnapshot(ctx, submissionScope, run.ID, runapp.SnapshotSubmitInput{IdempotencyKey: "submit-1", Snapshot: snapshot, Now: fixedRunTime(1001)})
	if err != nil || !created || first.SubmissionNo != 1 || first.FinishRun {
		t.Fatalf("first=%+v created=%v err=%v", first, created, err)
	}
	if store.driver.name == "sqlite" {
		var observed string
		observedAt, err := time.Parse(time.RFC3339Nano, "2026-10-26T00:00:00.123456Z")
		if err != nil {
			t.Fatal(err)
		}
		if err := store.db.QueryRowContext(ctx, "SELECT CAST(observed_at AS TEXT) FROM evidence WHERE submission_id=(SELECT id FROM submission WHERE submission_id=$1) AND query_summary='checked app health'", first.ID).Scan(&observed); err != nil || observed != observedAt.In(time.Local).Format("2006-01-02 15:04:05.999999") {
			t.Fatalf("SQLite observation lost subsecond precision: %q %v", observed, err)
		}
	}
	current, err := store.Runs().GetPolicyRun(ctx, scope, run.ID)
	if err != nil || current.Status != "OPEN" || current.LatestSubmissionNo != 1 {
		t.Fatalf("current=%+v err=%v", current, err)
	}
	stale := snapshot
	stale.Summary = "new observation"
	if _, _, err := store.Runs().SubmitSnapshot(ctx, submissionScope, run.ID, runapp.SnapshotSubmitInput{IdempotencyKey: "submit-stale", Snapshot: stale, Now: fixedRunTime(1002)}); !errors.Is(err, runapp.ErrBaseSubmissionMismatch) {
		t.Fatalf("stale submit: %v", err)
	}
	snapshot.BaseSubmissionNo = 1
	snapshot.FinishRun = true
	final, created, err := store.Runs().SubmitSnapshot(ctx, submissionScope, run.ID, runapp.SnapshotSubmitInput{IdempotencyKey: "submit-2", Snapshot: snapshot, Now: fixedRunTime(1003)})
	if err != nil || !created || final.SubmissionNo != 2 || !final.FinishRun {
		t.Fatalf("final=%+v created=%v err=%v", final, created, err)
	}
	current, err = store.Runs().GetPolicyRun(ctx, scope, run.ID)
	if err != nil || current.Status != "FINISHED" || current.LatestSubmissionNo != 2 || current.FinalSubmissionID == nil || *current.FinalSubmissionID != final.ID {
		t.Fatalf("finished=%+v err=%v", current, err)
	}

	report, err := runapp.New(store.Runs()).Report(ctx, scope, run.ID)
	if err != nil || report.FinalSubmission == nil || report.FinalSubmission.ID != final.ID || report.Run.FinalSubmissionID == nil || report.Revision.Digest != specDigest || len(report.FinalSubmission.Checks) != 1 || len(report.FinalSubmission.Checks[0].Evidence) != 2 {
		t.Fatalf("Run report failed: %+v %v", report, err)
	}
	if _, err := runapp.New(store.Runs()).Report(ctx, runapp.Scope{WorkspaceID: "w", ProjectID: "other"}, run.ID); !errors.Is(err, runapp.ErrNotFound) {
		t.Fatalf("cross-project report: %v", err)
	}
	stillFinished, err := store.Runs().RefreshPolicyRun(ctx, scope, run.ID, run.DeadlineAt+1000)
	if err != nil || stillFinished.Status != "FINISHED" || stillFinished.Decision == nil || *stillFinished.Decision != "ALLOW" {
		t.Fatalf("finished Run changed after deadline: %+v %v", stillFinished, err)
	}
	history, err := store.Runs().ListRunSubmissions(ctx, scope, run.ID, 1, 0)
	if err != nil || len(history.Items) != 1 || history.Items[0].ID != final.ID || history.NextBefore == nil || *history.NextBefore != 2 {
		t.Fatalf("history=%+v err=%v", history, err)
	}
	older, err := store.Runs().ListRunSubmissions(ctx, scope, run.ID, 1, *history.NextBefore)
	if err != nil || len(older.Items) != 1 || older.Items[0].ID != first.ID || older.NextBefore != nil {
		t.Fatalf("older history=%+v err=%v", older, err)
	}
	for _, denied := range []runapp.Scope{{WorkspaceID: "other", ProjectID: "p"}, {WorkspaceID: "w", ProjectID: "other"}} {
		if _, err := store.Runs().ListRunSubmissions(ctx, denied, run.ID, 20, 0); !errors.Is(err, runapp.ErrNotFound) {
			t.Fatalf("cross-scope history err=%v", err)
		}
	}
	emptyHistory, err := store.Runs().ListRunSubmissions(ctx, scope, selected.ID, 20, 0)
	if err != nil || len(emptyHistory.Items) != 0 || emptyHistory.Items == nil {
		t.Fatalf("empty history=%+v err=%v", emptyHistory, err)
	}
	repeated, created, err := store.Runs().SubmitSnapshot(ctx, submissionScope, run.ID, runapp.SnapshotSubmitInput{IdempotencyKey: "submit-2", Snapshot: snapshot, Now: fixedRunTime(1004)})
	if err != nil || created || repeated.ID != final.ID {
		t.Fatalf("replayed=%+v created=%v err=%v", repeated, created, err)
	}
	if _, _, err := store.Runs().SubmitSnapshot(ctx, submissionScope, run.ID, runapp.SnapshotSubmitInput{IdempotencyKey: "submit-3", Snapshot: snapshot, Now: fixedRunTime(1005)}); !errors.Is(err, runapp.ErrCompleted) {
		t.Fatalf("new submission after finish: %v", err)
	}
	var result, decision string
	if err := store.db.QueryRowContext(ctx, "SELECT result_verdict,decision_verdict FROM guardrail_run WHERE run_id=$1", run.ID).Scan(&result, &decision); err != nil || result != "PASS" || decision != "ALLOW" {
		t.Fatalf("result=%s decision=%s err=%v", result, decision, err)
	}
	page, more, err := store.Runs().ListPolicyRuns(ctx, scope, "recovery", "", "FINISHED", "", scope.ActorID, "", "", 10, 0, "", 1005)
	if err != nil || more || len(page) != 1 || page[0].ID != run.ID || page[0].Decision == nil || *page[0].Decision != "ALLOW" {
		t.Fatalf("finished page=%+v more=%v err=%v", page, more, err)
	}
	matching, _, err := store.Runs().ListPolicyRuns(ctx, scope, "recovery", "", "", "PASS", "", "", "", 10, 0, "", 1005)
	if err != nil || len(matching) != 1 || matching[0].ID != run.ID {
		t.Fatalf("PASS filter=%+v err=%v", matching, err)
	}
	notMatching, _, err := store.Runs().ListPolicyRuns(ctx, scope, "recovery", "", "", "BLOCKED", "", "", "", 10, 0, "", 1005)
	if err != nil || len(notMatching) != 0 {
		t.Fatalf("BLOCKED filter=%+v err=%v", notMatching, err)
	}
	byBusinessID, more, err := store.Runs().ListPolicyRuns(ctx, scope, "recovery", in.BusinessID, "", "", "", "", "", 10, 0, "", 1005)
	if err != nil || more || len(byBusinessID) != 1 || byBusinessID[0].ID != run.ID || byBusinessID[0].BusinessID == nil || *byBusinessID[0].BusinessID != in.BusinessID {
		t.Fatalf("business page=%+v more=%v err=%v", byBusinessID, more, err)
	}
}
