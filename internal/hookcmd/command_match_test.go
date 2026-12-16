package hookcmd

import (
	"bytes"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alibaba/open-guardrail/internal/localdaemon"
)

func commandFixture(t testing.TB, n int) string {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	root, err := projectDirectory(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	home, _ := localdaemon.Home()
	reg := commandRegistry{Version: 1, Rules: []commandRule{}}
	for i := 0; i < n; i++ {
		reg.Rules = append(reg.Rules, commandRule{Name: fmt.Sprintf("rule-%d", i), Prefix: []string{"artifact", fmt.Sprintf("action%d", i)}, Enabled: true, Agent: "all"})
	}
	if n > 0 {
		reg.Rules[0].Prefix[1] = "promote"
		if err := localdaemon.WriteJSON(registryPath(home, root), reg); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func TestUnmatchedCommandIsolation(t *testing.T) {
	root := commandFixture(t, 1)
	child := filepath.Join(root, "child")
	if err := os.Mkdir(child, 0700); err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { calls.Add(1); w.WriteHeader(503) }))
	defer server.Close()
	marker := filepath.Join(root, "git-invoked")
	t.Setenv("PATH", root)
	if err := os.WriteFile(filepath.Join(root, "git"), []byte("#!/bin/sh\n: > "+quote(marker)+"\nexit 1\n"), 0700); err != nil {
		t.Fatal(err)
	}
	check := func(command string, code int) {
		t.Helper()
		var out, diag bytes.Buffer
		got := Main([]string{"check", "--server", server.URL, "--cwd", child, "--command", command}, nil, &out, &diag)
		if got != code || out.Len() != 0 || (code == 0 && diag.Len() != 0) || (code == 2 && !bytes.Contains(diag.Bytes(), []byte("rule-0"))) {
			t.Fatalf("%q code %d output %s %s", command, got, out.String(), diag.String())
		}
	}
	if err := localdaemon.WriteFile(filepath.Join(root, ".guardrail", "packs.lock.json"), []byte(`{"schemaVersion":"guardrail.packs-lock/v1","packs":{}}`), 0600); err != nil {
		t.Fatal(err)
	}
	for _, cmd := range []string{"git status", "git push origin main:target", "npm install", "artifact list", "artifact promote-preview", "echo 'artifact promote'", "echo artifact promote", "pwd && ls", "false", "ls $dir", "printf '%s' 'artifact promote'", "bash -c 'echo artifact promote'"} {
		check(cmd, 0)
	}
	for _, cmd := range []string{"artifact promote", "artifact promote --env staging", "/bin/artifact 'promote'", "cd child && artifact promote", "echo $(artifact promote)", "env X=y artifact promote", "bash -c 'artifact promote'", "artifact $action", "timeout 5 artifact promote", "sudo -u demo artifact promote", "nice -n 5 artifact promote", "command artifact promote"} {
		check(cmd, 2)
	}
	for _, wrapper := range []string{
		"sudo -p 'x'", "sudo --prompt prompt -u demo", "sudo -np prompt",
		"timeout -s KILL 30", "timeout --kill-after 2s --signal TERM 5s",
		"timeout -sKILL -- 30", "sudo --prompt=x --", "nice --adjustment=5",
		"nice --adjustment 5", "sudo -p x timeout -s KILL 30 nice --adjustment 5",
		"env -S 'X=y'", "env --split-string='-i X=y'", "env -SX=y",
	} {
		check(wrapper+" artifact promote", 2)
		check(wrapper+" artifact promote-preview", 0)
		check(wrapper+" echo artifact promote", 0)
	}
	check("env -S 'X=y artifact' promote", 2)
	check("env -S 'echo' artifact promote", 0)
	check("env -S 'artifact promote' --env staging", 2)
	check("env --split-string 'X=y timeout -s KILL' 10 artifact promote", 2)
	check("env -S 'X=y' echo $(artifact promote)", 2)
	check("sudo -p 'artifact promote' echo ok", 0)
	if calls.Load() != 0 {
		t.Fatalf("unexpected HTTP calls: %d", calls.Load())
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatal("Git was started")
	}
	home, _ := localdaemon.Home()
	files, err := os.ReadDir(filepath.Join(home, "local"))
	if err != nil || len(files) != 1 || files[0].Name() != "commands" {
		t.Fatalf("unexpected local state: %v %v", files, err)
	}
}

func TestCommandRuleScope(t *testing.T) {
	root := commandFixture(t, 1)
	other := t.TempDir()
	if err := checkAction(t.Context(), &options{}, "artifact promote", other, "Bash"); err != nil {
		t.Fatal(err)
	}
	home, _ := localdaemon.Home()
	path := registryPath(home, root)
	reg, err := readRegistry(path)
	if err != nil {
		t.Fatal(err)
	}
	reg.Rules[0].Agent = "codex"
	if err := localdaemon.WriteJSON(path, reg); err != nil {
		t.Fatal(err)
	}
	for _, client := range []string{"codex", "claude-code"} {
		var out, diag bytes.Buffer
		input := bytes.NewBufferString(fmt.Sprintf(`{"cwd":%q,"tool_name":"exec_command","tool_input":{"cmd":"artifact promote"}}`, root))
		code := Main([]string{"check", "--client", client}, input, &out, &diag)
		if (code == 2) != (client == "codex") {
			t.Fatalf("%s: %s", client, diag.String())
		}
	}
}

// Include process startup, Cobra, JSON input and disk reads. Build once outside
// the timed region. This measures the plugin, excluding host scheduling.
func BenchmarkUnmatchedHookProcess(b *testing.B) {
	binary := filepath.Join(b.TempDir(), "guardrailctl-hook")
	if data, err := exec.Command("go", "build", "-o", binary, "../../cmd/guardrailctl-hook").CombinedOutput(); err != nil {
		b.Fatalf("%v: %s", err, data)
	}
	for _, count := range []int{0, 1, 100} {
		b.Run(fmt.Sprint(count), func(b *testing.B) {
			root := commandFixture(b, count)
			input := []byte(fmt.Sprintf(`{"cwd":%q,"tool_name":"Bash","tool_input":{"command":"artifact list"}}`, root))
			samples := make([]time.Duration, b.N)
			b.ResetTimer()
			for i := range samples {
				start := time.Now()
				cmd := exec.Command(binary, "check", "--client", "claude-code")
				cmd.Stdin = bytes.NewReader(input)
				data, err := cmd.CombinedOutput()
				samples[i] = time.Since(start)
				if err != nil || len(data) != 0 {
					b.Fatalf("%v: %s", err, data)
				}
			}
			b.StopTimer()
			b.ReportMetric(float64(samples[0].Microseconds()), "first-us")
			slices.Sort(samples)
			b.ReportMetric(float64(samples[(b.N-1)/2].Microseconds()), "p50-us")
			b.ReportMetric(float64(samples[(b.N*95-1)/100].Microseconds()), "p95-us")
		})
	}
}

func TestPrepareRejectsInvalidRequestBeforeConnecting(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	for _, expired := range []bool{true, false} {
		p := pendingCommand{Created: time.Now().Unix()}
		if expired {
			p.Created -= 601
		}
		id := p.id()
		if !expired {
			p.Action.Client = "changed"
		}
		dir, err := requestDir(id)
		if err != nil {
			t.Fatal(err)
		}
		if err := localdaemon.WriteJSON(filepath.Join(dir, "request.json"), p); err != nil {
			t.Fatal(err)
		}
		var out, diag bytes.Buffer
		if Main([]string{"prepare", "--request", id}, nil, &out, &diag) != 2 || !bytes.Contains(diag.Bytes(), []byte("expired or modified")) {
			t.Fatal(diag.String())
		}
	}
}

func TestPruneCommandRequests(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	now := time.Now()
	for _, tc := range []struct {
		name   string
		age    time.Duration
		ttl    time.Duration
		edited bool
	}{
		{"pending", time.Minute, 0, false}, {"expired", 11 * time.Minute, 0, false}, {"active-run", 12 * time.Minute, time.Minute, false}, {"expired-run", 13 * time.Minute, -time.Minute, false}, {"edited", 14 * time.Minute, -time.Minute, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := pendingCommand{Created: now.Add(-tc.age).Unix(), Nonce: tc.name}
			dir, err := requestDir(p.id())
			if err != nil {
				t.Fatal(err)
			}
			write := func(name, data string) {
				t.Helper()
				if err := localdaemon.WriteFile(filepath.Join(dir, name), []byte(data), 0600); err != nil {
					t.Fatal(err)
				}
			}
			if err := localdaemon.WriteJSON(filepath.Join(dir, "request.json"), p); err != nil {
				t.Fatal(err)
			}
			if tc.ttl != 0 {
				write("credential.json", fmt.Sprintf(`{"expiresAt":%d}`, now.Add(tc.ttl).Unix()))
				write("attempt", localdaemon.Digest([]byte("empty")))
				write("submission.json", "empty")
				if tc.edited {
					write("submission.json", "my evidence")
				}
			}
			pruneRequests(filepath.Dir(dir), now)
			present := func(name string) bool { _, err := os.Stat(filepath.Join(dir, name)); return err == nil }
			keep := tc.age < requestLifetime || tc.ttl > 0
			if present("request.json") != keep || present("credential.json") != (tc.ttl > 0) || present("submission.json") != (tc.edited || tc.ttl > 0) || present(".") != (keep || tc.edited) {
				t.Fatal("incorrect request retention")
			}
		})
	}
}
