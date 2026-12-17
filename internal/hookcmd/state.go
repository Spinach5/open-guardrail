package hookcmd

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"time"

	"github.com/alibaba/open-guardrail/internal/localdaemon"
)

type boundedBuffer struct{ buffer bytes.Buffer }

func (b *boundedBuffer) String() string { return b.buffer.String() }

func (b *boundedBuffer) Write(data []byte) (int, error) {
	if b.buffer.Len()+len(data) > 1<<20 {
		return 0, errors.New("command output exceeds 1 MiB")
	}
	return b.buffer.Write(data)
}

type Issued struct {
	RunID     string `json:"runId"`
	Server    string `json:"server"`
	Repo      string `json:"repo"`
	PackName  string `json:"packName"`
	Action    Action `json:"action"`
	CreatedAt int64  `json:"createdAt"`
}

type Override struct {
	ID           string `json:"id"`
	BlockedRunID string `json:"blockedRunId"`
	AuditRunID   string `json:"auditRunId"`
	Server       string `json:"server"`
	Repo         string `json:"repo"`
	PackName     string `json:"packName"`
	Fingerprint  string `json:"fingerprint"`
	ExpiresAt    int64  `json:"expiresAt"`
	Reason       string `json:"reason"`
}

type Ledger struct {
	Commands      []commandIssue `json:"commands,omitempty"`
	SchemaVersion string         `json:"schemaVersion"`
	Runs          []Issued       `json:"runs"`
	Overrides     []Override     `json:"overrides"`
}

func ledgerPath(home string) string { return filepath.Join(home, "local", "issued-runs.json") }

func readLedger(home string) (Ledger, error) {
	value := Ledger{SchemaVersion: "guardrail.issued-runs/v1", Runs: []Issued{}, Overrides: []Override{}}
	if err := localdaemon.ReadJSON(ledgerPath(home), &value); err != nil && !errors.Is(err, os.ErrNotExist) {
		return value, err
	}
	if value.SchemaVersion != "guardrail.issued-runs/v1" {
		return value, errors.New("unsupported issued-runs.json format")
	}
	return value, nil
}

func updateLedger(home string, fn func(*Ledger)) error {
	return localdaemon.WithLock(ledgerPath(home)+".lock", func() error {
		value, err := readLedger(home)
		if err != nil {
			return err
		}
		fn(&value)
		if len(value.Runs) > 2048 {
			value.Runs = value.Runs[len(value.Runs)-2048:]
		}
		if len(value.Overrides) > 2048 {
			value.Overrides = value.Overrides[len(value.Overrides)-2048:]
		}
		return localdaemon.WriteJSON(ledgerPath(home), value)
	})
}

type pendingAction struct {
	Command   string `json:"command"`
	Cwd       string `json:"cwd"`
	CreatedAt int64  `json:"createdAt"`
}

func pendingPath(home, repo string) string {
	return filepath.Join(home, "local", "pending", localdaemon.Digest([]byte(repo))+".json")
}

func rememberPending(home, repo, command, cwd string) error {
	absolute, err := filepath.Abs(cwd)
	if err != nil {
		return err
	}
	return localdaemon.WriteJSON(pendingPath(home, repo), pendingAction{Command: command, Cwd: absolute, CreatedAt: time.Now().Unix()})
}
