package localdaemon

import (
	"os"
	"strings"
	"testing"
)

func TestLinuxIdentityDoesNotRequirePSOrLocale(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	t.Setenv("LC_ALL", "unavailable-locale")
	if value := processStart(os.Getpid()); !strings.HasPrefix(value, "proc:") {
		t.Fatalf("Linux process identity requires ps: %q", value)
	}
}

func TestLinuxStartIdentityHandlesProcessNamesAndBoots(t *testing.T) {
	fields := make([]string, 20)
	for i := range fields {
		fields[i] = "0"
	}
	fields[0], fields[19] = "S", "12345"
	stat := "123 (server ) helper) " + strings.Join(fields, " ")
	if actual := linuxStartIdentity(stat, "boot-one\n"); actual != "proc:boot-one:12345" {
		t.Fatalf("wrong start-time field: %q", actual)
	}
	if linuxStartIdentity(stat, "boot-one") == linuxStartIdentity(stat, "boot-two") {
		t.Fatal("a reboot reused the same process identity")
	}
	for _, invalid := range []string{"", "123 (truncated) S 1", strings.Replace(stat, "12345", "invalid", 1)} {
		if value := linuxStartIdentity(invalid, "boot"); value != "" {
			t.Fatalf("invalid proc stat accepted: %q", value)
		}
	}
}
