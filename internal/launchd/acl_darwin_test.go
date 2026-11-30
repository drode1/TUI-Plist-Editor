package launchd

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestDarwinACL(t *testing.T) {
	path := filepath.Join(t.TempDir(), "job")
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := checkACL(path); err != nil {
		t.Fatalf("file without an ACL: %v", err)
	}
	if out, err := exec.CommandContext(t.Context(), "/bin/chmod", "+a", "everyone allow read", path).CombinedOutput(); err != nil {
		t.Fatalf("set ACL on temporary test file: %v: %s", err, out)
	}
	if err := checkACL(path); err == nil || !strings.Contains(err.Error(), "ACL") {
		t.Fatalf("file with an ACL: %v", err)
	}
}
