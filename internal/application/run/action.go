package run

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/alibaba/open-guardrail/extension/resource"
	"github.com/alibaba/open-guardrail/internal/application/spec"
)

type CheckActionInput struct {
	SceneKey   string                  `json:"sceneKey"`
	BusinessID string                  `json:"businessId"`
	Resources  []resource.Reference    `json:"resources,omitempty"`
	ChangeSet  json.RawMessage         `json:"changeSet,omitempty"`
	References []resource.RunReference `json:"references,omitempty"`
}

type ActionSubmissionCredential struct {
	RunID     string `json:"runId"`
	Token     string `json:"token"`
	ExpiresAt int64  `json:"expiresAt"`
}

type CheckActionResult struct {
	Reasons              []string                    `json:"reasons,omitempty"`
	Outcome              string                      `json:"outcome"`
	Replayed             bool                        `json:"replayed"`
	Run                  *PolicyRun                  `json:"run,omitempty"`
	PolicyRevision       *spec.PolicyRevision        `json:"policyRevision,omitempty"`
	FinalSubmission      *StoredSubmission           `json:"finalSubmission,omitempty"`
	SubmissionURL        string                      `json:"submissionUrl,omitempty"`
	SubmissionCredential *ActionSubmissionCredential `json:"submissionCredential,omitempty"`
}

// CheckAction checks current inputs rather than replaying a historical HTTP
// response. It does not grant base resource authorization or execute the action.
func (s *Service) CheckAction(ctx context.Context, scope Scope, input CheckActionInput) (CheckActionResult, error) {
	if scope.SubmissionCredentialHash != "" {
		return CheckActionResult{}, ErrUnauthorized
	}
	if scope.ActorID == "" || scope.WorkspaceID == "" || scope.ProjectID == "" || !ValidBusinessID(input.BusinessID) || input.SceneKey == "" {
		return CheckActionResult{}, ErrInvalid
	}
	if len(input.ChangeSet) == 0 {
		input.ChangeSet = json.RawMessage(`{}`)
	}
	if s.scenePlugins == nil {
		return CheckActionResult{}, ErrUnavailable
	}
	run, created, token, err := s.create(ctx, scope, CreateInput{
		SceneKey: input.SceneKey, BusinessID: input.BusinessID, Resources: input.Resources,
		References: input.References, ChangeSet: input.ChangeSet,
	}, true)
	if errors.Is(err, ErrActionNotEnabled) {
		return CheckActionResult{Outcome: "NOT_ENABLED", Reasons: []string{"No matching policy binding or Scene default policy"}}, nil
	}
	if errors.Is(err, ErrNotFound) {
		return CheckActionResult{}, ErrSceneNotFound
	}
	if err != nil {
		return CheckActionResult{}, err
	}
	return s.actionResult(ctx, scope, run, !created, token)
}

func (run PolicyRun) ActionValid(now int64) bool {
	return (run.Status == "OPEN" && run.DeadlineAt > now) ||
		(run.Status == "FINISHED" && run.DecisionExpiresAt != nil && *run.DecisionExpiresAt > now)
}

func (s *Service) actionResult(ctx context.Context, scope Scope, run PolicyRun, reused bool, token string) (CheckActionResult, error) {
	out := CheckActionResult{Outcome: "DENY", Replayed: reused, Run: &run}

	if run.Status == "OPEN" {
		revision, err := s.repository.GetRunPolicyRevision(ctx, scope, run.ID)
		if err != nil {
			return CheckActionResult{}, err
		}
		if revision.ID != run.PolicyRevisionID || revision.PolicyID != run.PolicyID || revision.Status != "PUBLISHED" {
			return CheckActionResult{}, ErrUnavailable
		}

		out.Outcome = "NEED_EVIDENCE"
		out.PolicyRevision = &revision
		if token != "" {
			out.SubmissionCredential = &ActionSubmissionCredential{RunID: run.ID, Token: token, ExpiresAt: run.DeadlineAt}
		}
	} else if run.Status == "FINISHED" {
		if run.FinalSubmissionID == nil {
			return CheckActionResult{}, ErrUnavailable
		}

		if run.Result != nil && *run.Result == "PASS" && run.Decision != nil && *run.Decision == "ALLOW" {
			out.Outcome = "ALLOW"
		} else {
			final, err := s.repository.GetRunSubmission(ctx, scope, run.ID, *run.FinalSubmissionID)
			if err != nil {
				return CheckActionResult{}, err
			}
			if final.ID != *run.FinalSubmissionID || final.RunID != run.ID {
				return CheckActionResult{}, ErrUnavailable
			}
			out.FinalSubmission = &final
		}
	}
	// Reads above may consume the remainder of a short validity window.
	if !run.ActionValid(s.now().Unix()) {
		return CheckActionResult{}, ErrExpired
	}
	return out, nil
}
