package launchd

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/drode1/TUI-Plist-Editor/internal/job"
)

const testLabel = "net.example.test"

func testJob(scope job.Scope) job.Config {
	return job.Config{Scope: scope, Job: job.Job{Label: testLabel, ProgramArguments: []string{"/usr/bin/true"}}}
}

func TestTarget(t *testing.T) {
	m := New("/Users/example", 501)
	for scope, root := range map[job.Scope]string{
		job.UserAgent:   "/Users/example/Library/LaunchAgents",
		job.GlobalAgent: "/Library/LaunchAgents",
		job.Daemon:      "/Library/LaunchDaemons",
	} {
		cfg := testJob(scope)
		want := filepath.Join(root, testLabel+".plist")
		if got, err := m.Target(cfg); err != nil || got != want {
			t.Fatalf("Target(%q) = %q, %v, want %q", scope, got, err, want)
		}
		cfg.Job.Label = "../../external"
		if _, err := m.Target(cfg); err == nil {
			t.Errorf("Target(%q) accepted a path as a label", scope)
		}
	}
	if _, err := New("relative", 501).Target(testJob(job.UserAgent)); err == nil {
		t.Error("accepted a relative home")
	}
	if _, err := New("/Users/example\n", 501).Target(testJob(job.UserAgent)); err == nil {
		t.Error("accepted a home that cannot be verified in launchctl output")
	}
}

type pathCheck struct {
	path         string
	kind         pathKind
	allowMissing bool
}

type fakeLaunchd struct {
	t                     *testing.T
	privileged            bool
	processes             string
	active                map[string]bool
	loaded                map[string]string
	domainErr             map[string]error
	bootstrapErr          map[string]error
	bootoutErr            map[string]error
	bootstrapLoadsOnError bool
	bootstrapCancel       context.CancelFunc
	lintErr               error
	pathErr               map[string]error
	checks                []pathCheck
	prints                []string
	mutations             []string
	bootstrapPlists       [][]byte
}

func newFixture(t *testing.T, scope job.Scope) (*Manager, *fakeLaunchd, job.Config, string) {
	t.Helper()
	home := t.TempDir()
	if err := os.Chmod(home, 0o700); err != nil {
		t.Fatal(err)
	}
	m := New(home, os.Getuid())
	f := &fakeLaunchd{
		t:            t,
		privileged:   scope != job.UserAgent,
		active:       map[string]bool{"system": true},
		loaded:       make(map[string]string),
		domainErr:    make(map[string]error),
		bootstrapErr: make(map[string]error),
		bootoutErr:   make(map[string]error),
		pathErr:      make(map[string]error),
	}
	m.stagingDir = t.TempDir()
	m.globalAgents = t.TempDir()
	m.daemons = t.TempDir()
	m.run = f.run
	m.rootPath = func(_ context.Context, path string, kind pathKind, allowMissing bool) error {
		f.checks = append(f.checks, pathCheck{path, kind, allowMissing})
		return f.pathErr[path]
	}
	cfg := testJob(scope)
	target, err := m.Target(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return m, f, cfg, target
}

func (f *fakeLaunchd) run(ctx context.Context, capture bool, command string, args ...string) ([]byte, error) {
	f.t.Helper()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	asRoot := command == sudo
	if asRoot {
		if len(args) < 2 || args[0] != "-n" {
			f.t.Fatalf("expected sudo -n, got %q %q", command, args)
		}
		command, args = args[1], args[2:]
	}
	if asRoot != (f.privileged && command != "/bin/ps" && command != "/usr/bin/plutil") {
		f.t.Fatalf("unexpected privilege for %q %q", command, args)
	}
	switch command {
	case "/bin/ps":
		if !capture || !slices.Equal(args, []string{"-axo", "ruid=,uid="}) {
			f.t.Fatalf("unexpected ps invocation: %q", args)
		}
		return []byte(f.processes), nil
	case "/usr/bin/plutil":
		if capture || len(args) != 3 || !slices.Equal(args[:2], []string{"-lint", "--"}) {
			f.t.Fatalf("unexpected plutil invocation: %q", args)
		}
		assertMode(f.t, filepath.Dir(args[2]), 0700)
		assertMode(f.t, args[2], 0600)
		return nil, f.lintErr
	case "/usr/bin/install":
		if capture || len(args) != 9 || !slices.Equal(args[:6], []string{"-S", "-o", "root", "-g", "wheel", "-m"}) {
			f.t.Fatalf("unexpected install invocation: %q", args)
		}
		switch args[6] {
		case "0644":
			f.mutations = append(f.mutations, "install")
			return nil, os.WriteFile(args[8], readForTest(f.t, args[7]), 0644)
		case "0755":
			f.mutations = append(f.mutations, "install launcher")
			return nil, os.WriteFile(args[8], readForTest(f.t, args[7]), 0755)
		default:
			f.t.Fatalf("unexpected install mode: %q", args)
			return nil, nil
		}
	case "/bin/mkdir":
		if capture || len(args) != 3 || !slices.Equal(args[:2], []string{"-m", "0755"}) {
			f.t.Fatalf("unexpected mkdir invocation: %q", args)
		}
		f.mutations = append(f.mutations, "mkdir")
		return nil, os.Mkdir(args[2], 0755)
	case "/bin/rmdir":
		if capture || len(args) != 1 {
			f.t.Fatalf("unexpected rmdir invocation: %q", args)
		}
		f.mutations = append(f.mutations, "rmdir")
		return nil, os.Remove(args[0])
	case "/bin/rm":
		if capture || len(args) != 1 {
			f.t.Fatalf("unexpected rm invocation: %q", args)
		}
		f.mutations = append(f.mutations, "rm")
		return nil, os.Remove(args[0])
	case launchctl:
		return f.launch(capture, args)
	default:
		f.t.Fatalf("unexpected command: %q %q", command, args)
		return nil, nil
	}
}

func (f *fakeLaunchd) launch(capture bool, args []string) ([]byte, error) {
	f.t.Helper()
	if len(args) < 2 {
		f.t.Fatalf("missing launchctl arguments: %q", args)
	}
	name := args[1]
	switch args[0] {
	case "print":
		if len(args) != 2 || capture != strings.HasSuffix(name, "/"+testLabel) {
			f.t.Fatalf("unexpected print invocation: %q (capture %t)", args, capture)
		}
		f.prints = append(f.prints, name)
		if !capture {
			if err := f.domainErr[name]; err != nil {
				return nil, err
			}
			if !f.active[name] {
				return nil, missingDomain
			}
			return nil, nil
		}
		if !f.active[strings.TrimSuffix(name, "/"+testLabel)] {
			return nil, missingDomain
		}
		if path, ok := f.loaded[name]; ok {
			return fmt.Appendf(nil, "%s = {\n\tactive count = 0\n\tpath = %s\n\ttype = LaunchAgent\n}\n", name, path), nil
		}
		return nil, missingService
	case "bootstrap":
		if len(args) != 3 || capture || !f.active[name] {
			f.t.Fatalf("unexpected bootstrap invocation: %q", args)
		}
		f.mutations = append(f.mutations, "bootstrap "+name)
		f.bootstrapPlists = append(f.bootstrapPlists, readForTest(f.t, args[2]))
		err := f.bootstrapErr[name]
		if err == nil || f.bootstrapLoadsOnError {
			f.loaded[name+"/"+testLabel] = args[2]
		}
		if f.bootstrapCancel != nil {
			f.bootstrapCancel()
			return nil, context.Canceled
		}
		return nil, err
	case "bootout":
		if len(args) != 2 || capture || f.loaded[name] == "" {
			f.t.Fatalf("unexpected bootout invocation: %q", args)
		}
		f.mutations = append(f.mutations, "bootout "+name)
		if err := f.bootoutErr[name]; err != nil {
			return nil, err
		}
		delete(f.loaded, name)
		return nil, nil
	default:
		f.t.Fatalf("unexpected launchctl operation: %q", args)
		return nil, nil
	}
}

func readForTest(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func assertMode(t *testing.T, path string, want os.FileMode) {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := info.Mode().Perm(); got != want {
		t.Errorf("mode of %q = %o, want %o", path, got, want)
	}
}

func assertMissing(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected %q to be missing, got %v", path, err)
	}
}

func assertMutations(t *testing.T, f *fakeLaunchd, want ...string) {
	t.Helper()
	if !slices.Equal(f.mutations, want) {
		t.Fatalf("mutations = %q, want %q", f.mutations, want)
	}
}

func TestUserApplyAndRepeatedDisable(t *testing.T) {
	m, f, cfg, target := newFixture(t, job.UserAgent)
	domain := "gui/" + strconv.Itoa(m.uid)
	service := domain + "/" + testLabel
	f.active[domain] = true
	if err := m.apply(t.Context(), cfg, true); err != nil {
		t.Fatal(err)
	}
	if !job.OwnsPlist(readForTest(t, target), cfg, m.uid) || f.loaded[service] != target {
		t.Fatal("apply did not install and load a marked plist")
	}
	assertMode(t, target, 0600)

	// Disabling can still recover an installed job if the draft no longer validates.
	cfg.Job.ProgramArguments = nil
	if err := m.apply(t.Context(), cfg, false); err != nil {
		t.Fatal(err)
	}
	if err := m.apply(t.Context(), cfg, false); err != nil {
		t.Fatal(err)
	}
	assertMutations(t, f, "bootstrap "+domain, "bootout "+service)
	assertMissing(t, target)
}

func TestGlobalAgentFindsBothKindsOfUID(t *testing.T) {
	m, f, cfg, target := newFixture(t, job.GlobalAgent)
	f.processes = " 503 0\n 0 501\n 501 503\n 505 505\n"
	f.active["gui/501"], f.active["gui/503"] = true, true
	if err := m.apply(t.Context(), cfg, true); err != nil {
		t.Fatal(err)
	}
	want := []string{"gui/0", "gui/501", "gui/503", "gui/505", "gui/501/" + testLabel, "gui/503/" + testLabel}
	if !slices.Equal(f.prints, want) {
		t.Fatalf("launchctl print targets %q, want %q", f.prints, want)
	}
	assertMutations(t, f, "install", "bootstrap gui/501", "bootstrap gui/503")
	assertMode(t, target, 0644)
}

func TestGlobalAgentWithoutGUI(t *testing.T) {
	m, f, cfg, target := newFixture(t, job.GlobalAgent)
	f.processes = "0 501\n"
	if err := m.apply(t.Context(), cfg, true); err != nil {
		t.Fatal(err)
	}
	assertMutations(t, f, "install")
	if !job.OwnsPlist(readForTest(t, target), cfg, m.uid) {
		t.Fatal("no marked plist prepared for the next login")
	}
	if err := m.apply(t.Context(), cfg, false); err != nil {
		t.Fatal(err)
	}
	assertMutations(t, f, "install", "rm")
	assertMissing(t, target)
}

func TestGlobalAgentDoesNotSilenceDomainFailure(t *testing.T) {
	m, f, cfg, target := newFixture(t, job.GlobalAgent)
	f.processes = "0 501\n"
	f.domainErr["gui/501"] = commandExit(111)
	if err := m.apply(t.Context(), cfg, true); !errors.Is(err, commandExit(111)) {
		t.Fatalf("apply error = %v", err)
	}
	assertMutations(t, f)
	assertMissing(t, target)
}

func TestGlobalAgentPreflightsEveryLoadedService(t *testing.T) {
	m, f, cfg, target := newFixture(t, job.GlobalAgent)
	f.processes = "501 502\n"
	f.active["gui/501"], f.active["gui/502"] = true, true
	data, err := job.Plist(cfg, m.uid, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(target, data, 0644); err != nil {
		t.Fatal(err)
	}
	f.loaded["gui/501/"+testLabel] = target
	f.loaded["gui/502/"+testLabel] = "/foreign/path.plist"
	for _, enable := range []bool{true, false} {
		if err := m.apply(t.Context(), cfg, enable); err == nil || !strings.Contains(err.Error(), "принадлежность") {
			t.Fatalf("apply(%t) did not reject foreign loaded service: %v", enable, err)
		}
	}
	assertMutations(t, f)
	if !bytes.Equal(readForTest(t, target), data) {
		t.Fatal("owned file changed despite a collision")
	}
}

func TestGlobalAgentPreflightsProgram(t *testing.T) {
	m, f, cfg, target := newFixture(t, job.GlobalAgent)
	f.processes = "501 501\n"
	f.active["gui/501"] = true
	f.pathErr = map[string]error{cfg.Job.ProgramArguments[0]: os.ErrPermission}
	if err := m.apply(t.Context(), cfg, true); !errors.Is(err, os.ErrPermission) {
		t.Fatalf("apply error = %v, want the program preflight failure", err)
	}
	assertMutations(t, f)
	assertMissing(t, target)
	if !slices.Equal(f.checks, []pathCheck{{cfg.Job.ProgramArguments[0], executable, false}}) {
		t.Fatalf("checked %v, want only the program preflight", f.checks)
	}
	delete(f.pathErr, cfg.Job.ProgramArguments[0])
	f.checks = nil
	if err := m.apply(t.Context(), cfg, true); err != nil {
		t.Fatal(err)
	}
	want := []pathCheck{{cfg.Job.ProgramArguments[0], executable, false}, {target, regular, true}}
	if !slices.Equal(f.checks, want) {
		t.Fatalf("checked %v, want %v", f.checks, want)
	}
	assertMutations(t, f, "install", "bootstrap gui/501")
}

func TestUnmanagedFilesAreNotChanged(t *testing.T) {
	for _, variant := range []string{"unmarked", "symlink", "writable", "wrong marker"} {
		t.Run(variant, func(t *testing.T) {
			m, f, cfg, target := newFixture(t, job.UserAgent)
			if err := os.MkdirAll(filepath.Dir(target), 0700); err != nil {
				t.Fatal(err)
			}
			data := []byte("foreign contents")
			mode := os.FileMode(0600)
			path := target
			if variant != "unmarked" {
				uid := m.uid
				if variant == "wrong marker" {
					uid++
				}
				var err error
				data, err = job.Plist(cfg, uid, "")
				if err != nil {
					t.Fatal(err)
				}
			}
			if variant == "symlink" {
				path = filepath.Join(t.TempDir(), "elsewhere.plist")
				if err := os.Symlink(path, target); err != nil {
					t.Fatal(err)
				}
			}
			if err := os.WriteFile(path, data, mode); err != nil {
				t.Fatal(err)
			}
			if variant == "writable" {
				if err := os.Chmod(path, 0620); err != nil {
					t.Fatal(err)
				}
			}
			for _, enable := range []bool{true, false} {
				if err := m.apply(t.Context(), cfg, enable); err == nil {
					t.Fatalf("apply(%t) accepted %s plist", enable, variant)
				}
			}
			assertMutations(t, f)
			if !bytes.Equal(readForTest(t, target), data) {
				t.Fatal("unmanaged file changed")
			}
			if variant == "symlink" {
				if actual, err := os.Readlink(target); err != nil || actual != path {
					t.Fatalf("symlink changed: %q, %v", actual, err)
				}
			}
		})
	}
}

func TestLoadedServiceCannotBeOwnedWithoutPlist(t *testing.T) {
	m, f, cfg, target := newFixture(t, job.UserAgent)
	domain := "gui/" + strconv.Itoa(m.uid)
	f.active[domain] = true
	f.loaded[domain+"/"+testLabel] = target
	for _, enable := range []bool{true, false} {
		if err := m.apply(t.Context(), cfg, enable); err == nil {
			t.Fatalf("apply(%t) accepted a loaded service with no marked plist", enable)
		}
	}
	assertMutations(t, f)
	assertMissing(t, target)
}

func TestLintFailureDoesNotChangeExistingJob(t *testing.T) {
	m, f, cfg, target := newFixture(t, job.Daemon)
	if err := m.apply(t.Context(), cfg, true); err != nil {
		t.Fatal(err)
	}
	f.mutations = nil
	original := readForTest(t, target)
	f.lintErr = commandExit(1)
	cfg.Job.ProgramArguments[0] = "/usr/bin/false"
	if err := m.apply(t.Context(), cfg, true); !errors.Is(err, f.lintErr) {
		t.Fatalf("apply error = %v", err)
	}
	assertMutations(t, f)
	if !bytes.Equal(readForTest(t, target), original) || f.loaded["system/"+testLabel] != target {
		t.Fatal("lint failure changed the original job")
	}
}

func TestDaemonPreflightsAllRequestedPaths(t *testing.T) {
	m, f, cfg, target := newFixture(t, job.Daemon)
	cfg.Job.WorkingDirectory = "/usr/bin"
	cfg.Job.StandardOutPath = "/private/root/out.log"
	cfg.Job.StandardErrorPath = "/private/root/error.log"
	cfg.Job.WatchPaths = []string{"/private/watch/file", "/private/watch/dir"}
	cfg.Job.QueueDirectories = []string{"/private/queue"}
	cfg.Job.KeepAlive = &job.KeepAlive{Conditions: &job.KeepAliveConditions{PathState: map[string]bool{"/private/state": true}}}
	preflight := []pathCheck{{"/usr/bin/true", executable, false}, {"/usr/bin", directory, false}, {"/private/root/out.log", outputFile, true}, {"/private/root/error.log", outputFile, true}}
	watch := []pathCheck{{"/private/watch/file", fileOrDirectory, true}, {"/private/watch/dir", fileOrDirectory, true}, {"/private/queue", fileOrDirectory, true}, {"/private/state", fileOrDirectory, true}}
	for _, tc := range []struct {
		bad  string
		want []pathCheck
	}{
		{cfg.Job.StandardErrorPath, preflight},
		{"/private/queue", slices.Concat(preflight, watch[:3])},
		{"/private/state", slices.Concat(preflight, watch)},
		{target, append(slices.Concat(preflight, watch), pathCheck{target, regular, true})},
	} {
		f.pathErr = map[string]error{tc.bad: os.ErrPermission}
		f.checks = nil
		if err := m.apply(t.Context(), cfg, true); !errors.Is(err, os.ErrPermission) {
			t.Fatalf("apply error = %v", err)
		}
		if !slices.Equal(f.checks, tc.want) {
			t.Errorf("checked %v, want %v", f.checks, tc.want)
		}
		assertMutations(t, f)
		assertMissing(t, target)
	}
}

func TestFreshPartialBootstrapRollsBackAndRetries(t *testing.T) {
	m, f, cfg, target := newFixture(t, job.GlobalAgent)
	f.processes = "501 502\n"
	f.active["gui/501"], f.active["gui/502"] = true, true
	f.bootstrapErr["gui/502"] = commandExit(5)
	f.bootstrapLoadsOnError = true
	if err := m.apply(t.Context(), cfg, true); !errors.Is(err, commandExit(5)) || !strings.Contains(err.Error(), "установка отменена") {
		t.Fatalf("apply error = %v", err)
	}
	assertMutations(t, f, "install", "bootstrap gui/501", "bootstrap gui/502", "bootout gui/501/"+testLabel, "bootout gui/502/"+testLabel, "rm")
	assertMissing(t, target)
	if len(f.loaded) != 0 {
		t.Fatalf("jobs retained after rollback: %v", f.loaded)
	}
	delete(f.bootstrapErr, "gui/502")
	if err := m.apply(t.Context(), cfg, true); err != nil {
		t.Fatal(err)
	}
	if !job.OwnsPlist(readForTest(t, target), cfg, m.uid) || len(f.loaded) != 2 {
		t.Fatal("retry did not install and load in both GUI domains")
	}
}

func TestCanceledBootstrapStillRollsBack(t *testing.T) {
	m, f, cfg, target := newFixture(t, job.UserAgent)
	domain := "gui/" + strconv.Itoa(m.uid)
	f.active[domain] = true
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	f.bootstrapCancel = cancel
	if err := m.apply(ctx, cfg, true); !errors.Is(err, context.Canceled) {
		t.Fatalf("apply error = %v", err)
	}
	assertMutations(t, f, "bootstrap "+domain, "bootout "+domain+"/"+testLabel)
	assertMissing(t, target)
}

func TestUnconfirmedRollbackKeepsMarkerForDisableRetry(t *testing.T) {
	m, f, cfg, target := newFixture(t, job.UserAgent)
	domain := "gui/" + strconv.Itoa(m.uid)
	service := domain + "/" + testLabel
	f.active[domain] = true
	f.bootstrapErr[domain] = commandExit(5)
	f.bootstrapLoadsOnError = true
	f.bootoutErr[service] = commandExit(6)
	if err := m.apply(t.Context(), cfg, true); !errors.Is(err, commandExit(5)) || !errors.Is(err, commandExit(6)) || !strings.Contains(err.Error(), "откат новой установки не завершён") {
		t.Fatalf("apply error = %v", err)
	}
	if !job.OwnsPlist(readForTest(t, target), cfg, m.uid) || f.loaded[service] != target {
		t.Fatal("lost file needed to prove ownership of a still-loaded service")
	}
	delete(f.bootoutErr, service)
	if err := m.apply(t.Context(), cfg, false); err != nil {
		t.Fatal(err)
	}
	assertMutations(t, f, "bootstrap "+domain, "bootout "+service, "bootout "+service)
	assertMissing(t, target)
}

func TestDaemonUpdateDoesNotExecuteOldVersionOnFailure(t *testing.T) {
	m, f, cfg, target := newFixture(t, job.Daemon)
	if err := m.apply(t.Context(), cfg, true); err != nil {
		t.Fatal(err)
	}
	f.mutations = nil
	f.bootstrapPlists = nil
	cfg.Job.ProgramArguments[0] = "/usr/bin/false"
	f.bootstrapErr["system"] = commandExit(5)
	if err := m.apply(t.Context(), cfg, true); !errors.Is(err, commandExit(5)) || !strings.Contains(err.Error(), "может загрузиться автоматически") {
		t.Fatalf("apply error = %v", err)
	}
	assertMutations(t, f, "bootout system/"+testLabel, "install", "bootstrap system")
	want, err := job.Plist(cfg, m.uid, "")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(want, readForTest(t, target)) || len(f.bootstrapPlists) != 1 || !bytes.Equal(want, f.bootstrapPlists[0]) {
		t.Fatal("update did not leave only the newly validated plist")
	}
	delete(f.bootstrapErr, "system")
	f.mutations = nil
	if err := m.apply(t.Context(), cfg, true); err != nil {
		t.Fatal(err)
	}
	assertMutations(t, f, "bootstrap system")
	if err := m.apply(t.Context(), cfg, false); err != nil {
		t.Fatal(err)
	}
	assertMutations(t, f, "bootstrap system", "bootout system/"+testLabel, "rm")
	assertMissing(t, target)
}

func TestPartialDisableKeepsFileForRetry(t *testing.T) {
	m, f, cfg, target := newFixture(t, job.GlobalAgent)
	f.processes = "501 502\n"
	f.active["gui/501"], f.active["gui/502"] = true, true
	if err := m.apply(t.Context(), cfg, true); err != nil {
		t.Fatal(err)
	}
	first, second := "gui/501/"+testLabel, "gui/502/"+testLabel
	f.mutations = nil
	f.bootoutErr[second] = commandExit(5)
	if err := m.apply(t.Context(), cfg, false); !errors.Is(err, commandExit(5)) {
		t.Fatalf("disable error = %v", err)
	}
	assertMutations(t, f, "bootout "+first, "bootout "+second)
	if f.loaded[first] != "" || f.loaded[second] != target || !job.OwnsPlist(readForTest(t, target), cfg, m.uid) {
		t.Fatal("partial disable did not retain the marker for retry")
	}
	delete(f.bootoutErr, second)
	f.mutations = nil
	if err := m.apply(t.Context(), cfg, false); err != nil {
		t.Fatal(err)
	}
	assertMutations(t, f, "bootout "+second, "rm")
	assertMissing(t, target)
}
