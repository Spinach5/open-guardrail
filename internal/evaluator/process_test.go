package evaluator

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/alibaba/open-guardrail/internal/domain/spec"
	"github.com/alibaba/open-guardrail/internal/pack"
)

func TestProcessFailureMetadataNeverRetainsProviderStderr(t *testing.T) {
	_, err := runProcess(t.Context(), t.TempDir(), os.Args[0], []string{"-test.run=^TestEvaluatorProcessFixture$", "--", "failure"}, nil)
	var failure *processFailure
	if !errors.As(err, &failure) || failure.kind != "process_exit" || failure.exitCode != 17 || failure.stderrBytes == 0 {
		t.Fatalf("process failure lost its safe diagnostics: %v", err)
	}
	if strings.Contains(err.Error(), "NOT_A_REAL_PROVIDER_KEY") {
		t.Fatal("provider stderr escaped into process error")
	}
	canonical, _, err := spec.Validate(verdictSpec)
	if err != nil {
		t.Fatal(err)
	}
	var doc spec.Document
	if err := json.Unmarshal([]byte(canonical), &doc); err != nil {
		t.Fatal(err)
	}
	value, err := Snapshot(doc, canonical, Output{}, failure, 0, time.Now())
	if err != nil || value.Verdict != "UNKNOWN" || !strings.Contains(value.Checks[0].Evidence[0].ResultSummary, "exitCode=17") {
		t.Fatalf("safe process diagnostics were not retained in UNKNOWN evidence: %+v %v", value, err)
	}
}

func TestProcessFailureClassifiesStartTimeoutAndOutputLimit(t *testing.T) {
	_, err := runProcess(t.Context(), t.TempDir(), filepath.Join(t.TempDir(), "missing-evaluator"), nil, nil)
	var failure *processFailure
	if !errors.As(err, &failure) || failure.kind != "start_failed" {
		t.Fatalf("missing executable was not classified: %v", err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer cancel()
	_, err = runProcess(ctx, t.TempDir(), os.Args[0], []string{"-test.run=^TestEvaluatorProcessFixture$", "--", "wait"}, nil)
	if !errors.As(err, &failure) || failure.kind != "timeout" {
		t.Fatalf("deadline was not classified: %v", err)
	}
	_, err = runProcess(t.Context(), t.TempDir(), os.Args[0], []string{"-test.run=^TestEvaluatorProcessFixture$", "--", "output-limit"}, nil)
	if !errors.As(err, &failure) || failure.kind != "output_limit" || !failure.stdoutTruncated {
		t.Fatalf("bounded output failure was not classified: %v", err)
	}
}

func TestEvaluatorProcessFixture(t *testing.T) {
	mode := ""
	for i, arg := range os.Args {
		if arg == "--" && i+1 < len(os.Args) {
			mode = os.Args[i+1]
		}
	}
	if mode == "" {
		return
	}
	switch mode {
	case "failure":
		_, _ = fmt.Fprintln(os.Stderr, "Provider diagnostic: NOT_A_REAL_PROVIDER_KEY")
		os.Exit(17)
	case "wait":
		time.Sleep(30 * time.Second)
	case "output-limit":
		_, _ = os.Stdout.Write(bytes.Repeat([]byte("x"), maxOutput+1))
	}
	os.Exit(0)
}

func TestLocalDiagnosticsUseFixedMessagesWithoutProviderText(t *testing.T) {
	for _, raw := range []string{"api_key=sk-NOT_A_REAL_KEY token=secret", "Unauthorized Bearer secret", "rate limit 429 secret", "opaque private message secret"} {
		counter := diagnosticCounter{}
		for _, part := range []string{raw[:5], raw[5:]} {
			_, _ = counter.Write([]byte(part))
		}
		failure := classifyProcessFailure(context.Background(), errors.New("failed"), &limitBuffer{}, &counter)
		hint := LocalDiagnostic(failure)
		if hint == "" || strings.Contains(hint, "secret") || strings.Contains(hint, "sk-") || strings.Contains(failure.Error(), hint) {
			t.Fatalf("unsafe or missing local hint: %s", hint)
		}
	}
	counter := diagnosticCounter{}
	_, _ = counter.Write(bytes.Repeat([]byte("x"), maxOutput+1))
	if len(counter.prefix) > 4096 || !counter.exceeded {
		t.Fatal("unbounded stderr retention")
	}
}

func TestExternalEvaluatorFailureDoesNotRecommendOCR(t *testing.T) {
	p := &pack.Pack{Root: filepath.Dir(os.Args[0])}
	p.Manifest.Evaluator = pack.Evaluator{Type: "external-command", TimeoutSeconds: 5}
	p.Manifest.Evaluator.Config.Command = filepath.Base(os.Args[0])
	p.Manifest.Evaluator.Config.Args = []string{"-test.run=^TestEvaluatorProcessFixture$", "--", "failure"}
	out, err := Run(t.Context(), t.TempDir(), p, Input{}, "")
	hint := LocalDiagnostic(err)
	if err == nil || !strings.Contains(hint, "configured evaluator command") || strings.Contains(hint, "ocr") || strings.Contains(hint, "NOT_A_REAL") || out.Coverage.Status != "partial" {
		t.Fatalf("external evaluator guidance: %q %+v %v", hint, out.Coverage, err)
	}
}
