// Package evaluator runs independent processes and maps their observations to
// the frozen GuardrailSpec. It does not depend on any LLM SDK.
package evaluator

import (
	"encoding/json"
	"errors"
	"strings"
	"time"

	domainrun "github.com/alibaba/open-guardrail/internal/domain/run"
	"github.com/alibaba/open-guardrail/internal/domain/spec"
	"github.com/alibaba/open-guardrail/internal/pack"
)

const InputVersion = "guardrail.evaluator-input/v1"
const OutputVersion = "guardrail.evaluator-output/v1"

type FrozenSpec struct {
	RevisionID string        `json:"revisionId"`
	Digest     string        `json:"digest"`
	YAML       string        `json:"yaml"`
	Checks     []FrozenCheck `json:"checks"`
}

type FrozenCheck struct {
	CheckID              string                     `json:"checkId"`
	EvidenceRequirements []spec.EvidenceRequirement `json:"evidenceRequirements"`
}

func FreezeChecks(checks []spec.Check) []FrozenCheck {
	values := make([]FrozenCheck, 0, len(checks))
	for _, check := range checks {
		values = append(values, FrozenCheck{CheckID: check.ID, EvidenceRequirements: check.EvidenceRequirements})
	}
	return values
}

type Input struct {
	OCRSelection   *pack.OCRSelection `json:"ocrSelection,omitempty"`
	SchemaVersion  string             `json:"schemaVersion"`
	PackName       string             `json:"packName"`
	SceneKey       string             `json:"sceneKey"`
	RunID          string             `json:"runId"`
	ActionContext  json.RawMessage    `json:"actionContext"`
	FrozenSpec     FrozenSpec         `json:"frozenSpec"`
	Config         pack.Config        `json:"config"`
	TimeoutSeconds int                `json:"timeoutSeconds"`
}

type Coverage struct {
	Status      string `json:"status"`
	FailedUnits int    `json:"failedUnits"`
	Reason      string `json:"reason"`
}

type Finding struct {
	Path      string `json:"path"`
	StartLine int    `json:"startLine"`
	Severity  string `json:"severity"`
	Category  string `json:"category,omitempty"`
	Content   string `json:"content"`
}

type Output struct {
	SchemaVersion    string                    `json:"schemaVersion"`
	EvaluatorVersion string                    `json:"evaluatorVersion"`
	DurationMS       int64                     `json:"durationMs"`
	Coverage         Coverage                  `json:"coverage"`
	Checks           []domainrun.CheckSnapshot `json:"checks"`
	Findings         []Finding                 `json:"findings,omitempty"`
}

func applies(requirement spec.EvidenceRequirement, verdict string) bool {
	for _, value := range requirement.AppliesToVerdicts {
		if value == verdict {
			return true
		}
	}
	return false
}

func unknownCheck(check spec.Check, reason string, now time.Time) domainrun.CheckSnapshot {
	value := domainrun.CheckSnapshot{CheckID: check.ID, Verdict: "UNKNOWN", Summary: reason, Evidence: []domainrun.Observation{}}
	for _, requirement := range check.EvidenceRequirements {
		if applies(requirement, "UNKNOWN") {
			value.Evidence = append(value.Evidence, domainrun.Observation{
				RequirementID: requirement.ID, ObservedAt: now.UTC().Format(time.RFC3339Nano),
				QuerySummary:  "Independent evaluator diagnostic",
				ResultSummary: reason,
			})
		}
	}
	return value
}

// Snapshot validates the final object with the same domain validator as the
// server. Malformed output never becomes PASS, including partial exit-0 reviews.
func Snapshot(frozen spec.Document, canonical string, out Output, runErr error, baseSubmission int64, now time.Time) (domainrun.SubmissionSnapshot, error) {
	reason := ""
	if runErr != nil {
		// Error classes are deliberately fixed: provider stderr can contain keys.
		reason = "Independent evaluator failed, timed out, or returned invalid output."
		var failure *processFailure
		if errors.As(runErr, &failure) {
			reason = failure.Error()
		}
	} else if out.SchemaVersion != OutputVersion {
		reason = "Independent evaluator output schema is unsupported."
	}
	provided := map[string]domainrun.CheckSnapshot{}
	for _, check := range out.Checks {
		if _, duplicate := provided[check.CheckID]; duplicate {
			reason = "Independent evaluator returned duplicate check IDs."
		}
		provided[check.CheckID] = check
	}
	value := domainrun.SubmissionSnapshot{BaseSubmissionNo: baseSubmission, FinishRun: true, Verdict: "PASS",
		Summary: "Independent evaluation completed.", Checks: []domainrun.CheckSnapshot{}}
	for _, check := range frozen.Spec.Checks {
		actual, exists := provided[check.ID]
		if reason != "" || !exists {
			why := reason
			if why == "" {
				why = "Independent evaluator did not return this required check."
			}
			actual = unknownCheck(check, why, now)
		} else {
			valid := actual.Verdict == "PASS" || actual.Verdict == "BLOCKED" || actual.Verdict == "UNKNOWN"
			evidence := []domainrun.Observation{}
			for _, observation := range actual.Evidence {
				for _, requirement := range check.EvidenceRequirements {
					if observation.RequirementID == requirement.ID && applies(requirement, actual.Verdict) {
						evidence = append(evidence, observation)
					}
				}
			}
			actual.Evidence = evidence
			for _, requirement := range check.EvidenceRequirements {
				if !applies(requirement, actual.Verdict) {
					continue
				}
				found := false
				for _, observation := range evidence {
					if observation.RequirementID == requirement.ID && observation.ObservedAt != "" &&
						strings.TrimSpace(observation.QuerySummary) != "" && strings.TrimSpace(observation.ResultSummary) != "" {
						found = true
					}
				}
				valid = valid && found
			}
			if !valid {
				actual = unknownCheck(check, "Required evaluator verdict or evidence is missing.", now)
			} else if (out.Coverage.Status != "complete" || out.Coverage.FailedUnits != 0) && actual.Verdict != "BLOCKED" {
				actual = unknownCheck(check, "Independent review coverage is incomplete.", now)
			}
		}
		value.Checks = append(value.Checks, actual)
	}
	aggregate(&value)
	if _, err := domainrun.EvaluateSnapshot(canonical, value); err != nil {
		// Invalid timestamps, sensitive evidence and oversized summaries also deny.
		value.Checks = nil
		for _, check := range frozen.Spec.Checks {
			value.Checks = append(value.Checks, unknownCheck(check, "Evaluator evidence did not satisfy the frozen Spec.", now))
		}
		aggregate(&value)
		if _, err := domainrun.EvaluateSnapshot(canonical, value); err != nil {
			return value, errors.New("cannot construct a valid diagnostic Submission for this Spec")
		}
	}
	return value, nil
}

func aggregate(value *domainrun.SubmissionSnapshot) {
	value.Verdict = "PASS"
	for _, check := range value.Checks {
		if check.Verdict == "BLOCKED" {
			value.Verdict = "BLOCKED"
		} else if check.Verdict == "UNKNOWN" && value.Verdict == "PASS" {
			value.Verdict = "UNKNOWN"
		}
	}
	if value.Verdict != "PASS" {
		value.Summary = "Independent evaluation denied the action; inspect the per-check evidence."
	}
}
