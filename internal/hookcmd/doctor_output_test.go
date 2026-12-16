package hookcmd

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestOCRConfigurationDiscoveryDoesNotAssertReadiness(t *testing.T) {
	for _, entry := range os.Environ() {
		key, _, _ := strings.Cut(entry, "=")
		if strings.HasPrefix(key, "OCR_LLM_") || strings.HasPrefix(key, "ANTHROPIC_") {
			t.Setenv(key, "")
		}
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	if state := ocrConfigurationState(); state != "not_configured" {
		t.Fatal(state)
	}
	t.Setenv("OCR_LLM_API_KEY", "test-only-invalid-key")
	if state := ocrConfigurationState(); state != "configuration_unverified" {
		t.Fatal(state)
	}
	t.Setenv("OCR_LLM_API_KEY", "")
	dir := filepath.Join(home, ".opencodereview")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ data, want string }{{"{", "invalid_configuration"}, {`{"provider":"test"}`, "configuration_unverified"}} {
		if err := os.WriteFile(filepath.Join(dir, "config.json"), []byte(tc.data), 0600); err != nil {
			t.Fatal(err)
		}
		if state := ocrConfigurationState(); state != tc.want {
			t.Fatalf("want %s got %s", tc.want, state)
		}
	}
}

func TestDoctorHumanOutputSeparatesConfigurationAndHost(t *testing.T) {
	var out bytes.Buffer
	err := renderDoctor(&out, map[string]any{
		"service": "ready", "checker": "checker_ok", "checkerReason": "Unapproved push denied",
		"dependencies": []map[string]any{{"pack": "ocr", "state": "not_configured", "version": "1.14.8", "reason": "Configure OCR"}},
		"clients":      []map[string]any{{"client": "codex", "configuration": "configured", "host": "pending_host_verification", "nextStep": "Trust /hooks"}},
		"boundary":     hookBoundary,
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range []string{"[PASS] service: ready", "[WARN] evaluator ocr: not_configured", "[PASS] codex configuration: configured", "[WARN] codex host: pending_host_verification", "Trust /hooks", hookBoundary} {
		if !strings.Contains(out.String(), line) {
			t.Fatalf("missing %s: %s", line, out.String())
		}
	}
}
