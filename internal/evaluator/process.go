package evaluator

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/alibaba/open-guardrail/internal/pack"
)

const maxOutput = 4 << 20

var errOutputLimit = errors.New("evaluator output exceeds 4 MiB")

type limitBuffer struct {
	buffer   bytes.Buffer
	exceeded bool
}

func (b *limitBuffer) Bytes() []byte { return b.buffer.Bytes() }

func (b *limitBuffer) Write(data []byte) (int, error) {
	if b.buffer.Len()+len(data) > maxOutput {
		b.exceeded = true
		return 0, errOutputLimit
	}
	return b.buffer.Write(data)
}

// Retain only a bounded prefix for fixed diagnostic classification, never for display.
type diagnosticCounter struct {
	bytes    int
	exceeded bool
	prefix   []byte
}

func (d *diagnosticCounter) Write(data []byte) (int, error) {
	if len(d.prefix) < 4096 {
		n := min(len(data), 4096-len(d.prefix))
		d.prefix = append(d.prefix, data[:n]...)
	}
	if len(data) > maxOutput-d.bytes {
		d.bytes, d.exceeded = maxOutput, true
		return 0, errOutputLimit
	}
	d.bytes += len(data)
	return len(data), nil
}

type processFailure struct {
	kind            string
	exitCode        int
	stderrBytes     int
	stderrTruncated bool
	stdoutTruncated bool
	diagnostic      string
}

func (e *processFailure) Error() string {
	return fmt.Sprintf("Independent evaluator failed: kind=%s; exitCode=%d; stderrBytes=%d; stderrTruncated=%t; stdoutTruncated=%t.",
		e.kind, e.exitCode, e.stderrBytes, e.stderrTruncated, e.stdoutTruncated)
}

func classifyProcessFailure(ctx context.Context, err error, output *limitBuffer, diagnostic *diagnosticCounter) *processFailure {
	failure := &processFailure{kind: "process_failed", exitCode: -1, stderrBytes: diagnostic.bytes,
		stderrTruncated: diagnostic.exceeded, stdoutTruncated: output.exceeded}
	failure.diagnostic = diagnosticHint(diagnostic.prefix)
	var exit *exec.ExitError
	var executable *exec.Error
	var path *os.PathError
	if errors.As(err, &exit) {
		failure.kind, failure.exitCode = "process_exit", exit.ExitCode()
	} else if errors.As(err, &executable) || errors.As(err, &path) {
		failure.kind = "start_failed"
	} else if errors.Is(err, exec.ErrWaitDelay) {
		failure.kind = "io_timeout"
	}
	switch {
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		failure.kind = "timeout"
	case errors.Is(ctx.Err(), context.Canceled):
		failure.kind = "cancelled"
	case output.exceeded || diagnostic.exceeded:
		failure.kind = "output_limit"
	}
	return failure
}

func runProcess(ctx context.Context, dir, binary string, args []string, input []byte) ([]byte, error) {
	command := exec.CommandContext(ctx, binary, args...)
	command.Dir = dir
	command.Stdin = bytes.NewReader(input)
	for _, entry := range os.Environ() {
		name, _, _ := strings.Cut(entry, "=")
		if strings.HasPrefix(name, "GUARDRAIL_") || strings.HasPrefix(name, "OPEN_GUARDRAIL_") {
			continue
		}
		command.Env = append(command.Env, entry)
	}
	var output limitBuffer
	var diagnostic diagnosticCounter
	command.Stdout, command.Stderr = &output, &diagnostic
	command.WaitDelay = time.Second
	configureProcess(command)
	if err := command.Run(); err != nil {
		return output.Bytes(), classifyProcessFailure(ctx, err, &output, &diagnostic)
	}
	return output.Bytes(), nil
}

// Run receives no SubmissionCredential. Only its caller can submit observations.
func Run(ctx context.Context, repo string, p *pack.Pack, input Input, ocrBin string) (Output, error) {
	ctx, cancel := context.WithTimeout(ctx, time.Duration(p.Manifest.Evaluator.TimeoutSeconds)*time.Second)
	defer cancel()
	started := time.Now()
	var out Output
	var err error
	switch p.Manifest.Evaluator.Type {
	case "ocr":
		out, err = runOCR(ctx, repo, p, input, ocrBin)
	case "external-command":
		data, encodeErr := json.Marshal(input)
		if encodeErr != nil {
			return out, encodeErr
		}
		var raw []byte
		raw, err = runProcess(ctx, repo, filepath.Join(p.Root, filepath.FromSlash(p.Manifest.Evaluator.Config.Command)),
			p.Manifest.Evaluator.Config.Args, data)
		if err == nil && json.Unmarshal(raw, &out) != nil {
			err = errors.New("external evaluator did not return valid JSON")
		}
	case "manual":
		err = errors.New("manual packs require a recorded human override")
	default:
		err = errors.New("this evaluator is not available in the local Phase 1 integration")
	}
	// OCR guidance is meaningful only for OCR, even when a different evaluator
	// happens to print provider-like words. Preserve the safe audit metadata.
	if p.Manifest.Evaluator.Type != "ocr" {
		var failure *processFailure
		if errors.As(err, &failure) {
			failure.diagnostic = "Evaluator process failed; check the configured evaluator command and its local configuration."
		}
	}
	out.DurationMS = time.Since(started).Milliseconds()
	var failure *processFailure
	if errors.As(err, &failure) {
		out.Coverage = Coverage{Status: "partial", FailedUnits: 1, Reason: failure.Error()}
	}
	return out, err
}

// LocalDiagnostic exposes only fixed messages. Provider text, paths and credentials
// never enter this channel or the authoritative error/evidence summary.
func LocalDiagnostic(err error) string {
	var failure *processFailure
	if !errors.As(err, &failure) {
		return ""
	}
	if failure.diagnostic != "" {
		return failure.diagnostic
	}
	return "Evaluator failed; for OCR run ocr llm test to inspect provider configuration and connectivity locally."
}

func diagnosticHint(data []byte) string {
	text := strings.ToLower(string(data))
	switch {
	case strings.Contains(text, "api key"), strings.Contains(text, "api_key"), strings.Contains(text, "not configured"), strings.Contains(text, "config.json"):
		return "Evaluator provider configuration is missing or invalid; run ocr config provider, ocr config model, then ocr llm test."
	case strings.Contains(text, "unauthorized"), strings.Contains(text, "authentication"), strings.Contains(text, "401"):
		return "Evaluator authentication failed; check the selected provider credentials locally with ocr llm test."
	case strings.Contains(text, "rate limit"), strings.Contains(text, "429"):
		return "Evaluator provider rate limit reached; check quota and retry later."
	default:
		return ""
	}
}

// CheckOCRModel uses OCR's own provider selection and authentication logic.
// The caller must opt in: llm test sends a small real model request.
func CheckOCRModel(ctx context.Context, repo, binary string) error {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	_, err := runProcess(ctx, repo, binary, []string{"llm", "test"}, nil)
	return err
}
