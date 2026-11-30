package launchd

import (
	"bytes"
	"encoding/json"
	"encoding/xml"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"testing"

	"github.com/drode1/TUI-Plist-Editor/internal/job"
)

func TestTwoNamedPythonJobs(t *testing.T) {
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 is unavailable")
	}
	m, _, cfg, _ := newFixture(t, job.UserAgent)
	want := []string{"two words", "", "$(printf wrong); * ' \"", "строка\nстрока", "-n"}
	cfg.Job.ProgramArguments = append([]string{python, "-c", "import json, sys; print(json.dumps(sys.argv[1:]))"}, want...)
	jobs := []job.Config{cfg, cfg}
	jobs[0].Job.DisplayName = "Резервная копия & фото"
	jobs[1].Job.Label = "net.example.check"
	jobs[1].Job.DisplayName = "Photo Check"
	for _, cfg := range jobs {
		target, err := m.Target(cfg)
		if err != nil {
			t.Fatal(err)
		}
		preview, err := m.Preview(cfg)
		if err != nil {
			t.Fatal(err)
		}
		assertMissing(t, target)
		assertMissing(t, m.launcher(cfg, target).dir)
		if err := m.apply(t.Context(), cfg, true); err != nil {
			t.Fatal(err)
		}
		installed := readForTest(t, target)
		if !bytes.Equal(installed, preview) {
			t.Fatal("the installed plist differs from the preview")
		}
		args := plistArguments(t, installed)
		if filepath.Base(args[0]) != cfg.Job.DisplayName || !slices.Equal(args[1:], cfg.Job.ProgramArguments) {
			t.Fatalf("plist argv = %q; want named launcher followed by %q", args, cfg.Job.ProgramArguments)
		}
		out, err := exec.CommandContext(t.Context(), args[0], args[1:]...).CombinedOutput()
		if err != nil {
			t.Fatalf("named launcher failed: %v: %s", err, out)
		}
		var got []string
		if err := json.Unmarshal(out, &got); err != nil || !slices.Equal(got, want) {
			t.Fatalf("python received %q, want %q: %v: %s", got, want, err, out)
		}
	}
}

func TestRenameAndClearDisplayName(t *testing.T) {
	m, f, cfg, target := newFixture(t, job.UserAgent)
	domain := "gui/" + strconv.Itoa(m.uid)
	f.active[domain] = true
	apply := func() string {
		t.Helper()
		if err := m.apply(t.Context(), cfg, true); err != nil {
			t.Fatal(err)
		}
		return plistArguments(t, readForTest(t, target))[0]
	}
	cfg.Job.DisplayName = "Before"
	before := apply()
	assertMode(t, before, 0700)
	cfg.Job.DisplayName = "After"
	after := apply()
	assertMissing(t, before)
	assertMode(t, after, 0700)
	cfg.Job.DisplayName = ""
	if got := apply(); got != cfg.Job.ProgramArguments[0] {
		t.Fatalf("after clearing DisplayName, executable = %q, want %q", got, cfg.Job.ProgramArguments[0])
	}
	assertMissing(t, filepath.Dir(after))
	if f.loaded[domain+"/"+testLabel] != target {
		t.Fatal("the original service identity was lost")
	}
}

func TestNamedLauncherConflictKeepsExistingJob(t *testing.T) {
	m, f, cfg, target := newFixture(t, job.UserAgent)
	domain := "gui/" + strconv.Itoa(m.uid)
	f.active[domain] = true
	if err := m.apply(t.Context(), cfg, true); err != nil {
		t.Fatal(err)
	}
	f.mutations = nil
	original := readForTest(t, target)
	cfg.Job.DisplayName = "Occupied"
	s := m.launcher(cfg, target)
	if err := os.Mkdir(s.dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, s.path); err != nil {
		t.Fatal(err)
	}
	if err := m.apply(t.Context(), cfg, true); err == nil {
		t.Fatal("apply accepted a foreign launcher")
	}
	if !bytes.Equal(readForTest(t, target), original) || f.loaded[domain+"/"+testLabel] != target {
		t.Fatal("the conflict modified the original job")
	}
	assertMutations(t, f)
	if err := m.apply(t.Context(), cfg, false); err != nil {
		t.Fatal(err)
	}
	if got, err := os.Readlink(s.path); got != target || err != nil {
		t.Fatalf("disable changed the foreign symlink: %q, %v", got, err)
	}
}

func TestDaemonLauncherPrivilegeAndCleanup(t *testing.T) {
	m, f, cfg, target := newFixture(t, job.Daemon)
	cfg.Job.DisplayName = "Maintenance"
	if err := m.apply(t.Context(), cfg, true); err != nil {
		t.Fatal(err)
	}
	args := plistArguments(t, readForTest(t, target))
	assertMode(t, args[0], 0755)
	assertMutations(t, f, "mkdir", "install launcher", "install", "bootstrap system")
	if !slices.Contains(f.checks, pathCheck{cfg.Job.ProgramArguments[0], executable, false}) ||
		!slices.Contains(f.checks, pathCheck{args[0], executable, false}) {
		t.Fatal("both the launcher and the original executable must pass the root path guard")
	}
	f.mutations = nil
	// Disable can use an edited YAML whose name no longer matches the installed launcher.
	cfg.Job.DisplayName = "Different Name"
	if err := m.apply(t.Context(), cfg, false); err != nil {
		t.Fatal(err)
	}
	assertMutations(t, f, "bootout system/"+testLabel, "rm", "rm", "rmdir")
	assertMissing(t, target)
	assertMissing(t, filepath.Dir(args[0]))
}

func TestFreshBootstrapRollbackRemovesNamedLauncher(t *testing.T) {
	m, f, cfg, target := newFixture(t, job.UserAgent)
	domain := "gui/" + strconv.Itoa(m.uid)
	f.active[domain] = true
	f.bootstrapErr[domain] = commandExit(5)
	cfg.Job.DisplayName = "New Name"
	if err := m.apply(t.Context(), cfg, true); !errors.Is(err, commandExit(5)) {
		t.Fatalf("apply error = %v", err)
	}
	args := plistArguments(t, f.bootstrapPlists[0])
	assertMissing(t, target)
	assertMissing(t, filepath.Dir(args[0]))
}

func plistArguments(t *testing.T, data []byte) []string {
	t.Helper()
	var plist struct {
		Args []string `xml:"dict>array>string"`
	}
	if err := xml.Unmarshal(data, &plist); err != nil || len(plist.Args) == 0 {
		t.Fatalf("plist argv = %q, error = %v", plist.Args, err)
	}
	return plist.Args
}
