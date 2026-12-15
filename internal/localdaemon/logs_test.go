package localdaemon

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestDaemonLogRetentionProtectsCurrentAndUnrelatedFiles(t *testing.T) {
	dir := t.TempDir()
	var logs []string
	for i := 0; i < 14; i++ {
		path := filepath.Join(dir, fmt.Sprintf("daemon-%032x.log", i))
		if err := os.WriteFile(path, []byte("startup log"), 0600); err != nil {
			t.Fatal(err)
		}
		stamp := time.Unix(int64(i+1), 0)
		if err := os.Chtimes(path, stamp, stamp); err != nil {
			t.Fatal(err)
		}
		logs = append(logs, path)
	}
	unrelated := filepath.Join(dir, "daemon-not-a-managed-id.log")
	if err := os.WriteFile(unrelated, []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, fmt.Sprintf("daemon-%032x.log", 99))
	if err := os.Symlink(unrelated, link); err != nil {
		t.Fatal(err)
	}
	if err := pruneDaemonLogs(dir, 3, logs[0], logs[13]); err != nil {
		t.Fatal(err)
	}
	for i, path := range logs {
		_, err := os.Stat(path)
		if i == 0 || i == 12 || i == 13 {
			if err != nil {
				t.Fatalf("protected/recent log removed: %s: %v", path, err)
			}
		} else if !os.IsNotExist(err) {
			t.Fatalf("old log retained: %s: %v", path, err)
		}
	}
	for _, path := range []string{unrelated, link} {
		if _, err := os.Lstat(path); err != nil {
			t.Fatalf("retention touched unrelated file/symlink: %v", err)
		}
	}
}
