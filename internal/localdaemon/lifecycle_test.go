//go:build linux || darwin

package localdaemon

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Run the test executable as a real managed child without a separately built binary.
func TestDaemonProcessHelper(t *testing.T) {
	args := os.Args
	for len(args) > 0 && args[0] != "--" {
		args = args[1:]
	}
	if len(args) < 2 || args[1] != "serve" {
		return
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	if err := json.NewEncoder(os.Stdout).Encode(map[string]string{
		"msg": "server ready", "url": "http://" + listener.Addr().String(),
	}); err != nil {
		t.Fatal(err)
	}
	if err := http.Serve(listener, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/readyz" {
			http.NotFound(w, r)
			return
		}
		w.WriteHeader(http.StatusOK)
	})); err != nil {
		t.Fatal(err)
	}
}

func TestManagedDaemonStartReuseAndStop(t *testing.T) {
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	binary := filepath.Join(t.TempDir(), "open-guardrail")
	quoted := "'" + strings.ReplaceAll(executable, "'", "'\"'\"'") + "'"
	if err := os.WriteFile(binary, []byte("#!/bin/sh\nexec "+quoted+" -test.run='^TestDaemonProcessHelper$' -- \"$@\"\n"), 0700); err != nil {
		t.Fatal(err)
	}
	manager := &Manager{Dir: filepath.Join(t.TempDir(), "local")}
	t.Cleanup(func() {
		if err := manager.Stop(); err != nil {
			t.Errorf("cleanup managed daemon: %v", err)
		}
	})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	dataDir := filepath.Join(manager.Dir, "data")
	started, err := manager.Start(ctx, binary, dataDir)
	if err != nil {
		t.Fatal(err)
	}
	if started.PID <= 0 || started.ProcessStart == "" || started.Executable != binary || started.DataDir != dataDir {
		t.Fatalf("incomplete managed runtime: %+v", started)
	}
	if recorded, ready, err := manager.Status(); err != nil || !ready || recorded != started {
		t.Fatalf("started daemon is not ready or recorded: %+v %v %v", recorded, ready, err)
	}
	if reused, err := manager.Start(ctx, binary, dataDir); err != nil || reused != started {
		t.Fatalf("start did not reuse the existing daemon: %+v %v", reused, err)
	}
	if _, err := manager.Start(ctx, binary, filepath.Join(manager.Dir, "other-data")); err == nil {
		t.Fatal("start accepted a different data directory for the existing daemon")
	}
	if err := manager.Stop(); err != nil {
		t.Fatal(err)
	}
	if Ready(ctx, started.Server) {
		t.Fatal("stopped daemon still serves readiness")
	}
	if _, err := os.Stat(filepath.Join(manager.Dir, "runtime.json")); !os.IsNotExist(err) {
		t.Fatalf("stop did not remove runtime state: %v", err)
	}
	if err := manager.Stop(); err != nil {
		t.Fatalf("second stop is not idempotent: %v", err)
	}
}
