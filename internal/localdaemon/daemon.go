// Package localdaemon manages the single-user loopback SQLite service.
package localdaemon

import (
	"bufio"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

type Runtime struct {
	Server       string `json:"server"`
	PID          int    `json:"pid"`
	ProcessStart string `json:"processStart"`
	Executable   string `json:"executable"`
	DataDir      string `json:"dataDir"`
	LogFile      string `json:"logFile"`
	StartedAt    int64  `json:"startedAt"`
}

type Manager struct {
	Dir string
}

func New() (*Manager, error) {
	home, err := Home()
	if err != nil {
		return nil, err
	}
	return &Manager{Dir: filepath.Join(home, "local")}, nil
}

func ValidateURL(raw string) (string, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "http" || u.User != nil || u.Path != "" ||
		u.RawQuery != "" || u.Fragment != "" || u.Port() == "" {
		return "", errors.New("V1 ScenarioPacks require an HTTP origin on a literal loopback address")
	}
	ip := net.ParseIP(u.Hostname())
	if ip == nil || !ip.IsLoopback() {
		return "", errors.New("V1 ScenarioPacks support local loopback services only")
	}
	return u.String(), nil
}

func Ready(ctx context.Context, server string) bool {
	server, err := ValidateURL(server)
	if err != nil {
		return false
	}
	ctx, cancel := context.WithTimeout(ctx, 500*time.Millisecond)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, server+"/readyz", nil)
	if err != nil {
		return false
	}
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	response, err := client.Do(request)
	if err != nil {
		return false
	}
	response.Body.Close()
	return response.StatusCode == http.StatusOK
}

func (m *Manager) Status() (Runtime, bool, error) {
	var value Runtime
	if err := ReadJSON(filepath.Join(m.Dir, "runtime.json"), &value); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return value, false, nil
		}
		return value, false, err
	}
	if _, err := ValidateURL(value.Server); err != nil {
		return value, false, err
	}
	return value, Ready(context.Background(), value.Server), nil
}

// Resolve never substitutes a different service for an explicitly selected URL.
// The public parent marks its automatic default separately from a user override.
func (m *Manager) Resolve(ctx context.Context, server string, explicit, start bool) (string, error) {
	if explicit {
		valid, err := ValidateURL(server)
		if err != nil {
			return "", err
		}
		if !Ready(ctx, valid) {
			return "", errors.New("the explicitly selected local service is not ready")
		}
		return valid, nil
	}
	runtime, ready, err := m.Status()
	if err != nil {
		return "", err
	}
	if ready {
		return runtime.Server, nil
	}
	if Ready(ctx, "http://127.0.0.1:8080") {
		return "http://127.0.0.1:8080", nil
	}
	if !start {
		return "", errors.New("local service is not ready; run guardrailctl hook daemon start")
	}
	runtime, err = m.Start(ctx, "", "")
	return runtime.Server, err
}

func (m *Manager) Start(ctx context.Context, binary, dataDir string) (Runtime, error) {
	var value Runtime
	err := WithLock(filepath.Join(m.Dir, "daemon.lock"), func() error {
		current, ready, err := m.Status()
		if err != nil {
			return err
		}
		if ready {
			if dataDir != "" && filepath.Clean(dataDir) != current.DataDir {
				return errors.New("a managed service already uses a different data directory")
			}
			value = current
			return nil
		}
		if current.PID > 0 && current.ProcessStart != "" && processStart(current.PID) == current.ProcessStart {
			return errors.New("managed service is still running but not ready; inspect its log or stop it before restarting")
		}
		if binary == "" {
			executable, _ := os.Executable()
			sibling := filepath.Join(filepath.Dir(executable), "open-guardrail")
			if info, err := os.Stat(sibling); err == nil && info.Mode().IsRegular() {
				binary = sibling
			} else {
				binary, err = exec.LookPath("open-guardrail")
				if err != nil {
					return errors.New("install open-guardrail beside the plugins or put it in PATH")
				}
			}
		}
		binary, err = filepath.Abs(binary)
		if err != nil {
			return err
		}
		if dataDir == "" {
			dataDir = filepath.Join(m.Dir, "data")
		}
		dataDir, err = filepath.Abs(dataDir)
		if err != nil {
			return err
		}
		id, err := ID()
		if err != nil {
			return err
		}
		logPath := filepath.Join(m.Dir, "daemon-"+id+".log")
		log, err := os.OpenFile(logPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if err != nil {
			return err
		}
		defer log.Close()
		if err := pruneDaemonLogs(m.Dir, 10, logPath, current.LogFile); err != nil {
			return err
		}
		// Port 0 is bound by the service itself; no probe-then-bind port race.
		child := exec.Command(binary, "serve", "--listen", "127.0.0.1:0", "--data-dir", dataDir)
		child.Env = serviceEnvironment()
		child.Stdout, child.Stderr = log, log
		detach(child)
		if err := child.Start(); err != nil {
			return errors.New("cannot start local OpenGuardrail service")
		}
		// Reap the child if this caller stays alive through daemon shutdown.
		// Waiting in the background still lets a short-lived CLI exit independently.
		go func() { _ = child.Wait() }()
		complete := false
		defer func() {
			if !complete {
				_ = child.Process.Kill()
			}
		}()
		wait, cancel := context.WithTimeout(ctx, 35*time.Second)
		defer cancel()
		for {
			server := readyURL(logPath)
			if server != "" && Ready(wait, server) {
				value = Runtime{Server: server, PID: child.Process.Pid, ProcessStart: processStart(child.Process.Pid),
					Executable: binary, DataDir: dataDir, LogFile: logPath, StartedAt: time.Now().Unix()}
				if value.ProcessStart == "" {
					return errors.New("cannot identify the managed service process")
				}
				if err := WriteJSON(filepath.Join(m.Dir, "runtime.json"), value); err != nil {
					return err
				}
				complete = true
				return nil
			}
			select {
			case <-wait.Done():
				return fmt.Errorf("local service did not become ready; inspect %s", logPath)
			case <-time.After(100 * time.Millisecond):
			}
		}
	})
	return value, err
}

// Keep only recent managed logs. Protect the new startup log and the previous
// runtime's diagnostic log; never follow symlinks or touch unrelated files.
func pruneDaemonLogs(dir string, limit int, protected ...string) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	keep := map[string]bool{}
	for _, name := range protected {
		if name != "" {
			keep[filepath.Clean(name)] = true
		}
	}
	var logs []os.FileInfo
	for _, entry := range entries {
		name := entry.Name()
		if !strings.HasPrefix(name, "daemon-") || !strings.HasSuffix(name, ".log") || len(name) != 43 {
			continue
		}
		if _, err := hex.DecodeString(name[7:39]); err != nil {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		if info.Mode().IsRegular() {
			logs = append(logs, info)
		}
	}
	sort.Slice(logs, func(i, j int) bool {
		a, b := logs[i], logs[j]
		pa, pb := keep[filepath.Join(dir, a.Name())], keep[filepath.Join(dir, b.Name())]
		if pa != pb {
			return pa
		}
		if a.ModTime().Equal(b.ModTime()) {
			return a.Name() > b.Name()
		}
		return a.ModTime().After(b.ModTime())
	})
	for i, log := range logs {
		path := filepath.Join(dir, log.Name())
		if i >= limit && !keep[path] {
			if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			}
		}
	}
	return nil
}

func (m *Manager) Stop() error {
	return WithLock(filepath.Join(m.Dir, "daemon.lock"), func() error {
		runtime, _, err := m.Status()
		if err != nil {
			return err
		}
		if runtime.PID == 0 {
			return nil
		}
		// Never signal a PID that has been recycled for a different process.
		if runtime.ProcessStart == "" || processStart(runtime.PID) != runtime.ProcessStart {
			return errors.New("managed process identity no longer matches; refusing to signal the PID")
		}
		process, err := os.FindProcess(runtime.PID)
		if err != nil {
			return err
		}
		defer process.Release()
		if err := terminate(process); err != nil {
			return err
		}
		for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); {
			if processStart(runtime.PID) != runtime.ProcessStart {
				return os.Remove(filepath.Join(m.Dir, "runtime.json"))
			}
			time.Sleep(100 * time.Millisecond)
		}
		return errors.New("service has not exited yet; inspect daemon status before retrying")
	})
}

func processStart(pid int) string {
	if pid <= 0 {
		return ""
	}
	if identity := nativeProcessStart(pid); identity != "" {
		return identity
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	command := exec.CommandContext(ctx, "ps", "-p", strconv.Itoa(pid), "-o", "lstart=")
	command.Env = append(os.Environ(), "LC_ALL=C", "LANG=C")
	out, err := command.Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

func readyURL(name string) string {
	f, err := os.Open(name)
	if err != nil {
		return ""
	}
	defer f.Close()
	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 4096), 1<<20)
	for scanner.Scan() {
		var event struct {
			Message string `json:"msg"`
			URL     string `json:"url"`
		}
		if json.Unmarshal(scanner.Bytes(), &event) == nil && event.Message == "server ready" {
			if value, err := ValidateURL(event.URL); err == nil {
				return value
			}
		}
	}
	return ""
}

func serviceEnvironment() []string {
	var values []string
	for _, name := range []string{"PATH", "HOME", "TMPDIR", "TMP", "TEMP", "LANG", "LC_ALL"} {
		if value, ok := os.LookupEnv(name); ok {
			values = append(values, name+"="+value)
		}
	}
	return values
}
