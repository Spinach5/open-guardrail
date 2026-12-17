package hookcmd

import (
	"errors"
	"github.com/alibaba/open-guardrail/internal/localdaemon"
	"github.com/alibaba/open-guardrail/internal/pack"
	"os"
	"testing"
)

func TestFailedTemplateRollback(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	home, err := localdaemon.Home()
	if err != nil {
		t.Fatal(err)
	}
	store := &pack.Store{Home: home, Scope: "project", Repo: t.TempDir()}
	path := registryPath(home, store.Repo)
	failure := errors.New("provision failed")
	for _, exists := range []bool{false, true} {
		if exists {
			reg := commandRegistry{Version: 1, Rules: []commandRule{{Agent: "all", Name: "other", Prefix: []string{"other"}, Enabled: true}}}
			if err := localdaemon.WriteJSON(path, reg); err != nil {
				t.Fatal(err)
			}
		}
		if err := RegisterTemplate(store, "test", "artifact promote", func() error { return failure }); !errors.Is(err, failure) {
			t.Fatal(err)
		}
		if !exists {
			if _, err := os.Stat(path); !os.IsNotExist(err) {
				t.Fatal("index was left behind")
			}
			continue
		}
		reg, err := readRegistry(path)
		if err != nil || reg.PackIndex || len(reg.Rules) != 1 || reg.Rules[0].Name != "other" {
			t.Fatal("did not restore original registry", err)
		}
	}
}
