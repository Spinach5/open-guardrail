package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	pluginresource "github.com/alibaba/open-guardrail/extension/resource"
	runapp "github.com/alibaba/open-guardrail/internal/application/run"
	"github.com/alibaba/open-guardrail/internal/application/spec"
	opaque "github.com/alibaba/open-guardrail/internal/application/token"
	"github.com/alibaba/open-guardrail/internal/domain/resource"
	rundomain "github.com/alibaba/open-guardrail/internal/domain/run"
	specdomain "github.com/alibaba/open-guardrail/internal/domain/spec"
	"github.com/pressly/goose/v3"
)

const policyRunColumns = "gr.run_id,gr.business_id,gr.scene_key,p.policy_id,pr.policy_revision_id,gr.spec_digest,gr.status,gr.change_set_json,gr.change_set_digest,gr.run_ttl_seconds,gr.deadline_at,gr.latest_submission_no,fs.submission_id,gr.created_at,gr.finished_at,gr.expired_at,gr.result_verdict,gr.decision_verdict,gr.decision_expires_at,gr.selection_json,gr.created_by"
const policyRunJoins = " JOIN policy p ON p.id=gr.policy_id JOIN policy_revision pr ON pr.id=gr.policy_revision_id LEFT JOIN submission fs ON fs.id=gr.final_submission_id"
const policyRunFrom = " FROM guardrail_run gr" + policyRunJoins

func scanPolicyRun(row scanner) (runapp.PolicyRun, error) {
	var run runapp.PolicyRun
	var changeSet string
	var businessID sql.NullString
	var selection sql.NullString
	var finalID, result, decision sql.NullString
	var finished, expired, expiresAt nullUnixSecond
	err := row.Scan(&run.ID, &businessID, &run.SceneKey, &run.PolicyID, &run.PolicyRevisionID, &run.SpecDigest, &run.Status, &changeSet, &run.ChangeSetDigest, &run.RunTTLSeconds, scanUnixSeconds(&run.DeadlineAt), &run.LatestSubmissionNo, &finalID, scanUnixSeconds(&run.CreatedAt), &finished, &expired, &result, &decision, &expiresAt, &selection, &run.CreatedBy)
	if err != nil {
		return runapp.PolicyRun{}, runError(err)
	}
	if selection.Valid && json.Unmarshal([]byte(selection.String), &run.Selection) != nil {
		return runapp.PolicyRun{}, runapp.ErrUnavailable
	}
	if businessID.Valid {
		run.BusinessID = &businessID.String
	}
	run.ChangeSetJSON = json.RawMessage(changeSet)
	if finalID.Valid {
		run.FinalSubmissionID = &finalID.String
	}
	if finished.Valid {
		run.FinishedAt = &finished.Int64
	}
	if expired.Valid {
		run.ExpiredAt = &expired.Int64
	}
	if run.Status != "OPEN" {
		if !result.Valid || !decision.Valid || !expiresAt.Valid {
			return runapp.PolicyRun{}, runapp.ErrUnavailable
		}
		run.Result, run.Decision, run.DecisionExpiresAt = &result.String, &decision.String, &expiresAt.Int64
	}
	return run, nil
}

func scanPolicyRunSummary(row scanner) (runapp.PolicyRunSummary, error) {
	var run runapp.PolicyRunSummary
	var businessID sql.NullString
	var finalID, result, decision sql.NullString
	var finished, expired, expiresAt nullUnixSecond
	err := row.Scan(&run.ID, &businessID, &run.SceneKey, &run.PolicyID, &run.PolicyRevisionID, &run.SpecDigest, &run.Status, &run.ChangeSetDigest, &run.RunTTLSeconds, scanUnixSeconds(&run.DeadlineAt), &run.LatestSubmissionNo, &finalID, scanUnixSeconds(&run.CreatedAt), &finished, &expired, &result, &decision, &expiresAt, &run.CreatedBy)
	if err != nil {
		return runapp.PolicyRunSummary{}, runError(err)
	}
	if finalID.Valid {
		run.FinalSubmissionID = &finalID.String
	}
	if businessID.Valid {
		run.BusinessID = &businessID.String
	}
	if finished.Valid {
		run.FinishedAt = &finished.Int64
	}
	if expired.Valid {
		run.ExpiredAt = &expired.Int64
	}
	if run.Status != "OPEN" {
		if !result.Valid || !decision.Valid || !expiresAt.Valid {
			return runapp.PolicyRunSummary{}, runapp.ErrUnavailable
		}
		run.Result, run.Decision, run.DecisionExpiresAt = &result.String, &decision.String, &expiresAt.Int64
	}
	return run, nil
}
func policyRunByID(ctx context.Context, q rowQueryer, scope runapp.Scope, id string) (runapp.PolicyRun, error) {
	run, err := scanPolicyRun(q.QueryRowContext(ctx, "SELECT "+policyRunColumns+policyRunFrom+" WHERE gr.workspace_id=(SELECT id FROM workspace WHERE workspace_id=$1) AND gr.project_id=(SELECT id FROM project WHERE project_id=$2) AND gr.run_id=$3", scope.WorkspaceID, scope.ProjectID, id))
	if err != nil {
		return run, err
	}
	refs, err := loadRunReferences(ctx, q, scope, []string{id})
	if err != nil {
		return runapp.PolicyRun{}, err
	}
	run.References = refs[id]
	return run, nil
}

func loadRunReferences(ctx context.Context, q rowQueryer, scope runapp.Scope, ids []string) (map[string][]resource.RunReference, error) {
	out := make(map[string][]resource.RunReference, len(ids))
	if len(ids) == 0 {
		return out, nil
	}
	args := []any{scope.WorkspaceID, scope.ProjectID}
	placeholders := make([]string, len(ids))
	for i, id := range ids {
		placeholders[i] = fmt.Sprintf("$%d", i+3)
		args = append(args, id)
	}
	rows, err := q.QueryContext(ctx, `SELECT run_key,ref_kind,ref_id FROM run_reference
 WHERE workspace_id=(SELECT id FROM workspace WHERE workspace_id=$1) AND project_id=(SELECT id FROM project WHERE project_id=$2)
 AND run_key IN (`+strings.Join(placeholders, ",")+`) ORDER BY run_key,ref_kind,ref_id`, args...)
	if err != nil {
		return nil, runError(err)
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var ref resource.RunReference
		if err := rows.Scan(&id, &ref.Kind, &ref.ID); err != nil {
			return nil, runError(err)
		}
		out[id] = append(out[id], ref)
	}
	if err := rows.Err(); err != nil {
		return nil, runError(err)
	}
	return out, nil
}
func (s *Runs) GetPolicyRun(ctx context.Context, scope runapp.Scope, id string) (runapp.PolicyRun, error) {
	run, err := policyRunByID(ctx, s.db, scope, id)
	if err != nil {
		return run, err
	}
	if err := visibleRunScene(ctx, s.db, scope, run.SceneKey); err != nil {
		return runapp.PolicyRun{}, err
	}
	return run, nil
}

func visibleRunScene(ctx context.Context, q rowQueryer, scope runapp.Scope, sceneKey string) error {
	var visible int
	err := q.QueryRowContext(ctx, "SELECT 1 FROM scene WHERE workspace_id=(SELECT id FROM workspace WHERE workspace_id=$1) AND project_id=(SELECT id FROM project WHERE project_id=$2) AND scene_key=$3 AND deleted_at IS NULL", scope.WorkspaceID, scope.ProjectID, sceneKey).Scan(&visible)
	if errors.Is(err, sql.ErrNoRows) {
		return runapp.ErrNotFound
	}
	if err != nil {
		return runError(err)
	}
	return nil
}
func findPolicyRunByKey(ctx context.Context, q rowQueryer, scope runapp.Scope, key string) (runapp.PolicyRun, string, error) {
	var digest, id string
	err := q.QueryRowContext(ctx, "SELECT run_id,request_digest FROM guardrail_run WHERE workspace_id=(SELECT id FROM workspace WHERE workspace_id=$1) AND project_id=(SELECT id FROM project WHERE project_id=$2) AND idempotency_key=$3", scope.WorkspaceID, scope.ProjectID, key).Scan(&id, &digest)
	if err != nil {
		return runapp.PolicyRun{}, "", runError(err)
	}
	run, err := policyRunByID(ctx, q, scope, id)
	return run, digest, err
}

func findPolicyRunByBusinessID(ctx context.Context, q rowQueryer, scope runapp.Scope, sceneKey, businessID string) (runapp.PolicyRun, string, error) {
	var digest, id string
	err := q.QueryRowContext(ctx, "SELECT run_id,request_digest FROM guardrail_run WHERE workspace_id=(SELECT id FROM workspace WHERE workspace_id=$1) AND project_id=(SELECT id FROM project WHERE project_id=$2) AND scene_key=$3 AND business_id=$4", scope.WorkspaceID, scope.ProjectID, sceneKey, businessID).Scan(&id, &digest)
	if err != nil {
		return runapp.PolicyRun{}, "", runError(err)
	}
	run, err := policyRunByID(ctx, q, scope, id)
	return run, digest, err
}

// ReplayPolicyRun checks request identity before any external business lookup.
func (s *Runs) ReplayPolicyRun(ctx context.Context, scope runapp.Scope, key, sceneKey, businessID, requestDigest string, now int64) (runapp.PolicyRun, error) {
	run, digest, err := findPolicyRunByKey(ctx, s.db, scope, key)
	byBusinessID := false
	if errors.Is(err, runapp.ErrNotFound) && businessID != "" {
		run, digest, err = findPolicyRunByBusinessID(ctx, s.db, scope, sceneKey, businessID)
		byBusinessID = err == nil
	}
	if err != nil {
		return runapp.PolicyRun{}, err
	}
	if digest != requestDigest {
		if byBusinessID {
			return runapp.PolicyRun{}, runapp.ErrBusinessIDConflict
		}
		return runapp.PolicyRun{}, runapp.ErrIdempotencyConflict
	}
	return s.RefreshPolicyRun(ctx, scope, run.ID, now)
}

// CreatePolicyRun freezes the selected revision and Scene TTL in one transaction.
func (s *Runs) CreatePolicyRun(ctx context.Context, scope runapp.Scope, input runapp.PolicyRunCreateInput) (runapp.PolicyRun, bool, error) {
	if !resource.ValidReferences(input.Resources) || !resource.ValidRunReferences(input.References) || (len(input.ResourceGroups) > 0 && (len(input.Resources) > 0 || !(pluginresource.Resolution{Groups: input.ResourceGroups}).Valid())) {
		return runapp.PolicyRun{}, false, runapp.ErrInvalid
	}
	if input.PolicyRevisionID != "" && !input.CanSelectRevision {
		return runapp.PolicyRun{}, false, runapp.ErrUnauthorized
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return runapp.PolicyRun{}, false, runError(err)
	}
	defer tx.Rollback()
	if existing, digest, err := findPolicyRunByKey(ctx, tx, scope, input.IdempotencyKey); err == nil {
		if digest != input.RequestDigest {
			return runapp.PolicyRun{}, false, runapp.ErrIdempotencyConflict
		}
		_ = tx.Rollback()
		refreshed, refreshErr := s.RefreshPolicyRun(ctx, scope, existing.ID, input.Now)
		return refreshed, false, refreshErr
	} else if !errors.Is(err, runapp.ErrNotFound) {
		return runapp.PolicyRun{}, false, err
	}
	locked, err := tx.ExecContext(ctx, "UPDATE scene SET run_ttl_seconds=run_ttl_seconds WHERE workspace_id=(SELECT id FROM workspace WHERE workspace_id=$1) AND project_id=(SELECT id FROM project WHERE project_id=$2) AND scene_key=$3 AND deleted_at IS NULL", scope.WorkspaceID, scope.ProjectID, input.SceneKey)
	if err != nil {
		return runapp.PolicyRun{}, false, runError(err)
	}
	n, err := locked.RowsAffected()
	if err != nil {
		return runapp.PolicyRun{}, false, runError(err)
	}
	if n == 0 {
		return runapp.PolicyRun{}, false, runapp.ErrNotFound
	}
	if input.BusinessID != "" {
		if existing, digest, lookupErr := findPolicyRunByBusinessID(ctx, tx, scope, input.SceneKey, input.BusinessID); lookupErr == nil {
			if digest != input.RequestDigest {
				return runapp.PolicyRun{}, false, runapp.ErrBusinessIDConflict
			}
			_ = tx.Rollback()
			refreshed, refreshErr := s.RefreshPolicyRun(ctx, scope, existing.ID, input.Now)
			return refreshed, false, refreshErr
		} else if !errors.Is(lookupErr, runapp.ErrNotFound) {
			return runapp.PolicyRun{}, false, lookupErr
		}
	}
	selectedPolicy, selectedRevision := "", input.PolicyRevisionID
	var selection *runapp.Selection
	if selectedRevision == "" {
		groups := input.ResourceGroups
		if len(groups) == 0 && len(input.Resources) > 0 {
			groups = [][]resource.Reference{input.Resources}
		}
		var selected bindingSelection
		for _, refs := range groups {
			selected, err = selectBinding(ctx, tx, scope, input.SceneKey, refs)
			if err != nil {
				return runapp.PolicyRun{}, false, err
			}
			if selected.PolicyID != "" {
				break
			}
		}
		selectedPolicy, selectedRevision = selected.PolicyID, selected.RevisionID
		if selectedPolicy != "" {
			mode := "active"
			if selectedRevision != "" {
				mode = "pinned"
			}
			selection = &runapp.Selection{Source: "binding", Resources: selected.Resources, RevisionMode: mode}
		}
	}
	var policyID, revisionID, digest, canonical, yaml, revisionStatus string
	var ttl int64
	if selectedRevision == "" && selectedPolicy == "" {
		err = tx.QueryRowContext(ctx, `SELECT p.policy_id,r.policy_revision_id,r.digest,r.canonical_json,r.yaml,r.status,sc.run_ttl_seconds
   FROM scene sc JOIN policy p ON p.id=sc.default_policy_id
   JOIN policy_revision r ON r.id=p.active_revision_id
	   WHERE sc.workspace_id=(SELECT id FROM workspace WHERE workspace_id=$1) AND sc.project_id=(SELECT id FROM project WHERE project_id=$2) AND sc.scene_key=$3 AND p.lifecycle_state='ACTIVE' AND r.status='PUBLISHED'`, scope.WorkspaceID, scope.ProjectID, input.SceneKey).Scan(&policyID, &revisionID, &digest, &canonical, &yaml, &revisionStatus, &ttl)
	} else if selectedRevision == "" {
		err = tx.QueryRowContext(ctx, `SELECT p.policy_id,r.policy_revision_id,r.digest,r.canonical_json,r.yaml,r.status,sc.run_ttl_seconds
   FROM policy p JOIN scene sc ON sc.workspace_id=p.workspace_id AND sc.project_id=p.project_id AND sc.scene_key=p.scene_key
   JOIN policy_revision r ON r.id=p.active_revision_id
	   WHERE p.workspace_id=(SELECT id FROM workspace WHERE workspace_id=$1) AND p.project_id=(SELECT id FROM project WHERE project_id=$2) AND p.scene_key=$3 AND p.policy_id=$4 AND p.lifecycle_state='ACTIVE' AND r.status='PUBLISHED'`, scope.WorkspaceID, scope.ProjectID, input.SceneKey, selectedPolicy).Scan(&policyID, &revisionID, &digest, &canonical, &yaml, &revisionStatus, &ttl)
	} else {
		err = tx.QueryRowContext(ctx, `SELECT p.policy_id,r.policy_revision_id,COALESCE(r.digest,''),COALESCE(r.canonical_json,''),r.yaml,r.status,sc.run_ttl_seconds
   FROM scene sc JOIN policy p ON p.workspace_id=sc.workspace_id AND p.project_id=sc.project_id AND p.scene_key=sc.scene_key
   JOIN policy_revision r ON r.policy_id=p.id
	   WHERE sc.workspace_id=(SELECT id FROM workspace WHERE workspace_id=$1) AND sc.project_id=(SELECT id FROM project WHERE project_id=$2) AND sc.scene_key=$3 AND r.policy_revision_id=$4 AND p.lifecycle_state='ACTIVE' AND r.status IN ('PUBLISHED','DRAFT')`, scope.WorkspaceID, scope.ProjectID, input.SceneKey, selectedRevision).Scan(&policyID, &revisionID, &digest, &canonical, &yaml, &revisionStatus, &ttl)
	}
	if errors.Is(err, sql.ErrNoRows) {
		return runapp.PolicyRun{}, false, runapp.ErrSpecNotPublished
	}
	if err != nil {
		return runapp.PolicyRun{}, false, runError(err)
	}
	if selectedPolicy != "" && policyID != selectedPolicy {
		return runapp.PolicyRun{}, false, runapp.ErrSpecNotPublished
	}
	// Activation locks Policy. Re-read the selected Revision after taking the
	// same lock so a concurrent activation cannot mix identity and content.
	if _, err = tx.ExecContext(ctx, "UPDATE policy SET lifecycle_state=lifecycle_state WHERE policy_id=$1 AND workspace_id=(SELECT id FROM workspace WHERE workspace_id=$2) AND project_id=(SELECT id FROM project WHERE project_id=$3)", policyID, scope.WorkspaceID, scope.ProjectID); err != nil {
		return runapp.PolicyRun{}, false, runError(err)
	}
	if selectedRevision == "" {
		err = tx.QueryRowContext(ctx, `SELECT r.policy_revision_id,r.digest,r.canonical_json,r.yaml,r.status FROM policy p
		 JOIN policy_revision r ON r.id=p.active_revision_id
			 WHERE p.policy_id=$1 AND p.lifecycle_state='ACTIVE' AND r.status='PUBLISHED'`, policyID).Scan(&revisionID, &digest, &canonical, &yaml, &revisionStatus)
		if errors.Is(err, sql.ErrNoRows) {
			return runapp.PolicyRun{}, false, runapp.ErrSpecNotPublished
		}
		if err != nil {
			return runapp.PolicyRun{}, false, runError(err)
		}
	} else {
		var state string
		if err = tx.QueryRowContext(ctx, "SELECT lifecycle_state FROM policy WHERE policy_id=$1", policyID).Scan(&state); err != nil {
			return runapp.PolicyRun{}, false, runError(err)
		}
		if state != "ACTIVE" {
			return runapp.PolicyRun{}, false, runapp.ErrSpecNotPublished
		}
		query := `SELECT r.yaml,COALESCE(r.digest,''),COALESCE(r.canonical_json,''),r.status
		 FROM policy_revision r JOIN policy p ON p.id=r.policy_id
		 WHERE p.policy_id=$1 AND r.policy_revision_id=$2`
		if s.driver.dialect != goose.DialectSQLite3 {
			query += " FOR UPDATE"
		}
		if err = tx.QueryRowContext(ctx, query, policyID, revisionID).Scan(&yaml, &digest, &canonical, &revisionStatus); err != nil {
			return runapp.PolicyRun{}, false, runError(err)
		}
	}
	if revisionStatus == "DRAFT" {
		canonical, digest, err = specdomain.Validate(yaml)
		if err != nil {
			return runapp.PolicyRun{}, false, runapp.ErrSpecInvalid
		}
		if selection == nil {
			selection = &runapp.Selection{Source: "revision"}
		}
		selection.RevisionStatus = "DRAFT"
	}
	decisionTTL, err := specdomain.ResolveValidForSeconds(canonical)
	if err != nil || ttl < 1 || ttl > 604800 || input.Now > 9223372036854775807-ttl-decisionTTL {
		return runapp.PolicyRun{}, false, runapp.ErrInvalid
	}
	var selectionJSON any
	if selection != nil {
		data, err := json.Marshal(selection)
		if err != nil {
			return runapp.PolicyRun{}, false, runapp.ErrUnavailable
		}
		selectionJSON = string(data)
	}
	var businessID any
	if input.BusinessID != "" {
		businessID = input.BusinessID
	}
	run := runapp.PolicyRun{CreatedBy: scope.ActorID, Selection: selection, References: input.References, ID: opaque.RandomToken("run_"), SceneKey: input.SceneKey, PolicyID: policyID, PolicyRevisionID: revisionID, SpecDigest: digest, Status: "OPEN", ChangeSetJSON: json.RawMessage(input.ChangeSetJSON), ChangeSetDigest: input.ChangeSetDigest, RunTTLSeconds: ttl, DeadlineAt: input.Now + ttl, CreatedAt: input.Now}
	if input.BusinessID != "" {
		run.BusinessID = &input.BusinessID
	}
	insert := `INSERT INTO guardrail_run(run_id,business_id,workspace_id,project_id,scene_key,policy_id,policy_revision_id,spec_digest,status,change_set_json,change_set_digest,idempotency_key,request_digest,run_ttl_seconds,deadline_at,decision_ttl_seconds,created_by,created_at,selection_json,spec_yaml,spec_canonical_json)
	  VALUES($1,$2,(SELECT id FROM workspace WHERE workspace_id=$3),(SELECT id FROM project WHERE project_id=$4),$5,(SELECT id FROM policy WHERE policy_id=$6),(SELECT id FROM policy_revision WHERE policy_revision_id=$7),$8,'OPEN',$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,$19,$20)`
	insert += s.driver.conflictClause("workspace_id,project_id,idempotency_key")
	result, err := tx.ExecContext(ctx, insert, run.ID, businessID, scope.WorkspaceID, scope.ProjectID, run.SceneKey, run.PolicyID, run.PolicyRevisionID, run.SpecDigest, input.ChangeSetJSON, run.ChangeSetDigest, input.IdempotencyKey, input.RequestDigest, run.RunTTLSeconds, s.driver.storedTime(run.DeadlineAt), decisionTTL, scope.ActorID, s.driver.storedTime(run.CreatedAt), selectionJSON, yaml, canonical)
	duplicate := s.driver.isDuplicate(err)
	if err != nil && !duplicate {
		return runapp.PolicyRun{}, false, runError(err)
	}
	n = 0
	if !duplicate {
		n, err = result.RowsAffected()
		if err != nil {
			return runapp.PolicyRun{}, false, runError(err)
		}
	}
	if n == 0 {
		existing, existingDigest, lookupErr := findPolicyRunByKey(ctx, tx, scope, input.IdempotencyKey)
		if lookupErr != nil {
			if duplicate && errors.Is(lookupErr, runapp.ErrNotFound) && input.BusinessID != "" {
				// MySQL REPEATABLE READ can retain the snapshot established by
				// the initial idempotency lookup while waiting for the Scene lock.
				// End that snapshot before resolving the business-key winner.
				_ = tx.Rollback()
				businessRun, businessDigest, businessErr := findPolicyRunByBusinessID(ctx, s.db, scope, input.SceneKey, input.BusinessID)
				if businessErr == nil {
					if businessDigest != input.RequestDigest {
						return runapp.PolicyRun{}, false, runapp.ErrBusinessIDConflict
					}
					refreshed, refreshErr := s.RefreshPolicyRun(ctx, scope, businessRun.ID, input.Now)
					return refreshed, false, refreshErr
				}
				if !errors.Is(businessErr, runapp.ErrNotFound) {
					return runapp.PolicyRun{}, false, businessErr
				}
			}
			if duplicate && errors.Is(lookupErr, runapp.ErrNotFound) {
				// A different unique key (for example, the generated run ID)
				// may have caused the duplicate-key error.
				return runapp.PolicyRun{}, false, runError(err)
			}
			return runapp.PolicyRun{}, false, lookupErr
		}
		if existingDigest != input.RequestDigest {
			return runapp.PolicyRun{}, false, runapp.ErrIdempotencyConflict
		}
		_ = tx.Rollback()
		refreshed, refreshErr := s.RefreshPolicyRun(ctx, scope, existing.ID, input.Now)
		return refreshed, false, refreshErr
	}
	for _, ref := range input.References {
		_, err = tx.ExecContext(ctx, `INSERT INTO run_reference(run_id,run_key,workspace_id,project_id,run_created_at,ref_kind,ref_id)
 SELECT gr.id,gr.run_id,gr.workspace_id,gr.project_id,gr.created_at,$1,$2
 FROM guardrail_run gr WHERE gr.run_id=$3`, ref.Kind, ref.ID, run.ID)
		if err != nil {
			return runapp.PolicyRun{}, false, runError(err)
		}
	}
	if _, err = tx.ExecContext(ctx, "INSERT INTO run_submission_credential(run_id,token_hash,created_at) VALUES((SELECT id FROM guardrail_run WHERE run_id=$1),$2,$3)", run.ID, input.SubmissionTokenHash, s.driver.storedTime(input.Now)); err != nil {
		return runapp.PolicyRun{}, false, runError(err)
	}
	if _, err = tx.ExecContext(ctx, "INSERT INTO audit_event(event_type,actor_id,workspace_id,project_id,occurred_at,resource_type,resource_id) VALUES('run_created',$1,(SELECT id FROM workspace WHERE workspace_id=$2),(SELECT id FROM project WHERE project_id=$3),$4,'run',$5)", scope.ActorID, scope.WorkspaceID, scope.ProjectID, s.driver.storedTime(input.Now), run.ID); err != nil {
		return runapp.PolicyRun{}, false, runError(err)
	}
	if err = tx.Commit(); err != nil {
		return runapp.PolicyRun{}, false, runError(err)
	}
	return run, true, nil
}

func scanSnapshotSubmission(row scanner) (runapp.SnapshotSubmission, string, error) {
	var sub runapp.SnapshotSubmission
	var digest string
	err := row.Scan(&sub.ID, &sub.RunID, &sub.SubmissionNo, &sub.BaseSubmissionNo, &digest, &sub.Verdict, &sub.Summary, &sub.FinishRun, scanUnixSeconds(&sub.CreatedAt))
	if err != nil {
		return runapp.SnapshotSubmission{}, "", runError(err)
	}
	return sub, digest, nil
}
func submissionByKey(ctx context.Context, q rowQueryer, runID, key string) (runapp.SnapshotSubmission, string, error) {
	return scanSnapshotSubmission(q.QueryRowContext(ctx, "SELECT s.submission_id,r.run_id,s.submission_no,s.base_submission_no,s.request_digest,s.verdict,s.summary,s.finish_run,s.created_at FROM submission s JOIN guardrail_run r ON r.id=s.run_id WHERE r.run_id=$1 AND s.idempotency_key=$2", runID, key))
}

// SubmitSnapshot serializes credential rotation, submission numbering, expiry,
// and finalization on an OPEN Run row. Authenticated credentials are rechecked
// after acquiring that lock. Terminal Runs cannot rotate; their current
// credential is rechecked before resolving an exact replay.
func (s *Runs) SubmitSnapshot(ctx context.Context, scope runapp.Scope, runID string, input runapp.SnapshotSubmitInput) (runapp.SnapshotSubmission, bool, error) {
	if input.Now == nil {
		return runapp.SnapshotSubmission{}, false, runapp.ErrInvalid
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return runapp.SnapshotSubmission{}, false, runError(err)
	}
	defer tx.Rollback()
	locked, err := tx.ExecContext(ctx, "UPDATE guardrail_run SET latest_submission_no=latest_submission_no WHERE workspace_id=(SELECT id FROM workspace WHERE workspace_id=$1) AND project_id=(SELECT id FROM project WHERE project_id=$2) AND run_id=$3 AND status='OPEN'", scope.WorkspaceID, scope.ProjectID, runID)
	if err != nil {
		return runapp.SnapshotSubmission{}, false, runError(err)
	}
	n, err := locked.RowsAffected()
	if err != nil {
		return runapp.SnapshotSubmission{}, false, runError(err)
	}
	var current runapp.PolicyRun
	if n == 0 {
		current, err = policyRunByID(ctx, tx, scope, runID)
		if err != nil {
			return runapp.SnapshotSubmission{}, false, err
		}
		if current.Status == "OPEN" {
			return runapp.SnapshotSubmission{}, false, runapp.ErrUnavailable
		}
	}
	var credentialExists int
	err = tx.QueryRowContext(ctx, "SELECT 1 FROM run_submission_credential WHERE run_id=(SELECT id FROM guardrail_run WHERE run_id=$1) AND token_hash=$2", runID, scope.SubmissionCredentialHash).Scan(&credentialExists)
	if errors.Is(err, sql.ErrNoRows) {
		return runapp.SnapshotSubmission{}, false, runapp.ErrUnauthorized
	}
	if err != nil {
		return runapp.SnapshotSubmission{}, false, runError(err)
	}
	var canonical string
	err = tx.QueryRowContext(ctx, `SELECT COALESCE(gr.spec_canonical_json,pr.canonical_json) FROM guardrail_run gr
  JOIN policy_revision pr ON pr.id=gr.policy_revision_id
  WHERE gr.workspace_id=(SELECT id FROM workspace WHERE workspace_id=$1) AND gr.project_id=(SELECT id FROM project WHERE project_id=$2) AND gr.run_id=$3`, scope.WorkspaceID, scope.ProjectID, runID).Scan(&canonical)
	if err != nil {
		return runapp.SnapshotSubmission{}, false, runError(err)
	}
	evaluation, err := rundomain.EvaluateSnapshot(canonical, input.Snapshot)
	if err != nil {
		return runapp.SnapshotSubmission{}, false, err
	}
	if prior, digest, err := submissionByKey(ctx, tx, runID, input.IdempotencyKey); err == nil {
		if digest != evaluation.RequestDigest {
			return runapp.SnapshotSubmission{}, false, runapp.ErrIdempotencyConflict
		}
		return prior, false, nil
	} else if !errors.Is(err, runapp.ErrNotFound) {
		return runapp.SnapshotSubmission{}, false, err
	}
	if n != 0 {
		current, err = policyRunByID(ctx, tx, scope, runID)
		if err != nil {
			return runapp.SnapshotSubmission{}, false, err
		}
	}
	if err := visibleRunScene(ctx, tx, scope, current.SceneKey); err != nil {
		return runapp.SnapshotSubmission{}, false, err
	}
	if current.Status == "EXPIRED" {
		return runapp.SnapshotSubmission{}, false, runapp.ErrExpired
	}
	if current.Status != "OPEN" {
		return runapp.SnapshotSubmission{}, false, runapp.ErrCompleted
	}
	// The successful conditional UPDATE holds the OPEN Run row lock through
	// credential verification and the subsequent state transition.
	now := input.Now()
	if now >= current.DeadlineAt {
		if err = expirePolicyRun(ctx, tx, s.driver, scope, current, now); err != nil {
			return runapp.SnapshotSubmission{}, false, err
		}
		if err = tx.Commit(); err != nil {
			return runapp.SnapshotSubmission{}, false, runError(err)
		}
		return runapp.SnapshotSubmission{}, false, runapp.ErrExpired
	}
	if evaluation.Snapshot.BaseSubmissionNo != current.LatestSubmissionNo {
		return runapp.SnapshotSubmission{}, false, runapp.ErrBaseSubmissionMismatch
	}
	sub := runapp.SnapshotSubmission{ID: opaque.RandomToken("sub_"), RunID: runID, SubmissionNo: current.LatestSubmissionNo + 1, BaseSubmissionNo: current.LatestSubmissionNo, Verdict: evaluation.Verdict, Summary: evaluation.Snapshot.Summary, FinishRun: evaluation.Snapshot.FinishRun, CreatedAt: now}
	if _, err = tx.ExecContext(ctx, `INSERT INTO submission(submission_id,run_id,submission_no,base_submission_no,idempotency_key,request_digest,payload_json,verdict,summary,finish_run,created_by,created_at)
  VALUES($1,(SELECT id FROM guardrail_run WHERE run_id=$2),$3,$4,$5,$6,$7,$8,$9,$10,$11,$12)`, sub.ID, runID, sub.SubmissionNo, sub.BaseSubmissionNo, input.IdempotencyKey, evaluation.RequestDigest, evaluation.CanonicalJSON, sub.Verdict, sub.Summary, sub.FinishRun, scope.ActorID, s.driver.storedTime(sub.CreatedAt)); err != nil {
		return runapp.SnapshotSubmission{}, false, runError(err)
	}
	for i, check := range evaluation.Snapshot.Checks {
		for j, evidence := range check.Evidence {
			observed, parseErr := time.Parse(time.RFC3339Nano, evidence.ObservedAt)
			if parseErr != nil {
				return runapp.SnapshotSubmission{}, false, runError(parseErr)
			}
			observedAt := s.driver.storedObservedTime(observed)
			if _, err = tx.ExecContext(ctx, `INSERT INTO evidence(submission_id,run_id,check_id,requirement_id,observed_at,query_summary,result_summary,reference,evidence_digest)
    VALUES((SELECT id FROM submission WHERE submission_id=$1),(SELECT id FROM guardrail_run WHERE run_id=$2),$3,$4,$5,$6,$7,$8,$9)`, sub.ID, runID, check.CheckID, evidence.RequirementID, observedAt, evidence.QuerySummary, evidence.ResultSummary, evidence.Reference, evaluation.EvidenceDigests[i][j]); err != nil {
				return runapp.SnapshotSubmission{}, false, runError(err)
			}
		}
	}
	if sub.FinishRun {
		finishSQL := `UPDATE guardrail_run SET latest_submission_no=$1,status='FINISHED',
 final_submission_id=(SELECT id FROM submission WHERE submission_id=$2),finished_at=$3,
 result_verdict=$4,decision_verdict=$5,decision_expires_at=` + s.driver.addSeconds("$6", "decision_ttl_seconds") + ` WHERE run_id=$7`
		_, err = tx.ExecContext(ctx, finishSQL, sub.SubmissionNo, sub.ID, s.driver.storedTime(now), sub.Verdict, evaluation.Decision, s.driver.storedTime(now), runID)
	} else {
		_, err = tx.ExecContext(ctx, "UPDATE guardrail_run SET latest_submission_no=$1 WHERE run_id=$2", sub.SubmissionNo, runID)
	}
	if err != nil {
		return runapp.SnapshotSubmission{}, false, runError(err)
	}
	if _, err = tx.ExecContext(ctx, "INSERT INTO audit_event(event_type,actor_id,workspace_id,project_id,occurred_at,resource_type,resource_id) VALUES('submission_created',$1,(SELECT id FROM workspace WHERE workspace_id=$2),(SELECT id FROM project WHERE project_id=$3),$4,'submission',$5)", scope.ActorID, scope.WorkspaceID, scope.ProjectID, s.driver.storedTime(now), sub.ID); err != nil {
		return runapp.SnapshotSubmission{}, false, runError(err)
	}
	if err = tx.Commit(); err != nil {
		return runapp.SnapshotSubmission{}, false, runError(err)
	}
	return sub, true, nil
}

func expirePolicyRun(ctx context.Context, tx *sql.Tx, driver driverDefinition, scope runapp.Scope, current runapp.PolicyRun, now int64) error {
	if current.Status != "OPEN" || now < current.DeadlineAt {
		return nil
	}
	if _, err := tx.ExecContext(ctx, `UPDATE guardrail_run SET status='EXPIRED',expired_at=deadline_at,reason_code='RUN_EXPIRED',
 result_verdict='UNKNOWN',decision_verdict='DENY',decision_expires_at=`+driver.addSeconds("deadline_at", "decision_ttl_seconds")+` WHERE run_id=$1 AND status='OPEN'`, current.ID); err != nil {
		return runError(err)
	}
	if _, err := tx.ExecContext(ctx, "INSERT INTO audit_event(event_type,actor_id,workspace_id,project_id,occurred_at,resource_type,resource_id) VALUES('run_expired','system:run-expiry',(SELECT id FROM workspace WHERE workspace_id=$1),(SELECT id FROM project WHERE project_id=$2),$3,'run',$4)", scope.WorkspaceID, scope.ProjectID, driver.storedTime(now), current.ID); err != nil {
		return runError(err)
	}
	return nil
}
func (s *Runs) RefreshPolicyRun(ctx context.Context, scope runapp.Scope, id string, now int64) (runapp.PolicyRun, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return runapp.PolicyRun{}, runError(err)
	}
	defer tx.Rollback()
	current, err := refreshPolicyRunTx(ctx, tx, s.driver, scope, id, now)
	if err != nil {
		return runapp.PolicyRun{}, err
	}
	if err = tx.Commit(); err != nil {
		return runapp.PolicyRun{}, runError(err)
	}
	return current, nil
}

func refreshPolicyRunTx(ctx context.Context, tx *sql.Tx, driver driverDefinition, scope runapp.Scope, id string, now int64) (runapp.PolicyRun, error) {
	current, err := policyRunByID(ctx, tx, scope, id)
	if err != nil {
		return runapp.PolicyRun{}, err
	}
	if err := visibleRunScene(ctx, tx, scope, current.SceneKey); err != nil {
		return runapp.PolicyRun{}, err
	}
	if current.Status == "OPEN" && now >= current.DeadlineAt {
		locked, err := tx.ExecContext(ctx, "UPDATE guardrail_run SET latest_submission_no=latest_submission_no WHERE run_id=$1 AND status='OPEN'", id)
		if err != nil {
			return runapp.PolicyRun{}, runError(err)
		}
		n, err := locked.RowsAffected()
		if err != nil {
			return runapp.PolicyRun{}, runError(err)
		}
		current, err = policyRunByID(ctx, tx, scope, id)
		if err != nil {
			return runapp.PolicyRun{}, err
		}
		if n == 1 && current.Status == "OPEN" {
			if err = expirePolicyRun(ctx, tx, driver, scope, current, now); err != nil {
				return runapp.PolicyRun{}, err
			}
			current, err = policyRunByID(ctx, tx, scope, id)
			if err != nil {
				return runapp.PolicyRun{}, err
			}
		}
	}
	return current, nil
}
func (s *Runs) RotatePolicySubmissionCredential(ctx context.Context, scope runapp.Scope, id, hash string, clock func() int64) (runapp.PolicyRun, error) {
	if clock == nil {
		return runapp.PolicyRun{}, runapp.ErrInvalid
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return runapp.PolicyRun{}, runError(err)
	}
	defer tx.Rollback()
	locked, err := tx.ExecContext(ctx, "UPDATE guardrail_run SET latest_submission_no=latest_submission_no WHERE workspace_id=(SELECT id FROM workspace WHERE workspace_id=$1) AND project_id=(SELECT id FROM project WHERE project_id=$2) AND run_id=$3 AND status='OPEN' AND EXISTS (SELECT 1 FROM scene s WHERE s.workspace_id=guardrail_run.workspace_id AND s.project_id=guardrail_run.project_id AND s.scene_key=guardrail_run.scene_key AND s.deleted_at IS NULL)", scope.WorkspaceID, scope.ProjectID, id)
	if err != nil {
		return runapp.PolicyRun{}, runError(err)
	}
	n, err := locked.RowsAffected()
	if err != nil {
		return runapp.PolicyRun{}, runError(err)
	}
	current, err := policyRunByID(ctx, tx, scope, id)
	if err != nil {
		return runapp.PolicyRun{}, err
	}
	if err := visibleRunScene(ctx, tx, scope, current.SceneKey); err != nil {
		return runapp.PolicyRun{}, err
	}
	if n == 0 {
		if current.Status == "EXPIRED" {
			return runapp.PolicyRun{}, runapp.ErrExpired
		}
		return runapp.PolicyRun{}, runapp.ErrCompleted
	}
	now := clock()
	if now >= current.DeadlineAt {
		if err = expirePolicyRun(ctx, tx, s.driver, scope, current, now); err != nil {
			return runapp.PolicyRun{}, err
		}
		if err = tx.Commit(); err != nil {
			return runapp.PolicyRun{}, runError(err)
		}
		return runapp.PolicyRun{}, runapp.ErrExpired
	}
	if _, err = tx.ExecContext(ctx, "UPDATE run_submission_credential SET token_hash=$1,created_at=$2 WHERE run_id=(SELECT id FROM guardrail_run WHERE run_id=$3)", hash, s.driver.storedTime(now), id); err != nil {
		return runapp.PolicyRun{}, runError(err)
	}
	if _, err = tx.ExecContext(ctx, "INSERT INTO audit_event(event_type,actor_id,workspace_id,project_id,occurred_at,resource_type,resource_id) VALUES('run_submission_token_rotated',$1,(SELECT id FROM workspace WHERE workspace_id=$2),(SELECT id FROM project WHERE project_id=$3),$4,'run',$5)", scope.ActorID, scope.WorkspaceID, scope.ProjectID, s.driver.storedTime(now), id); err != nil {
		return runapp.PolicyRun{}, runError(err)
	}
	if err = tx.Commit(); err != nil {
		return runapp.PolicyRun{}, runError(err)
	}
	return current, nil
}

// ListPolicyRuns pages by (created_at,id); overdue OPEN rows are selected as
// EXPIRED and then persisted before a page is returned. Ordinary pages use
// one read query; overdue rows share one transaction for their transitions.
func (s *Runs) ListPolicyRuns(ctx context.Context, scope runapp.Scope, sceneKey, businessID, status, result, createdBy, referenceKind, referenceID string, limit int, cursorAt int64, cursorID string, now int64) ([]runapp.PolicyRunSummary, bool, error) {
	if limit < 1 || limit > 100 {
		return nil, false, runapp.ErrInvalid
	}
	if (referenceKind == "") != (referenceID == "") || (referenceKind != "" && !(resource.Reference{Kind: referenceKind, ID: referenceID}).Valid()) {
		return nil, false, runapp.ErrInvalid
	}
	from := policyRunFrom
	where := ""
	scopeWhere := "EXISTS (SELECT 1 FROM scene s WHERE s.workspace_id=gr.workspace_id AND s.project_id=gr.project_id AND s.scene_key=gr.scene_key AND s.deleted_at IS NULL) AND gr.workspace_id=(SELECT id FROM workspace WHERE workspace_id=$1) AND gr.project_id=(SELECT id FROM project WHERE project_id=$2)"
	order := "gr.created_at DESC,gr.run_id DESC"
	limitPlaceholder := "$19"
	resultCheck, resultTime, resultValue := "$16", "$17", "$18"
	cursorCreated, cursorKey := "gr.created_at", "gr.run_id"
	if referenceKind != "" {
		from = " FROM run_reference rr JOIN guardrail_run gr ON gr.id=rr.run_id" + policyRunJoins
		scopeWhere = "EXISTS (SELECT 1 FROM scene s WHERE s.workspace_id=gr.workspace_id AND s.project_id=gr.project_id AND s.scene_key=gr.scene_key AND s.deleted_at IS NULL) AND rr.workspace_id=(SELECT id FROM workspace WHERE workspace_id=$1) AND rr.project_id=(SELECT id FROM project WHERE project_id=$2)"
		where = " AND rr.ref_kind=$16 AND rr.ref_id=$17"
		order = "rr.run_created_at DESC,rr.run_key DESC"
		limitPlaceholder = "$21"
		resultCheck, resultTime, resultValue = "$18", "$19", "$20"
		cursorCreated, cursorKey = "rr.run_created_at", "rr.run_key"
	}
	// Use one argument per placeholder occurrence for positional-binding adapters.
	query := `SELECT gr.run_id,gr.business_id,gr.scene_key,p.policy_id,pr.policy_revision_id,gr.spec_digest,gr.status,
 gr.change_set_digest,gr.run_ttl_seconds,gr.deadline_at,gr.latest_submission_no,
 fs.submission_id,gr.created_at,gr.finished_at,gr.expired_at,gr.result_verdict,gr.decision_verdict,gr.decision_expires_at,gr.created_by` + from + `
 WHERE ` + scopeWhere + `
 AND ($3='' OR gr.scene_key=$4)
 AND ($5='' OR gr.business_id=$6)
 AND ($7='' OR (CASE WHEN gr.status='OPEN' AND gr.deadline_at<=$8 THEN 'EXPIRED' ELSE gr.status END)=$9)
	AND ($10='' OR gr.created_by=$11)
	AND ($12=0 OR ` + cursorCreated + `<$13 OR (` + cursorCreated + `=$14 AND ` + cursorKey + `<$15))
	` + where + ` AND (` + resultCheck + `='' OR (CASE WHEN gr.status='OPEN' AND gr.deadline_at<=` + resultTime + ` THEN 'UNKNOWN' ELSE gr.result_verdict END)=` + resultValue + `) ORDER BY ` + order + ` LIMIT ` + limitPlaceholder
	args := []any{scope.WorkspaceID, scope.ProjectID, sceneKey, sceneKey, businessID, businessID, status, s.driver.storedTime(now), status, createdBy, createdBy, cursorAt, s.driver.storedTime(cursorAt), s.driver.storedTime(cursorAt), cursorID}
	if referenceKind != "" {
		args = append(args, referenceKind, referenceID)
	}
	args = append(args, result, s.driver.storedTime(now), result, limit+1)
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, false, runError(err)
	}
	out := []runapp.PolicyRunSummary{}
	for rows.Next() {
		run, scanErr := scanPolicyRunSummary(rows)
		if scanErr != nil {
			rows.Close()
			return nil, false, scanErr
		}
		out = append(out, run)
	}
	if err = rows.Err(); err != nil {
		rows.Close()
		return nil, false, runError(err)
	}
	if err = rows.Close(); err != nil {
		return nil, false, runError(err)
	}
	more := len(out) > limit
	if more {
		out = out[:limit]
	}
	var overdue []int
	for i, run := range out {
		if run.Status == "OPEN" && now >= run.DeadlineAt {
			overdue = append(overdue, i)
		}
	}
	if len(overdue) > 0 {
		tx, err := s.db.BeginTx(ctx, nil)
		if err != nil {
			return nil, false, runError(err)
		}
		defer tx.Rollback()
		for _, i := range overdue {
			run, err := refreshPolicyRunTx(ctx, tx, s.driver, scope, out[i].ID, now)
			if err != nil {
				return nil, false, err
			}
			out[i] = run.Summary()
		}
		if err = tx.Commit(); err != nil {
			return nil, false, runError(err)
		}
	}
	ids := make([]string, len(out))
	for i := range out {
		ids[i] = out[i].ID
	}
	refs, err := loadRunReferences(ctx, s.db, scope, ids)
	if err != nil {
		return nil, false, err
	}
	for i := range out {
		out[i].References = refs[out[i].ID]
	}
	return out, more, nil
}

// CountPolicyRuns uses the same scope, live Scene and effective verdict rules as
// ListPolicyRuns, without loading payloads or walking cursor pages.
func (s *Runs) CountPolicyRuns(ctx context.Context, scope runapp.Scope, sceneKey, businessID, status, result, createdBy, referenceKind, referenceID string, now int64) (int64, error) {
	if (referenceKind == "") != (referenceID == "") || (referenceKind != "" && !(resource.Reference{Kind: referenceKind, ID: referenceID}).Valid()) {
		return 0, runapp.ErrInvalid
	}
	from := " FROM guardrail_run gr"
	where := "gr.workspace_id=(SELECT id FROM workspace WHERE workspace_id=$1) AND gr.project_id=(SELECT id FROM project WHERE project_id=$2)"
	if referenceKind != "" {
		from = " FROM run_reference rr JOIN guardrail_run gr ON gr.id=rr.run_id"
		where = "rr.workspace_id=(SELECT id FROM workspace WHERE workspace_id=$1) AND rr.project_id=(SELECT id FROM project WHERE project_id=$2) AND rr.ref_kind=$3 AND rr.ref_id=$4"
	}
	args := []any{scope.WorkspaceID, scope.ProjectID}
	if referenceKind != "" {
		args = append(args, referenceKind, referenceID)
	}
	add := func(column, value string) {
		if value != "" {
			args = append(args, value)
			where += fmt.Sprintf(" AND %s=$%d", column, len(args))
		}
	}
	add("gr.scene_key", sceneKey)
	add("gr.business_id", businessID)
	add("gr.created_by", createdBy)
	if status != "" || result != "" {
		args = append(args, s.driver.storedTime(now))
		overdue := fmt.Sprintf("gr.status='OPEN' AND gr.deadline_at<=$%d", len(args))
		// Each placeholder occurs once, including for positional-binding drivers.
		if status != "" {
			add("(CASE WHEN "+overdue+" THEN 'EXPIRED' ELSE gr.status END)", status)
		}
		if result != "" {
			if status != "" {
				args = append(args, s.driver.storedTime(now))
				overdue = fmt.Sprintf("gr.status='OPEN' AND gr.deadline_at<=$%d", len(args))
			}
			add("(CASE WHEN "+overdue+" THEN 'UNKNOWN' ELSE gr.result_verdict END)", result)
		}
	}
	where += " AND EXISTS (SELECT 1 FROM scene s WHERE s.workspace_id=gr.workspace_id AND s.project_id=gr.project_id AND s.scene_key=gr.scene_key AND s.deleted_at IS NULL)"
	var total int64
	err := s.db.QueryRowContext(ctx, "SELECT COUNT(*)"+from+" WHERE "+where, args...).Scan(&total)
	return total, runError(err)
}

// GetRunPolicyRevision returns the Spec content frozen when this Run was created.
func (s *Runs) GetRunPolicyRevision(ctx context.Context, scope runapp.Scope, runID string) (spec.PolicyRevision, error) {
	var revision spec.PolicyRevision
	var metadata, raw sql.NullString
	err := s.db.QueryRowContext(ctx, `SELECT pr.policy_revision_id,p.policy_id,pr.revision_number,COALESCE(gr.spec_yaml,pr.yaml),gr.spec_digest,pr.published_at,pr.published_by,pr.status,pr.updated_by,pr.updated_at,pr.metadata_json,gr.selection_json
 FROM policy_revision pr JOIN policy p ON p.id=pr.policy_id JOIN guardrail_run gr ON gr.policy_revision_id=pr.id
 WHERE gr.workspace_id=(SELECT id FROM workspace WHERE workspace_id=$1) AND gr.project_id=(SELECT id FROM project WHERE project_id=$2) AND gr.run_id=$3`, scope.WorkspaceID, scope.ProjectID, runID).Scan(
		&revision.ID, &revision.PolicyID, &revision.RevisionNumber, &revision.YAML, &revision.Digest, scanOptionalUnixSeconds(&revision.PublishedAt), &revision.PublishedBy, &revision.Status, &revision.UpdatedBy, scanUnixSeconds(&revision.UpdatedAt), &metadata, &raw,
	)
	if err != nil {
		return spec.PolicyRevision{}, runError(err)
	}
	if metadata.Valid {
		revision.Metadata = json.RawMessage(metadata.String)
	}
	if raw.Valid {
		var selection runapp.Selection
		if json.Unmarshal([]byte(raw.String), &selection) != nil {
			return spec.PolicyRevision{}, runapp.ErrUnavailable
		}
		if selection.RevisionStatus == "DRAFT" {
			revision.Status = "DRAFT"
			revision.RevisionNumber, revision.PublishedAt, revision.PublishedBy = nil, nil, nil
			revision.Metadata = nil
		}
	}
	return revision, nil
}

func (s *Runs) GetRunSubmission(ctx context.Context, scope runapp.Scope, runID, submissionID string) (runapp.StoredSubmission, error) {
	var out runapp.StoredSubmission
	var payload string
	err := s.db.QueryRowContext(ctx, `SELECT sub.submission_id,gr.run_id,sub.submission_no,sub.base_submission_no,sub.verdict,sub.summary,sub.finish_run,sub.created_at,sub.payload_json
 FROM submission sub JOIN guardrail_run gr ON gr.id=sub.run_id JOIN scene s ON s.workspace_id=gr.workspace_id AND s.project_id=gr.project_id AND s.scene_key=gr.scene_key AND s.deleted_at IS NULL
 WHERE gr.workspace_id=(SELECT id FROM workspace WHERE workspace_id=$1) AND gr.project_id=(SELECT id FROM project WHERE project_id=$2) AND gr.run_id=$3 AND sub.submission_id=$4`, scope.WorkspaceID, scope.ProjectID, runID, submissionID).Scan(&out.ID, &out.RunID, &out.SubmissionNo, &out.BaseSubmissionNo, &out.Verdict, &out.Summary, &out.FinishRun, scanUnixSeconds(&out.CreatedAt), &payload)
	if err != nil {
		return runapp.StoredSubmission{}, runError(err)
	}
	if err = json.Unmarshal([]byte(payload), &out.Snapshot); err != nil {
		return runapp.StoredSubmission{}, runError(err)
	}
	return out, nil
}

func (s *Runs) ListRunSubmissions(ctx context.Context, scope runapp.Scope, runID string, limit int, before int64) (runapp.SubmissionPage, error) {
	if limit < 1 || limit > 50 || before < 0 {
		return runapp.SubmissionPage{}, runapp.ErrInvalid
	}
	var exists int
	if err := s.db.QueryRowContext(ctx, "SELECT 1 FROM guardrail_run gr JOIN scene s ON s.workspace_id=gr.workspace_id AND s.project_id=gr.project_id AND s.scene_key=gr.scene_key AND s.deleted_at IS NULL WHERE gr.workspace_id=(SELECT id FROM workspace WHERE workspace_id=$1) AND gr.project_id=(SELECT id FROM project WHERE project_id=$2) AND gr.run_id=$3", scope.WorkspaceID, scope.ProjectID, runID).Scan(&exists); err != nil {
		return runapp.SubmissionPage{}, runError(err)
	}
	rows, err := s.db.QueryContext(ctx, `SELECT sub.submission_id,gr.run_id,sub.submission_no,sub.base_submission_no,sub.verdict,sub.summary,sub.finish_run,sub.created_at
 FROM submission sub JOIN guardrail_run gr ON gr.id=sub.run_id JOIN scene s ON s.workspace_id=gr.workspace_id AND s.project_id=gr.project_id AND s.scene_key=gr.scene_key AND s.deleted_at IS NULL
 WHERE gr.workspace_id=(SELECT id FROM workspace WHERE workspace_id=$1) AND gr.project_id=(SELECT id FROM project WHERE project_id=$2) AND gr.run_id=$3 AND ($4=0 OR sub.submission_no<$5)
 ORDER BY sub.submission_no DESC LIMIT $6`, scope.WorkspaceID, scope.ProjectID, runID, before, before, limit+1)
	if err != nil {
		return runapp.SubmissionPage{}, runError(err)
	}
	defer rows.Close()
	page := runapp.SubmissionPage{Items: []runapp.SnapshotSubmission{}}
	for rows.Next() {
		var sub runapp.SnapshotSubmission
		if err := rows.Scan(&sub.ID, &sub.RunID, &sub.SubmissionNo, &sub.BaseSubmissionNo, &sub.Verdict, &sub.Summary, &sub.FinishRun, scanUnixSeconds(&sub.CreatedAt)); err != nil {
			return runapp.SubmissionPage{}, runError(err)
		}
		page.Items = append(page.Items, sub)
	}
	if err := rows.Err(); err != nil {
		return runapp.SubmissionPage{}, runError(err)
	}
	if len(page.Items) > limit {
		page.Items = page.Items[:limit]
		last := page.Items[len(page.Items)-1].SubmissionNo
		page.NextBefore = &last
	}
	return page, nil
}
