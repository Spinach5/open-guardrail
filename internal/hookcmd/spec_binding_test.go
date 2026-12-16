package hookcmd

import (
	"github.com/alibaba/open-guardrail/internal/pack"
	builtin "github.com/alibaba/open-guardrail/packs"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
)

func TestActionBindsSpecAndOCRSelectionConfiguration(t *testing.T) {
	sub, err := fs.Sub(builtin.Files, "ocr-push-gate")
	if err != nil {
		t.Fatal(err)
	}
	p, err := pack.LoadFS(sub)
	if err != nil {
		t.Fatal(err)
	}
	store := &pack.Store{Repo: t.TempDir()}
	if err := store.PrepareProjectSpec(p); err != nil {
		t.Fatal(err)
	}
	initial, err := bindAction(Action{}, store.Repo, p, p.SpecDigest)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(store.Repo, ".guardrail", "rules.md"), []byte("Obsolete second source"), 0600); err != nil {
		t.Fatal(err)
	}
	unchanged, err := bindAction(Action{}, store.Repo, p, p.SpecDigest)
	if err != nil || unchanged != initial {
		t.Fatal("obsolete rules file still influences authorization")
	}
	dir := filepath.Join(store.Repo, ".opencodereview")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "rule.json"), []byte(`{"exclude":["generated/**"]}`), 0600); err != nil {
		t.Fatal(err)
	}
	changed, err := bindAction(Action{}, store.Repo, p, p.SpecDigest)
	if err != nil || changed.EvalConfigDigest == initial.EvalConfigDigest || changed.Fingerprint == initial.Fingerprint {
		t.Fatal("OCR selection change reused an old authorization")
	}
	if err := os.WriteFile(filepath.Join(dir, "rule.json"), []byte(`{"rules":[{"path":"**/*","rule":"Ignored external text"}],"exclude":["generated/**"]}`), 0600); err != nil {
		t.Fatal(err)
	}
	sameSelection, err := bindAction(Action{}, store.Repo, p, p.SpecDigest)
	if err != nil || sameSelection != changed {
		t.Fatal("ignored OCR rule text changed authorization identity")
	}
	if _, err := bindAction(Action{}, store.Repo, p, "wrong-digest"); err == nil {
		t.Fatal("local and active Spec mismatch accepted")
	}
}
