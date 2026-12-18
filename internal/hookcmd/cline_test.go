package hookcmd

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	domainrun "github.com/alibaba/open-guardrail/internal/domain/run"
)

func clineEvent(input string) string {
	return fmt.Sprintf(`{"hookName":"tool_call","tool_call":{"name":"run_commands","input":%s},"preToolUse":{"toolName":"run_commands"}}`, input)
}

func TestClineCommands(t *testing.T) {
	for _, tc := range []struct {
		input string
		want  []string
	}{
		{`"git status"`, []string{"git status"}},
		{`{"command":"git status"}`, []string{"git status"}},
		{`{"cmd":"git diff"}`, []string{"git diff"}},
		{`{"commands":"git status"}`, []string{"git status"}},
		{`{"commands":{"command":"git","args":["diff"]}}`, []string{"'git' 'diff'"}},
		{`["echo one","echo two"]`, []string{"echo one", "echo two"}},
		{`{"commands":["git status",{"command":"echo","args":["one two","don't"]}]}`,
			[]string{"git status", `'echo' 'one two' 'don'"'"'t'`}},
	} {
		got, err := clineCommands(strings.NewReader(clineEvent(tc.input)))
		if err != nil || !slices.Equal(got, tc.want) {
			t.Fatalf("input %s: got %v, %v", tc.input, got, err)
		}
	}
}

func TestClineSDKFileHookPayload(t *testing.T) {
	// Captured with @cline/core 0.2.3 beforeTool, omitting session metadata.
	// The compatibility view carries the same commands as a JSON string.
	const payload = `{
		"hookName":"tool_call",
		"tool_call":{"id":"test","name":"run_commands","input":{"commands":["git status",{"command":"printf","args":["one two"]}]}},
		"preToolUse":{"toolName":"run_commands","parameters":{"commands":"[\"git status\",{\"command\":\"printf\",\"args\":[\"one two\"]}]"}}
	}`
	got, err := clineCommands(strings.NewReader(payload))
	want := []string{"git status", "'printf' 'one two'"}
	if err != nil || !slices.Equal(got, want) {
		t.Fatalf("got %v, %v", got, err)
	}
}

func TestClineCheckDoesNotContactServerForOrdinaryTools(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer server.Close()
	for _, event := range []string{
		clineEvent(`{"commands":["git status","go test ./..."]}`),
		`{"hookName":"tool_call","tool_call":{"name":"read_files","input":{}}}`,
		`{"hookName":"tool_call","tool_call":{"name":"read_files"}}`,
		`{"hookName":"tool_call","tool_call":{"name":"read_files","input":null}}`,
	} {
		var out, diagnostic bytes.Buffer
		args := []string{"check", "--client", "cline", "--server", server.URL}
		code := Main(args, strings.NewReader(event), &out, &diagnostic)
		if code != 0 || out.Len() != 0 {
			t.Errorf("%s: code %d, stdout %q, stderr %q", event, code, out.String(), diagnostic.String())
		}
	}
	if requests.Load() != 0 {
		t.Fatal("unmatched hook called the server")
	}
}

func TestClineRejectsMalformedOrAmbiguousInput(t *testing.T) {
	if _, err := clineCommands(nil); err == nil {
		t.Fatal("accepted missing input")
	}
	for _, event := range []string{
		"{", "null", "{}", clineEvent("null"),
		`{"hookName":"tool_call","tool_call":{"name":"run_commands"}}`,
		clineEvent(`{"commands":[]}`),
		clineEvent(`{"commands":["ls"," "]}`),
		clineEvent(`{"command":"a","cmd":"b"}`),
		clineEvent(`{"commands":["ls"],"command":"other"}`),
		clineEvent(`{"commands":[{"command":"a","args":[2]}]}`),
		clineEvent(`{"command":"a","command":"b"}`),
		clineEvent(`{"cmd":"a\u0000b"}`),
		clineEvent(`{"command":"ls","args":null}`),
		clineEvent(`{"commands":[false]}`),
		clineEvent(`{"commands":{}}`),
		clineEvent(`{"command":"a","cmd":"b","args":[]}`),
		strings.ReplaceAll(clineEvent(`"ls"`), "run_commands", "run_commands "),
		strings.Replace(clineEvent(`"ls"`), "run_commands", "read_files", 1),
		clineEvent(`"ls"`) + strings.Repeat(" ", domainrun.MaxChangeSetBytes),
	} {
		if _, err := clineCommands(strings.NewReader(event)); err == nil {
			t.Errorf("accepted %.70q", event)
		}
	}
}

func TestClineManagesOnlyItsOwnScript(t *testing.T) {
	root, home, bin := t.TempDir(), t.TempDir(), t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	checker := filepath.Join(bin, "guardrailctl-hook")
	const stub = `#!/bin/sh
[ "$1 $2 $3" = 'check --client cline' ] && [ "$DECISION" = allow ]
`
	if err := os.WriteFile(checker, []byte(stub), 0700); err != nil {
		t.Fatal(err)
	}
	for _, scope := range []string{"project", "user"} {
		infos, err := Setup(root, scope, "cline", true)
		if err != nil {
			t.Fatal(err)
		}
		path := infos[0].Config
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatal("dry-run wrote hook")
		}
		for i := 0; i < 2; i++ {
			if _, err := Setup(root, scope, "cline", false); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := currentSetup(filepath.Join(home, ".open-guardrail"), path, "cline"); err != nil {
			t.Fatal(err)
		}
		for _, decision := range []string{"allow", "deny"} {
			cmd := exec.Command("/bin/sh", path)
			cmd.Env = append(os.Environ(), "DECISION="+decision)
			raw, err := cmd.Output()
			var value map[string]any
			if err != nil || json.Unmarshal(raw, &value) != nil || value["cancel"] != (decision == "deny") {
				t.Fatalf("%s: got %s, %v", decision, raw, err)
			}
		}
		if err := Uninstall(root, scope, "cline", true); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(path); err != nil {
			t.Fatal(err)
		}
		for i := 0; i < 2; i++ {
			if err := Uninstall(root, scope, "cline", false); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatal("managed hook survived uninstall")
		}
	}
}

func TestClinePreservesNewAndEditedScripts(t *testing.T) {
	bin := t.TempDir()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	if err := os.WriteFile(filepath.Join(bin, "guardrailctl-hook"), []byte("#!/bin/sh\nexit 0\n"), 0700); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name      string
		installed bool
	}{
		{"pre-existing script", false},
		{"edited after setup", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			path := filepath.Join(root, ".cline", "hooks", "PreToolUse.sh")
			if tc.installed {
				if _, err := Setup(root, "project", "cline", false); err != nil {
					t.Fatal(err)
				}
			} else if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
				t.Fatal(err)
			}
			const userScript = "# local"
			if err := os.WriteFile(path, []byte(userScript), 0700); err != nil {
				t.Fatal(err)
			}
			if _, err := Setup(root, "project", "cline", false); err == nil {
				t.Fatal("setup accepted a user file")
			}
			// An unmanaged file is a no-op. An edited installation needs explicit review.
			err := Uninstall(root, "project", "cline", false)
			if tc.installed && err == nil {
				t.Fatal("uninstall accepted a user edit")
			}
			if !tc.installed && err != nil {
				t.Fatalf("uninstall should ignore an unmanaged file: %v", err)
			}
			if data, err := os.ReadFile(path); err != nil || string(data) != userScript {
				t.Fatal("user script changed")
			}
		})
	}
}
