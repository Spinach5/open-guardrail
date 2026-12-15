package localdaemon

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
)

func TestExplicitEndpointNeverFallsBackOrStartsDaemon(t *testing.T) {
	for _, origin := range []string{"https://127.0.0.1:8080", "http://localhost:8080",
		"http://192.0.2.1:8080", "http://user:secret@127.0.0.1:8080", "http://127.0.0.1:8080/path"} {
		if _, err := ValidateURL(origin); err == nil {
			t.Fatalf("unsupported local endpoint accepted: %s", origin)
		}
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer server.Close()
	manager := &Manager{Dir: filepath.Join(t.TempDir(), "state")}
	if _, err := manager.Resolve(context.Background(), server.URL, true, true); err == nil {
		t.Fatal("explicit unhealthy endpoint silently fell back")
	}
	_, ready, err := manager.Status()
	if err != nil || ready {
		t.Fatalf("explicit failure started a managed service: ready=%v err=%v", ready, err)
	}
}
