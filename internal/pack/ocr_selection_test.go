package pack

import (
	"os"
	"path/filepath"
	"testing"
)

func TestOCRSelectionRejectsMalformedConfiguration(t *testing.T) {
	repo := t.TempDir()
	dir := filepath.Join(repo, ".opencodereview")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	for _, raw := range []string{`null`, `[]`, `{"include":"not-an-array"}`, `{"exclude":[1]}`, `{`} {
		if err := os.WriteFile(filepath.Join(dir, "rule.json"), []byte(raw), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := ReadOCRSelection(repo); err == nil {
			t.Fatalf("invalid selection accepted: %s", raw)
		}
	}
}
