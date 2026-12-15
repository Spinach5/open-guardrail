//go:build linux || darwin

package evaluator

import (
	"bytes"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/alibaba/open-guardrail/internal/domain/spec"
	"github.com/alibaba/open-guardrail/internal/pack"
	builtin "github.com/alibaba/open-guardrail/packs"
)

func ocrTestPack(t *testing.T) *pack.Pack {
	t.Helper()
	sub, err := fs.Sub(builtin.Files, "ocr-push-gate")
	if err != nil {
		t.Fatal(err)
	}
	p, err := pack.LoadFS(sub)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestEmptyPreviewRequiresRangeBoundReviewManifest(t *testing.T) {
	p := ocrTestPack(t)
	canonical, _, err := spec.Validate(p.SpecYAML)
	if err != nil {
		t.Fatal(err)
	}
	quote := func(value string) string { return "'" + strings.ReplaceAll(value, "'", "'\"'\"'") + "'" }
	binary := filepath.Join(t.TempDir(), "ocr")
	script := "#!/bin/sh\nexec " + quote(os.Args[0]) + " -test.run='^TestOCRPreviewFixture$' -- \"$@\"\n"
	if err := os.WriteFile(binary, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(map[string]string{"baseSha": strings.Repeat("a", 40), "srcCommitSha": strings.Repeat("b", 40)})
	for _, mode := range []string{"skipped", "missing-manifest", "wrong-head", "partial"} {
		t.Run(mode, func(t *testing.T) {
			t.Setenv("SCENARIO_OCR_PREVIEW_FIXTURE_MODE", mode)
			repo := t.TempDir()
			if err := os.Mkdir(filepath.Join(repo, ".opencodereview"), 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(repo, ".opencodereview", "rule.json"), []byte(`{"include":["docs/**"],"exclude":["generated/**"],"rules":[{"path":"**/*","rule":"UNFROZEN_EXTERNAL_RULE"}]}`), 0600); err != nil {
				t.Fatal(err)
			}
			selection, err := pack.ReadOCRSelection(repo)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(repo, ".opencodereview", "rule.json"), []byte(`{"exclude":["MUTABLE_CONFIG_SHOULD_NOT_APPEAR"]}`), 0600); err != nil {
				t.Fatal(err)
			}
			out, runErr := Run(t.Context(), repo, p, Input{SchemaVersion: InputVersion, ActionContext: raw, OCRSelection: &selection, FrozenSpec: FrozenSpec{YAML: p.SpecYAML, Digest: p.SpecDigest}}, binary)
			value, err := Snapshot(p.Spec, canonical, out, runErr, 0, time.Now())
			want := "UNKNOWN"
			if mode == "skipped" {
				want = "PASS"
				if runErr != nil || out.EvaluatorVersion != "ocr.run-manifest/v1" || !strings.Contains(out.Coverage.Reason, "previewCompleted=true") {
					t.Fatalf("skipped review lacked verified identity: %+v %v", out.Coverage, runErr)
				}
			}
			if err != nil || value.Verdict != want {
				t.Fatalf("empty preview accepted an unverified result: want=%s got=%s err=%v", want, value.Verdict, err)
			}
			encoded, _ := json.Marshal(out)
			if bytes.Contains(encoded, []byte("previewSkipped=true")) {
				t.Fatal("executed preview was reported as skipped")
			}
		})
	}
}

func TestGitContextEvidenceIsBoundedAndDoesNotCopyRawFields(t *testing.T) {
	p := ocrTestPack(t)
	canonical, _, err := spec.Validate(p.SpecYAML)
	if err != nil {
		t.Fatal(err)
	}
	context := map[string]any{"baseSha": strings.Repeat("a", 40), "srcCommitSha": strings.Repeat("b", 40),
		"repoId":  strings.Repeat("c", 64),
		"pushUrl": "https://user:NOT_A_REAL_SECRET@example.invalid/repo?token=NOT_A_REAL_SECRET",
		"dstRef":  "refs/heads/ogrt_0123456789012345", "padding": strings.Repeat("😀", 10000),
		"credentials": map[string]string{"token": "ogrt_0123456789012345"}}
	raw, _ := json.Marshal(context)
	out := ocrChecks(Output{SchemaVersion: OutputVersion, Coverage: Coverage{Status: "complete"}}, "PASS", p,
		Input{ActionContext: raw}, "Independent review completed.")
	summary := out.Checks[0].Evidence[0].ResultSummary
	if !strings.Contains(summary, "pushUrlSha256="+strings.Repeat("c", 64)+";") {
		t.Fatal("Git context evidence must use the exact push URL digest")
	}
	if len(summary) > 1024 || strings.Contains(summary, "NOT_A_REAL_SECRET") || strings.Contains(summary, "ogrt_") || strings.Contains(summary, "padding") {
		t.Fatal("Git context summary copied raw or unbounded data")
	}
	value, err := Snapshot(p.Spec, canonical, out, nil, 0, time.Now())
	if err != nil || value.Verdict != "PASS" {
		t.Fatalf("valid review fell back because of context evidence: %s %v", value.Verdict, err)
	}
	context["padding"] = "different context"
	different, _ := json.Marshal(context)
	if gitContextSummary(raw) == gitContextSummary(different) {
		t.Fatal("context digest did not bind omitted fields")
	}
	context["repoId"] = strings.Repeat("x", 64)
	invalid, _ := json.Marshal(context)
	if !strings.Contains(gitContextSummary(invalid), "pushUrlSha256=unavailable;") {
		t.Fatal("Git context evidence exposed an unvalidated repoId")
	}
}

// This subprocess fixture never calls OCR, a provider, or a network endpoint.
func TestOCRPreviewFixture(t *testing.T) {
	mode := os.Getenv("SCENARIO_OCR_PREVIEW_FIXTURE_MODE")
	if mode == "" {
		return
	}
	get := func(flag string) string {
		for i, arg := range os.Args {
			if arg == flag && i+1 < len(os.Args) {
				return os.Args[i+1]
			}
		}
		return ""
	}
	background, err := os.ReadFile(get("--background-file"))
	info, statErr := os.Stat(get("--background-file"))
	if err != nil || statErr != nil || info.Mode().Perm() != 0600 || !strings.Contains(string(background), "Missing coverage and evaluator failures deny the push.") {
		os.Exit(1)
	}
	ruleData, err := os.ReadFile(get("--rule"))
	if err != nil || !bytes.Contains(ruleData, []byte("merge_system_rule")) || !bytes.Contains(ruleData, []byte("generated/**")) || !bytes.Contains(ruleData, []byte("docs/**")) || bytes.Contains(ruleData, []byte("UNFROZEN_EXTERNAL_RULE")) || bytes.Contains(ruleData, []byte("MUTABLE_CONFIG_SHOULD_NOT_APPEAR")) {
		os.Exit(1)
	}
	for _, arg := range os.Args {
		if arg == "--preview" {
			_ = json.NewEncoder(os.Stdout).Encode(map[string]any{"total_files": 1, "reviewable_count": 0, "excluded_count": 1,
				"files": []map[string]any{{"will_review": false, "exclude_reason": "documentation"}}})
			os.Exit(0)
		}
	}
	head := get("--to")
	if mode == "wrong-head" {
		head = strings.Repeat("c", 40)
	}
	state, selected, failed := "skipped", []any{}, []any{}
	if mode == "partial" {
		state = "partial"
		selected = []any{map[string]string{"item_id": "file", "path": "main.go"}}
		failed = selected
	}
	report := map[string]any{"status": state, "comments": []any{},
		"manifest": map[string]any{"schema_version": "ocr.run-manifest/v1", "operation": "review", "terminal_state": state,
			"input":    map[string]string{"mode": "range", "resolved_base": get("--from"), "resolved_head": head},
			"coverage": map[string]any{"selected": selected, "completed": []any{}, "reused": []any{}, "failed": failed, "waived": []any{}}}}
	if mode == "missing-manifest" {
		delete(report, "manifest")
	}
	data, _ := json.Marshal(report)
	if err := os.WriteFile(get("--output"), data, 0600); err != nil {
		os.Exit(1)
	}
	os.Exit(0)
}
