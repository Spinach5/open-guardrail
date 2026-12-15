package ctlcmd

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestPluginDistinguishesExplicitAndDiscoveredServer(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("HOME", t.TempDir())
	t.Setenv("OPEN_GUARDRAIL_URL", "")
	t.Setenv("GUARDRAIL_SERVER_EXPLICIT", "stale-parent-value")
	name := filepath.Join(dir, "guardrailctl-explicit-context-test")
	if err := os.WriteFile(name, []byte("#!/bin/sh\nprintf '%s' \"$GUARDRAIL_SERVER_EXPLICIT\"\n"), 0700); err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name string
		args []string
		env  string
		want string
	}{
		{"automatic default", []string{"explicit-context-test"}, "", "false"},
		{"flag override", []string{"--server", "http://127.0.0.1:8888", "explicit-context-test"}, "", "true"},
		{"environment override", []string{"explicit-context-test"}, "http://127.0.0.1:8889", "true"},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Setenv("OPEN_GUARDRAIL_URL", test.env)
			var output bytes.Buffer
			handled, code := runPublicPlugin(test.args, &output)
			if !handled || code != 0 || output.String() != test.want {
				t.Fatalf("handled=%v code=%d explicit=%q want=%q", handled, code, output.String(), test.want)
			}
		})
	}
}
