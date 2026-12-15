package buildinfo

import (
	"bytes"
	"encoding/json"
	"testing"
)

func TestInfoSerializationNeverExposesCommit(t *testing.T) {
	data, err := json.Marshal(Info{Version: "test-version", Commit: "secret-commit"})
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != `{"version":"test-version"}` {
		t.Fatalf("unexpected public representation: %s", data)
	}
}

func TestClientVersionOnlyHandlesStandaloneFlag(t *testing.T) {
	var out bytes.Buffer
	for _, args := range [][]string{nil, {"version"}, {"--version"}, {"--", "child", "--client-version"}, {"--client-version", "extra"}} {
		if PrintClientVersion(args, &out) || out.Len() != 0 {
			t.Fatalf("intercepted %q", args)
		}
	}
	if !PrintClientVersion([]string{"--client-version"}, &out) || out.String() != Version+"\n" {
		t.Fatalf("unexpected client version %q", out.String())
	}
}
