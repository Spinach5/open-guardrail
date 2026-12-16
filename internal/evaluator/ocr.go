package evaluator

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	domainrun "github.com/alibaba/open-guardrail/internal/domain/run"
	"github.com/alibaba/open-guardrail/internal/localdaemon"
	"github.com/alibaba/open-guardrail/internal/pack"
)

type ocrItem struct {
	ID   string `json:"item_id"`
	Path string `json:"path"`
}

var frozenCommit = regexp.MustCompile(`^[0-9a-f]{40}([0-9a-f]{24})?$`)
var repoDigest = regexp.MustCompile(`^[0-9a-f]{64}$`)

type ocrReport struct {
	Status       string `json:"status"`
	ReviewStatus string `json:"review_status"`
	Partial      bool   `json:"partial"`
	FailedGroups int    `json:"failed_groups"`
	Summary      struct {
		BudgetExceeded bool `json:"budget_exceeded"`
	} `json:"summary"`
	Comments []struct {
		Path      string `json:"path"`
		StartLine int    `json:"start_line"`
		Severity  string `json:"severity"`
		Category  string `json:"category"`
		Content   string `json:"content"`
	} `json:"comments"`
	Manifest *struct {
		SchemaVersion string          `json:"schema_version"`
		Operation     string          `json:"operation"`
		TerminalState string          `json:"terminal_state"`
		RunFailure    json.RawMessage `json:"run_failure"`
		Input         struct {
			Mode string `json:"mode"`
			Base string `json:"resolved_base"`
			Head string `json:"resolved_head"`
		} `json:"input"`
		Coverage struct {
			Selected  []ocrItem `json:"selected"`
			Completed []ocrItem `json:"completed"`
			Reused    []ocrItem `json:"reused"`
			Failed    []ocrItem `json:"failed"`
			Waived    []ocrItem `json:"waived"`
		} `json:"coverage"`
	} `json:"manifest"`
}

// ParseOCR consumes OCR 1.14.8's versioned manifest, including its disjoint
// coverage partitions. Exit status or an empty findings list is not coverage.
func ParseOCR(data []byte, base, head string, severities []string) (Output, string, error) {
	out := Output{SchemaVersion: OutputVersion, EvaluatorVersion: "ocr.run-manifest/v1",
		Coverage: Coverage{Status: "partial", FailedUnits: 1}}
	var report ocrReport
	if json.Unmarshal(data, &report) != nil || report.Manifest == nil {
		return out, "UNKNOWN", errors.New("OCR did not return a supported coverage manifest")
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(data, &fields) != nil || fields["comments"] == nil {
		return out, "UNKNOWN", errors.New("OCR output omitted its findings collection")
	}
	m := report.Manifest
	if m.SchemaVersion != "ocr.run-manifest/v1" || m.Operation != "review" ||
		m.Input.Mode != "range" || m.Input.Base != base || m.Input.Head != head {
		return out, "UNKNOWN", errors.New("OCR manifest does not match the frozen commit range")
	}
	if len(severities) == 0 {
		severities = []string{"critical", "high"}
	}
	blocking := map[string]bool{}
	for _, severity := range severities {
		if severity != "critical" && severity != "high" && severity != "medium" && severity != "low" {
			return out, "UNKNOWN", errors.New("unsupported blocking severity")
		}
		blocking[severity] = true
	}
	verdict := "PASS"
	for _, comment := range report.Comments {
		severity := strings.ToLower(comment.Severity)
		if severity != "critical" && severity != "high" && severity != "medium" && severity != "low" {
			return out, "UNKNOWN", errors.New("OCR finding has no recognized severity")
		}
		out.Findings = append(out.Findings, Finding{Path: comment.Path, StartLine: comment.StartLine,
			Severity: severity, Category: comment.Category, Content: comment.Content})
		if blocking[severity] {
			verdict = "BLOCKED"
		}
	}
	coverage := m.Coverage
	complete := (m.TerminalState == "complete" || m.TerminalState == "skipped") &&
		(report.Status == "complete" || report.Status == "skipped") &&
		(report.ReviewStatus == "" || report.ReviewStatus == "complete" || report.ReviewStatus == "skipped") &&
		!report.Partial && report.FailedGroups == 0 && !report.Summary.BudgetExceeded &&
		(len(m.RunFailure) == 0 || string(m.RunFailure) == "null") &&
		coverage.Selected != nil && coverage.Completed != nil && coverage.Reused != nil &&
		coverage.Failed != nil && coverage.Waived != nil && len(coverage.Failed) == 0 && len(coverage.Waived) == 0
	selected := map[string]bool{}
	for _, item := range coverage.Selected {
		if item.ID == "" || selected[item.ID] {
			complete = false
		}
		selected[item.ID] = true
	}
	covered := map[string]bool{}
	for _, set := range [][]ocrItem{coverage.Completed, coverage.Reused} {
		for _, item := range set {
			if !selected[item.ID] || covered[item.ID] {
				complete = false
			}
			covered[item.ID] = true
		}
	}
	if len(selected) != len(covered) || (m.TerminalState == "skipped" && len(selected) != 0) {
		complete = false
	}
	if complete {
		out.Coverage = Coverage{Status: "complete", FailedUnits: 0}
	} else if verdict != "BLOCKED" {
		verdict = "UNKNOWN"
	}
	return out, verdict, nil
}

func runOCR(ctx context.Context, repo string, p *pack.Pack, input Input, binary string) (Output, error) {
	var action struct {
		Base string `json:"baseSha"`
		Head string `json:"srcCommitSha"`
	}
	if json.Unmarshal(input.ActionContext, &action) != nil || !frozenCommit.MatchString(action.Base) || !frozenCommit.MatchString(action.Head) {
		return Output{}, errors.New("OCR requires a frozen Git action context")
	}
	if binary == "" {
		binary = "ocr"
	}
	temp, err := os.MkdirTemp("", "guardrail-ocr-")
	if err != nil {
		return Output{}, err
	}
	defer os.RemoveAll(temp)
	args := []string{"review", "--repo", repo, "--from", action.Base, "--to", action.Head, "--format", "json", "--audience", "agent"}
	background, err := FrozenOCRBackground(input.FrozenSpec)
	if err != nil {
		return Output{}, err
	}
	frozen := filepath.Join(temp, "background.md")
	if err := localdaemon.WriteFile(frozen, []byte(background), 0600); err != nil {
		return Output{}, err
	}
	// Override mutable OCR rule text with the frozen policy; retain built-in
	// language rules using OCR's merge_system_rule contract.
	var selection pack.OCRSelection
	if input.OCRSelection != nil {
		selection = *input.OCRSelection
	}
	rules, _ := json.Marshal(struct {
		pack.OCRSelection
		Rules []map[string]any `json:"rules"`
	}{selection, []map[string]any{{"path": "**/*", "rule": background, "merge_system_rule": true}}})
	ruleFile := filepath.Join(temp, "rules.json")
	if err := localdaemon.WriteFile(ruleFile, rules, 0600); err != nil {
		return Output{}, err
	}
	args = append(args, "--background-file", frozen, "--rule", ruleFile)
	previewEmpty := false
	if !p.Manifest.Evaluator.Config.SkipPreview {
		raw, err := runProcess(ctx, repo, binary, append(append([]string{}, args...), "--preview"), nil)
		if err != nil {
			return Output{}, err
		}
		var preview struct {
			Files []struct {
				WillReview *bool  `json:"will_review"`
				Reason     string `json:"exclude_reason"`
			} `json:"files"`
			Total      *int `json:"total_files"`
			Reviewable *int `json:"reviewable_count"`
			Excluded   *int `json:"excluded_count"`
		}
		if json.Unmarshal(raw, &preview) != nil || preview.Total == nil ||
			preview.Reviewable == nil || preview.Excluded == nil || *preview.Total != len(preview.Files) {
			return Output{}, errors.New("OCR preview coverage is invalid")
		}
		count := 0
		for _, file := range preview.Files {
			if file.WillReview == nil || (!*file.WillReview && file.Reason == "") {
				return Output{}, errors.New("OCR preview omitted a file selection decision")
			}
			if *file.WillReview {
				count++
			}
		}
		if count != *preview.Reviewable || *preview.Excluded+count != *preview.Total {
			return Output{}, errors.New("OCR preview counts do not match file decisions")
		}
		// Preview controls selection diagnostics, never authorization. Even an
		// empty preview must produce a range-bound review manifest below.
		previewEmpty = count == 0
	}
	name := filepath.Join(temp, "result.json")
	args = append(args, "--output", name)
	if p.Manifest.Evaluator.Config.EnableAnalysis {
		args = append(args, "--analysis")
	}
	if p.Manifest.Evaluator.Config.MaxTokensBudget > 0 {
		args = append(args, "--max-tokens-budget", fmt.Sprint(p.Manifest.Evaluator.Config.MaxTokensBudget))
	}
	if _, err := runProcess(ctx, repo, binary, args, nil); err != nil {
		return Output{}, err
	}
	raw, err := localdaemon.ReadRegular(name, maxOutput)
	if err != nil {
		return Output{}, errors.New("OCR did not produce a readable result")
	}
	out, verdict, err := ParseOCR(raw, action.Base, action.Head, p.Manifest.Evaluator.Config.BlockingSeverities)
	if err != nil {
		return out, err
	}
	if previewEmpty {
		out.Coverage.Reason = "previewCompleted=true; reviewableFiles=0; identity verified by review manifest"
	}
	summary := fmt.Sprintf("coverage=%s; failedUnits=%d; findings=%d", out.Coverage.Status, out.Coverage.FailedUnits, len(out.Findings))
	if out.Coverage.Reason != "" {
		summary += "; " + out.Coverage.Reason
	}
	return ocrChecks(out, verdict, p, input, summary), nil
}

func gitContextSummary(raw json.RawMessage) string {
	var action struct {
		Base        string `json:"baseSha"`
		Head        string `json:"srcCommitSha"`
		RepoID      string `json:"repoId"`
		Destination string `json:"dstRef"`
	}
	_ = json.Unmarshal(raw, &action)
	commit := func(value string) string {
		if frozenCommit.MatchString(value) {
			return value
		}
		return "unavailable"
	}
	// The hook already hashed the URL. Only echo a canonical SHA-256 digest.
	if !repoDigest.MatchString(action.RepoID) {
		action.RepoID = "unavailable"
	}
	return fmt.Sprintf("baseSha=%s; srcCommitSha=%s; pushUrlSha256=%s; dstRefSha256=%x; actionSha256=%x",
		commit(action.Base), commit(action.Head), action.RepoID,
		sha256.Sum256([]byte(action.Destination)), sha256.Sum256(raw))
}

func ocrChecks(out Output, verdict string, p *pack.Pack, input Input, summary string) Output {
	mapping := p.Manifest.Evaluator.Mapping
	now := time.Now().UTC().Format(time.RFC3339Nano)
	out.Checks = []domainrun.CheckSnapshot{{CheckID: mapping.CheckID, Verdict: verdict, Summary: summary,
		Evidence: []domainrun.Observation{
			{RequirementID: mapping.ContextRequirementID, ObservedAt: now, QuerySummary: "Frozen Git push identity; URL and destination ref are SHA-256 identifiers",
				ResultSummary: gitContextSummary(input.ActionContext)},
			{RequirementID: mapping.FindingsRequirementID, ObservedAt: now, QuerySummary: "Independent OCR coverage and findings",
				ResultSummary: summary},
		}}}
	return out
}

// FrozenOCRBackground reads only Run-bound YAML, never a working-tree rule file.
func FrozenOCRBackground(frozen FrozenSpec) (string, error) {
	doc, err := pack.DecodeFrozenSpec(frozen.YAML, frozen.Digest)
	if err != nil {
		return "", err
	}
	var text strings.Builder
	fmt.Fprintf(&text, "# Frozen GuardrailSpec: %s\n\n%s\n\n%s\n", doc.Metadata.Name, doc.Spec.Description, doc.Spec.Instructions)
	for _, check := range doc.Spec.Checks {
		fmt.Fprintf(&text, "\n## %s (%s)\n%s\n\n%s\n", check.DisplayName, check.ID, check.Description, check.Instructions)
		if check.Criteria != nil {
			fmt.Fprintf(&text, "\nPASS: %s\nBLOCKED: %s\nUNKNOWN: %s\n", check.Criteria.Pass, check.Criteria.Block, check.Criteria.Unknown)
		}
		for _, requirement := range check.EvidenceRequirements {
			fmt.Fprintf(&text, "\nEvidence %s: %s\n", requirement.ID, requirement.Description)
		}
	}
	return text.String(), nil
}
