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

func existingStore(t *testing.T) Store {
	t.Helper()
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	return Store{Dir: dir}
}

func sameConfig(a, b Config) bool {
	a.snapshot, b.snapshot = nil, nil
	return reflect.DeepEqual(a, b)
}

func sameConfigs(a, b []Config) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if !sameConfig(a[i], b[i]) {
			return false
		}
	}
	return true
}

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
	if !sameConfigs(list, []Config{cfg}) {
		t.Fatalf("round trip or rejected saves changed data: %+v", list)
	}
	cfg.Enabled = false
	if err := store.Save(cfg, false); err != nil {
		t.Fatal(err)
	}
	list, err = store.List()
	if err != nil || !sameConfigs(list, []Config{cfg}) {
		t.Fatalf("disabled job not preserved: %+v, %v", list, err)
	}
}

func TestStoreMoveSavesScopeChangeDisabledAtSamePath(t *testing.T) {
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
	if err := store.Move(target, old, func(current Config) error {
		calls++
		if !sameConfig(current, old) {
			t.Fatalf("retire got %+v, want saved config %+v", current, old)
		}
		list, err := store.List()
		if err != nil || !sameConfigs(list, []Config{old}) {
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
	if err != nil || !sameConfigs(list, []Config{target}) {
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

func TestStoreMoveRefusesInvalidMoveBeforeRetiring(t *testing.T) {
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
		{"unchanged identity", old, old},
	} {
		t.Run(tt.name, func(t *testing.T) {
			err := store.Move(tt.target, tt.from, func(Config) error {
				t.Fatal("retire called for a rejected move")
				return nil
			})
			if err == nil {
				t.Fatal("move unexpectedly succeeded")
			}
			list, err := store.List()
			if err != nil || !sameConfigs(list, []Config{old}) {
				t.Fatalf("job changed after rejected move: %+v, %v", list, err)
			}
		})
	}
}

func TestStoreMoveRetireFailurePreservesExistingYAML(t *testing.T) {
	store := existingStore(t)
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
	if err := store.Move(target, from, func(Config) error { return retireErr }); !errors.Is(err, retireErr) {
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

func TestStoreMoveRejectsStaleSnapshotBeforeRetiring(t *testing.T) {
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
			err := store.Move(target, old, func(Config) error {
				t.Fatal("retire called for a stale snapshot")
				return nil
			})
			if err == nil {
				t.Fatal("move accepted a stale snapshot")
			}
			list, err := store.List()
			if err != nil || !sameConfigs(list, []Config{current}) {
				t.Fatalf("stale move changed YAML: %+v, %v", list, err)
			}
		})
	}
}

func TestStoreMoveRenamesJob(t *testing.T) {
	for _, scope := range []Scope{Daemon, UserAgent} {
		t.Run(string(scope), func(t *testing.T) {
			store := NewStore(t.TempDir(), "")
			old := decode(t, exampleJob)
			if err := store.Save(old, true); err != nil {
				t.Fatal(err)
			}
			target := old
			target.Job.Label = "com.example.renamed"
			target.Scope = scope
			if scope != Daemon {
				target.Job.UserName, target.Job.GroupName = "", ""
			}
			name := target.Job.Label + ".yaml"
			calls := 0
			if err := store.Move(target, old, func(current Config) error {
				calls++
				if !sameConfig(current, old) {
					t.Fatalf("retire got %+v, want %+v", current, old)
				}
				list, err := store.List()
				if err != nil || !sameConfigs(list, []Config{old}) {
					t.Fatalf("YAML changed before retirement: %+v, %v", list, err)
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
			if err != nil || !sameConfigs(list, []Config{target}) {
				t.Fatalf("YAML after rename: %+v, %v, want %+v", list, err, target)
			}
			entries, err := os.ReadDir(store.Dir)
			if err != nil || len(entries) != 1 || entries[0].Name() != name {
				t.Fatalf("files after rename: %v, %v, want only %q", entries, err, name)
			}
		})
	}
}

func TestStoreMoveRejectsOccupiedDestinationBeforeRetiring(t *testing.T) {
	for _, kind := range []string{"valid YAML", "malformed YAML", "dangling symlink", "directory"} {
		t.Run(kind, func(t *testing.T) {
			store := NewStore(t.TempDir(), "")
			old := decode(t, exampleJob)
			if err := store.Save(old, true); err != nil {
				t.Fatal(err)
			}
			target := old
			target.Job.Label = "com.example.occupied"
			path := filepath.Join(store.Dir, target.Job.Label+".yaml")
			var err error
			switch kind {
			case "valid YAML":
				err = store.Save(target, true)
			case "malformed YAML":
				err = os.WriteFile(path, []byte("job: ["), 0o600)
			case "dangling symlink":
				err = os.Symlink("missing.yaml", path)
			case "directory":
				err = os.Mkdir(path, 0o700)
			}
			if err != nil {
				t.Fatal(err)
			}
			before, err := os.Lstat(path)
			if err != nil {
				t.Fatal(err)
			}
			err = store.Move(target, old, func(Config) error {
				t.Fatal("retire called despite the occupied destination")
				return nil
			})
			if !errors.Is(err, fs.ErrExist) {
				t.Fatalf("move got %v, want ErrExist", err)
			}
			after, err := os.Lstat(path)
			if err != nil || !os.SameFile(before, after) {
				t.Fatalf("destination changed: %v, %v", after, err)
			}
			current, _, err := store.load(old.Job.Label)
			if err != nil || !sameConfig(current, old) {
				t.Fatalf("source changed: %+v, %v", current, err)
			}
		})
	}
}

func TestStoreMoveDoesNotReplaceDestinationCreatedDuringRetire(t *testing.T) {
	store := NewStore(t.TempDir(), "")
	old := decode(t, exampleJob)
	if err := store.Save(old, true); err != nil {
		t.Fatal(err)
	}
	target := old
	target.Job.Label = "com.example.occupied"
	path := filepath.Join(store.Dir, target.Job.Label+".yaml")
	const foreign = "# created by an external writer\n"
	err := store.Move(target, old, func(Config) error {
		if err := os.WriteFile(path, []byte(foreign), 0o600); err != nil {
			t.Fatal(err)
		}
		return nil
	})
	if !errors.Is(err, fs.ErrExist) {
		t.Fatalf("move got %v, want ErrExist", err)
	}
	data, err := os.ReadFile(path)
	if err != nil || string(data) != foreign {
		t.Fatalf("destination changed: %q, %v", data, err)
	}
	current, _, err := store.load(old.Job.Label)
	if err != nil || !sameConfig(current, old) {
		t.Fatalf("source changed: %+v, %v", current, err)
	}
}

func TestStoreRetirementPreservesReplacedSource(t *testing.T) {
	for _, operation := range []string{"rename", "move scope", "delete"} {
		t.Run(operation, func(t *testing.T) {
			store := existingStore(t)
			old := decode(t, exampleJob)
			if err := store.Save(old, true); err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(store.Dir, old.Job.Label+".yaml")
			const replacement = "# new file with the same job\n" + exampleJob
			retire := func(Config) error {
				tmp := filepath.Join(store.Dir, "replacement")
				if err := os.WriteFile(tmp, []byte(replacement), 0o600); err != nil {
					t.Fatal(err)
				}
				if err := os.Rename(tmp, path); err != nil {
					t.Fatal(err)
				}
				return nil
			}
			target := old
			var err error
			switch operation {
			case "rename":
				target.Job.Label = "com.example.renamed"
				err = store.Move(target, old, retire)
			case "move scope":
				target.Scope = UserAgent
				target.Job.UserName, target.Job.GroupName = "", ""
				err = store.Move(target, old, retire)
			case "delete":
				err = store.Delete(old, retire)
			}
			if err == nil {
				t.Fatal("operation accepted a source replaced during retirement")
			}
			data, err := os.ReadFile(path)
			if err != nil || string(data) != replacement {
				t.Fatalf("replacement changed: %q, %v", data, err)
			}
			entries, err := os.ReadDir(store.Dir)
			if err != nil || len(entries) != 1 || entries[0].Name() != filepath.Base(path) {
				t.Fatalf("unexpected files after rejected operation: %v, %v", entries, err)
			}
		})
	}
}

func TestRemoveLinkedYAMLPreservesReplacement(t *testing.T) {
	dir := t.TempDir()
	tmp, dst := filepath.Join(dir, ".staged"), filepath.Join(dir, "target.yaml")
	if err := os.WriteFile(tmp, []byte(exampleJob), 0o600); err != nil {
		t.Fatal(err)
	}
	staged, err := os.Lstat(tmp)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Link(tmp, dst); err != nil {
		t.Fatal(err)
	}
	if err := removeLinkedYAML(dst, staged); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(dst); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("linked YAML still present after rollback: %v", err)
	}
	const foreign = "# replaced by an external writer\n"
	if err := os.WriteFile(dst, []byte(foreign), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := removeLinkedYAML(dst, staged); err == nil {
		t.Fatal("rollback accepted another file")
	}
	data, err := os.ReadFile(dst)
	if err != nil || string(data) != foreign {
		t.Fatalf("replacement changed during rollback: %q, %v", data, err)
	}
}

func TestStoreDelete(t *testing.T) {
	retireErr := errors.New("retirement failed")
	for _, tt := range []struct {
		name  string
		stale bool
		err   error
	}{
		{name: "success"},
		{name: "retirement failed", err: retireErr},
		{name: "stale snapshot", stale: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			store := existingStore(t)
			original := "# keep this comment\n" + exampleJob
			cfg := decode(t, original)
			if tt.stale {
				original = strings.Replace(original, "enabled: true", "enabled: false", 1)
			}
			path := filepath.Join(store.Dir, cfg.Job.Label+".yaml")
			if err := os.WriteFile(path, []byte(original), 0o600); err != nil {
				t.Fatal(err)
			}
			calls := 0
			err := store.Delete(cfg, func(current Config) error {
				calls++
				if tt.stale || !sameConfig(current, cfg) {
					t.Fatalf("retire got unexpected config: %+v", current)
				}
				data, err := os.ReadFile(path)
				if err != nil || string(data) != original {
					t.Fatalf("YAML changed before retirement: %q, %v", data, err)
				}
				return tt.err
			})
			if tt.stale {
				if err == nil || calls != 0 {
					t.Fatalf("stale delete got %v with %d retire calls", err, calls)
				}
			} else if !errors.Is(err, tt.err) || calls != 1 {
				t.Fatalf("delete got %v with %d retire calls, want %v and one call", err, calls, tt.err)
			}
			data, err := os.ReadFile(path)
			if tt.stale || tt.err != nil {
				if err != nil || string(data) != original {
					t.Fatalf("YAML changed after rejected deletion: %q, %v", data, err)
				}
			} else if !errors.Is(err, fs.ErrNotExist) {
				t.Fatalf("YAML still present after deletion: %v", err)
			}
		})
	}
}

func TestStoreRejectsChangedYAMLSnapshotBeforeRetirement(t *testing.T) {
	for _, operation := range []string{"delete", "rename", "scope"} {
		for _, change := range []string{"replace", "comment"} {
			t.Run(operation+"/"+change, func(t *testing.T) {
				store := existingStore(t)
				cfg := decode(t, exampleJob)
				if err := store.Save(cfg, true); err != nil {
					t.Fatal(err)
				}
				path := filepath.Join(store.Dir, cfg.Job.Label+".yaml")
				f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
				if err != nil {
					t.Fatal(err)
				}
				if _, err := f.WriteString("# original\n"); err != nil {
					t.Fatal(err)
				}
				if err := f.Close(); err != nil {
					t.Fatal(err)
				}
				list, err := store.List()
				if err != nil || len(list) != 1 {
					t.Fatalf("loading snapshot: %v", err)
				}
				old := list[0]
				info, err := os.Stat(path)
				if err != nil {
					t.Fatal(err)
				}
				data, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				if change == "replace" {
					tmp := filepath.Join(store.Dir, "replacement")
					if err := os.WriteFile(tmp, data, 0o600); err != nil {
						t.Fatal(err)
					}
					if err := os.Rename(tmp, path); err != nil {
						t.Fatal(err)
					}
				} else {
					data = []byte(strings.Replace(string(data), "# original\n", "# modified\n", 1))
					if err := os.WriteFile(path, data, 0o600); err != nil {
						t.Fatal(err)
					}
					if err := os.Chtimes(path, info.ModTime(), info.ModTime()); err != nil {
						t.Fatal(err)
					}
				}
				retire := func(Config) error {
					t.Fatal("retired a job with a stale YAML snapshot")
					return nil
				}
				target := old
				switch operation {
				case "delete":
					err = store.Delete(old, retire)
				case "rename":
					target.Job.Label = "com.example.renamed"
					err = store.Move(target, old, retire)
				case "scope":
					target.Scope = UserAgent
					target.Job.UserName, target.Job.GroupName = "", ""
					err = store.Move(target, old, retire)
				}
				if err == nil {
					t.Fatal("accepted a changed YAML snapshot")
				}
				got, readErr := os.ReadFile(path)
				if readErr != nil || string(got) != string(data) {
					t.Fatalf("changed YAML was not preserved: %v", readErr)
				}
			})
		}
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
	if !sameConfigs(list, []Config{cfg}) {
		t.Fatalf("valid job lost: %+v", list)
	}
}
