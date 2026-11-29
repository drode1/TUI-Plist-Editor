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

func TestStoreMoveScopeSavesDisabledAtSamePath(t *testing.T) {
	store := NewStore(t.TempDir(), "")
	old := decode(t, exampleJob)
	if err := store.Save(old, true); err != nil {
		t.Fatal(err)
	}
	target := old
	target.Scope = GlobalAgent
	target.Job.UserName, target.Job.GroupName = "", ""
	target.Job.ProgramArguments = []string{"/usr/bin/true", "updated argument"}
	calls := 0
	if err := store.MoveScope(target, old, func(current Config) error {
		calls++
		if !reflect.DeepEqual(current, old) {
			t.Fatalf("retire got %+v, want saved config %+v", current, old)
		}
		list, err := store.List()
		if err != nil || !reflect.DeepEqual(list, []Config{old}) {
			t.Fatalf("job changed before retirement: %+v, %v", list, err)
		}
		if err := store.SetEnabled(current, true, func(Config) error {
			t.Fatal("reinstalled the old job while retirement was in progress")
			return nil
		}); err == nil {
			t.Fatal("apply did not report that the store is busy")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if calls != 1 {
		t.Fatalf("retire called %d times, want 1", calls)
	}
	target.Enabled = false
	list, err := store.List()
	if err != nil || !reflect.DeepEqual(list, []Config{target}) {
		t.Fatalf("job after move: %+v, %v, want %+v", list, err, target)
	}
	info, err := os.Stat(filepath.Join(store.Dir, old.Job.Label+".yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("YAML permissions after move = %o, want 600", info.Mode().Perm())
	}
}

func TestStoreMoveScopeRefusesInvalidMoveBeforeRetiring(t *testing.T) {
	store := NewStore(t.TempDir(), "")
	old := decode(t, exampleJob)
	if err := store.Save(old, true); err != nil {
		t.Fatal(err)
	}
	invalid := old
	invalid.Scope = GlobalAgent // The saved daemon's UserName and GroupName are invalid here.
	target := invalid
	target.Job.UserName, target.Job.GroupName = "", ""
	stale := old
	stale.Scope = UserAgent
	for _, tt := range []struct {
		name   string
		target Config
		from   Config
	}{
		{"stale source scope", target, stale},
		{"invalid target config", invalid, old},
		{"unchanged scope", old, old},
	} {
		t.Run(tt.name, func(t *testing.T) {
			err := store.MoveScope(tt.target, tt.from, func(Config) error {
				t.Fatal("retire called for a rejected move")
				return nil
			})
			if err == nil {
				t.Fatal("move unexpectedly succeeded")
			}
			list, err := store.List()
			if err != nil || !reflect.DeepEqual(list, []Config{old}) {
				t.Fatalf("job changed after rejected move: %+v, %v", list, err)
			}
		})
	}
}

func TestStoreMoveScopeRetireFailurePreservesExistingYAML(t *testing.T) {
	store := Store{Dir: t.TempDir()}
	original := "# keep this comment\n" + exampleJob
	target := decode(t, original)
	from := target
	target.Scope = UserAgent
	target.Job.UserName, target.Job.GroupName = "", ""
	name := target.Job.Label + ".yaml"
	path := filepath.Join(store.Dir, name)
	if err := os.WriteFile(path, []byte(original), 0o600); err != nil {
		t.Fatal(err)
	}
	retireErr := errors.New("retirement failed")
	if err := store.MoveScope(target, from, func(Config) error { return retireErr }); !errors.Is(err, retireErr) {
		t.Fatalf("move got %v, want %v", err, retireErr)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != original {
		t.Fatalf("YAML changed after retirement failure:\n%s", data)
	}
	entries, err := os.ReadDir(store.Dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != name {
		t.Fatalf("unexpected files after retirement failure: %v", entries)
	}
}

func TestStoreMoveScopeRejectsStaleSnapshotBeforeRetiring(t *testing.T) {
	for _, change := range []struct {
		name string
		edit func(*Config)
	}{
		{"enabled", func(c *Config) { c.Enabled = !c.Enabled }},
		{"arguments", func(c *Config) { c.Job.ProgramArguments = []string{"/usr/bin/true", "new"} }},
		{"environment", func(c *Config) { c.Job.EnvironmentVariables = map[string]string{"NEW": "value"} }},
	} {
		t.Run(change.name, func(t *testing.T) {
			store := NewStore(t.TempDir(), "")
			old := decode(t, exampleJob)
			if err := store.Save(old, true); err != nil {
				t.Fatal(err)
			}
			current := decode(t, exampleJob)
			change.edit(&current)
			if err := store.Save(current, false); err != nil {
				t.Fatal(err)
			}
			target := old
			target.Scope = UserAgent
			target.Job.UserName, target.Job.GroupName = "", ""
			err := store.MoveScope(target, old, func(Config) error {
				t.Fatal("retire called for a stale snapshot")
				return nil
			})
			if err == nil {
				t.Fatal("move accepted a stale snapshot")
			}
			list, err := store.List()
			if err != nil || !reflect.DeepEqual(list, []Config{current}) {
				t.Fatalf("stale move changed YAML: %+v, %v", list, err)
			}
		})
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
