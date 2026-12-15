package evaluator

import (
	"encoding/json"
	"errors"
	"testing"
	"time"

	domainrun "github.com/alibaba/open-guardrail/internal/domain/run"
	"github.com/alibaba/open-guardrail/internal/domain/spec"
)

const verdictSpec = `apiVersion: guardrail.open/v1alpha1
kind: GuardrailSpec
metadata:
  name: verdict-specific-evidence
spec:
  description: Exercise verdict-specific evidence and diagnostic fallback.
  instructions: Collect observations for the selected verdict only.
  checks:
    - id: review
      displayName: Review
      description: Review a change.
      instructions: Return the appropriate evidence.
      criteria:
        pass: The change passed review.
        block: A blocking defect exists.
        unknown: The review could not finish.
      evidenceRequirements:
        - id: result
          description: Successful review result.
          appliesToVerdicts: [PASS, BLOCKED]
        - id: diagnostic
          description: Exact reason the review could not finish.
          appliesToVerdicts: [UNKNOWN]
`

func TestSnapshotUsesFinalVerdictEvidenceAndDenyFallback(t *testing.T) {
	canonical, _, err := spec.Validate(verdictSpec)
	if err != nil {
		t.Fatal(err)
	}
	var doc spec.Document
	if err := json.Unmarshal([]byte(canonical), &doc); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 8, 8, 0, 0, 0, time.UTC)
	pass := Output{SchemaVersion: OutputVersion, Coverage: Coverage{Status: "complete"},
		Checks: []domainrun.CheckSnapshot{{CheckID: "review", Verdict: "PASS", Summary: "Review passed.",
			Evidence: []domainrun.Observation{{RequirementID: "result", ObservedAt: now.Format(time.RFC3339Nano),
				QuerySummary: "Independent review", ResultSummary: "No blocking findings."}}}}}
	value, err := Snapshot(doc, canonical, pass, nil, 0, now)
	if err != nil || value.Verdict != "PASS" {
		t.Fatalf("valid PASS was rejected: %+v %v", value, err)
	}
	for _, scenario := range []string{"partial-exit-zero", "crash", "missing-check", "missing-evidence", "bad-timestamp"} {
		t.Run(scenario, func(t *testing.T) {
			raw, _ := json.Marshal(pass)
			var output Output
			_ = json.Unmarshal(raw, &output)
			var failure error
			switch scenario {
			case "partial-exit-zero":
				output.Coverage.Status, output.Coverage.FailedUnits = "partial", 1
			case "crash":
				failure = errors.New("process failed")
			case "missing-check":
				output.Checks = nil
			case "missing-evidence":
				output.Checks[0].Evidence = nil
			case "bad-timestamp":
				output.Checks[0].Evidence[0].ObservedAt = "yesterday"
			}
			value, err := Snapshot(doc, canonical, output, failure, 0, now)
			if err != nil || value.Verdict != "UNKNOWN" || !value.FinishRun {
				t.Fatalf("did not produce terminal UNKNOWN: %+v %v", value, err)
			}
			evidence := value.Checks[0].Evidence
			if len(evidence) != 1 || evidence[0].RequirementID != "diagnostic" {
				t.Fatalf("UNKNOWN retained inapplicable PASS evidence: %+v", evidence)
			}
			evaluated, err := domainrun.EvaluateSnapshot(canonical, value)
			if err != nil || evaluated.Decision != "DENY" {
				t.Fatalf("fallback violates the actual server contract: %+v %v", evaluated, err)
			}
		})
	}
}

func ocrFixture(state string, blocked bool) []byte {
	selected := []map[string]any{{"item_id": "a", "path": "main.go"}}
	complete, failed := selected, []map[string]any{}
	if state != "complete" {
		complete, failed = []map[string]any{}, []map[string]any{{"item_id": "a", "path": "main.go", "classification": "budget"}}
	}
	comments := []map[string]any{}
	if blocked {
		comments = append(comments, map[string]any{"path": "main.go", "start_line": 10, "severity": "high", "content": "A verified defect."})
	}
	value := map[string]any{"status": state, "comments": comments,
		"manifest": map[string]any{"schema_version": "ocr.run-manifest/v1", "operation": "review", "terminal_state": state,
			"input":    map[string]any{"mode": "range", "resolved_base": "base", "resolved_head": "head"},
			"coverage": map[string]any{"selected": selected, "completed": complete, "reused": []any{}, "failed": failed, "waived": []any{}}}}
	raw, _ := json.Marshal(value)
	return raw
}

func TestOCRManifestCoverageAndIdentity(t *testing.T) {
	for _, test := range []struct {
		state   string
		blocked bool
		want    string
	}{
		{"complete", false, "PASS"}, {"complete", true, "BLOCKED"},
		{"partial", false, "UNKNOWN"}, {"partial", true, "BLOCKED"},
	} {
		out, verdict, err := ParseOCR(ocrFixture(test.state, test.blocked), "base", "head", []string{"critical", "high"})
		if err != nil || verdict != test.want {
			t.Fatalf("state=%s blocked=%v result=%s output=%+v err=%v", test.state, test.blocked, verdict, out, err)
		}
	}
	if _, _, err := ParseOCR(ocrFixture("complete", false), "base", "different-head", nil); err == nil {
		t.Fatal("OCR result for a different commit was accepted")
	}
	if _, _, err := ParseOCR([]byte(`{"status":"success","comments":[]}`), "base", "head", nil); err == nil {
		t.Fatal("legacy success without a coverage manifest was accepted")
	}
	var value map[string]any
	_ = json.Unmarshal(ocrFixture("complete", false), &value)
	value["manifest"].(map[string]any)["schema_version"] = "ocr.run-manifest/v2"
	raw, _ := json.Marshal(value)
	if _, _, err := ParseOCR(raw, "base", "head", nil); err == nil {
		t.Fatal("unknown manifest version was accepted")
	}
}
