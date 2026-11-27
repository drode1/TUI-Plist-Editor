package job

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestConfigLocation(t *testing.T) {
	home, xdg := t.TempDir(), t.TempDir()
	if got, want := NewStore(home, xdg).Dir, filepath.Join(xdg, "tui-plist-editor"); got != want {
		t.Fatalf("absolute XDG_CONFIG_HOME: %q, want %q", got, want)
	}
	for _, value := range []string{"", "relative"} {
		if got, want := NewStore(home, value).Dir, filepath.Join(home, ".config", "tui-plist-editor"); got != want {
			t.Fatalf("XDG_CONFIG_HOME=%q: %q, want %q", value, got, want)
		}
	}
}

func TestStoreRoundTripAndRefusesIdentityChange(t *testing.T) {
	store := NewStore(t.TempDir(), "")
	cfg := decode(t, exampleJob)
	if err := store.Save(cfg, true); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(store.Dir, cfg.Job.Label+".yaml")
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("YAML permissions = %o, want 600", info.Mode().Perm())
	}
	second := cfg
	second.Enabled = false
	if err := store.Save(second, true); !errors.Is(err, fs.ErrExist) {
		t.Fatalf("create existing: %v, want ErrExist", err)
	}
	second.Scope = GlobalAgent
	second.Job.UserName, second.Job.GroupName = "", ""
	if err := store.Save(second, false); err == nil {
		t.Fatal("accepted a different scope for the same label")
	}
	list, err := store.List()
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(list, []Config{cfg}) {
		t.Fatalf("round trip or rejected saves changed data: %+v", list)
	}
	cfg.Enabled = false
	if err := store.Save(cfg, false); err != nil {
		t.Fatal(err)
	}
	list, err = store.List()
	if err != nil || !reflect.DeepEqual(list, []Config{cfg}) {
		t.Fatalf("disabled job not preserved: %+v, %v", list, err)
	}
}

func TestStoreListsGoodJobsAlongsideBrokenFiles(t *testing.T) {
	store := NewStore(t.TempDir(), "")
	cfg := decode(t, exampleJob)
	if err := store.Save(cfg, true); err != nil {
		t.Fatal(err)
	}
	for _, file := range []string{"com.example.mismatch", "com.example.multiple"} {
		text := exampleJob
		if strings.HasSuffix(file, "multiple") {
			text = strings.Replace(text, cfg.Job.Label, file, 1) + "---\nunused: true\n"
		}
		if err := os.WriteFile(filepath.Join(store.Dir, file+".yaml"), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	list, err := store.List()
	if err == nil || !strings.Contains(err.Error(), "не соответствует") || !strings.Contains(err.Error(), "один документ") {
		t.Fatalf("missing parse diagnostics: %v", err)
	}
	if !reflect.DeepEqual(list, []Config{cfg}) {
		t.Fatalf("valid job lost: %+v", list)
	}
}
