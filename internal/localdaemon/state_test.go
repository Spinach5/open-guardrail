package localdaemon

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func TestAtomicReplacementKeepsWholePrivateFiles(t *testing.T) {
	name := filepath.Join(t.TempDir(), "state.json")
	first, second := bytes.Repeat([]byte("a"), 32<<10), bytes.Repeat([]byte("b"), 32<<10)
	if err := WriteFile(name, first, 0600); err != nil {
		t.Fatal(err)
	}
	done, failures := make(chan struct{}), make(chan error, 1)
	go func() {
		defer close(done)
		for i := 0; i < 128; i++ {
			data, err := os.ReadFile(name)
			if err != nil || (!bytes.Equal(data, first) && !bytes.Equal(data, second)) {
				failures <- fmt.Errorf("reader observed an incomplete replacement: %v", err)
				return
			}
		}
	}()
	for i := 0; i < 16; i++ {
		data := first
		if i%2 == 0 {
			data = second
		}
		if err := WriteFile(name, data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	<-done
	select {
	case err := <-failures:
		t.Fatal(err)
	default:
	}
	info, err := os.Stat(name)
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatalf("replacement changed private file permissions: %v", err)
	}
}
