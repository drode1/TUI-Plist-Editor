package launchd

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/drode1/TUI-Plist-Editor/internal/job"
	"github.com/drode1/TUI-Plist-Editor/internal/locale"
)

const maxPlistSize = 8 << 20

type Manager struct {
	home         string
	uid          int
	globalAgents string
	daemons      string
	stagingDir   string
	run          commandRunner
	rootPath     func(context.Context, string, pathKind, bool) error
	mu           sync.Mutex
}

func New(home string, uid int) *Manager {
	return &Manager{
		home:         home,
		uid:          uid,
		globalAgents: "/Library/LaunchAgents",
		daemons:      "/Library/LaunchDaemons",
		stagingDir:   "/private/tmp",
		run:          runCommand,
		rootPath:     rootGuard{acl: checkACL, lstat: os.Lstat}.check,
	}
}

func (m *Manager) Target(cfg job.Config) (string, error) {
	if err := cfg.ValidateIdentity(); err != nil {
		return "", err
	}
	var dir string
	switch cfg.Scope {
	case job.UserAgent:
		if !canonicalPath(m.home) || strings.ContainsAny(m.home, "\r\n") {
			return "", locale.Errorf("invalid home directory path: %q", "неподходящий путь домашнего каталога: %q", m.home)
		}
		if m.uid < 0 || uint64(m.uid) >= 1<<32-1 {
			return "", locale.Errorf("invalid UID: %d", "недопустимый UID: %d", m.uid)
		}
		dir = filepath.Join(m.home, "Library", "LaunchAgents")
	case job.GlobalAgent:
		dir = m.globalAgents
	case job.Daemon:
		dir = m.daemons
	}
	return filepath.Join(dir, cfg.Job.Label+".plist"), nil
}

// Preview renders the same plist as Apply without installing any files.
func (m *Manager) Preview(cfg job.Config) ([]byte, error) {
	target, err := m.Target(cfg)
	if err != nil {
		return nil, err
	}
	return job.Plist(cfg, m.uid, m.launcher(cfg, target).path)
}

func (m *Manager) Apply(ctx context.Context, cfg job.Config, enable bool) error {
	if runtime.GOOS != "darwin" {
		return locale.Errorf("launchd operations are only available on macOS", "операции launchd доступны только в macOS")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.apply(ctx, cfg, enable)
}

func (m *Manager) apply(ctx context.Context, cfg job.Config, enable bool) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	target, err := m.Target(cfg)
	if err != nil {
		return err
	}
	launcher := m.launcher(cfg, target)
	var data []byte
	if enable {
		data, err = job.Plist(cfg, m.uid, launcher.path)
		if err != nil {
			return err
		}
		if len(data) > maxPlistSize {
			return locale.Errorf("generated plist exceeds 8 MiB", "сгенерированный plist превышает 8 МиБ")
		}
		switch cfg.Scope {
		case job.Daemon:
			if err := m.checkDaemon(ctx, cfg.Job); err != nil {
				return err
			}
		case job.GlobalAgent:
			// The agent executes in the GUI session of every logged-in
			// user, so only root must be able to change its program.
			if err := m.checkProgram(ctx, cfg.Job.ProgramArguments[0]); err != nil {
				return err
			}
		}
	}
	if err := m.checkDestination(ctx, cfg.Scope, target); err != nil {
		return err
	}
	current, err := m.inspect(cfg, target)
	if err != nil {
		return err
	}
	domains, err := m.domains(ctx, cfg.Scope)
	if err != nil {
		return err
	}
	for _, domain := range domains {
		if _, err := m.loaded(ctx, cfg, domain, target, current != nil); err != nil {
			return err
		}
	}

	var stage string
	if enable {
		stage, err = m.stage(ctx, data)
		if err != nil {
			return err
		}
		defer os.RemoveAll(filepath.Dir(stage))
		if launcher.path != "" {
			if err := m.installLauncher(ctx, cfg.Scope, launcher, stage); err != nil {
				return err
			}
		}
	}

	var before os.FileInfo
	if current != nil {
		before = current.info
		// Re-check ownership at mutation time, including services that may have just loaded.
		for i, domain := range domains {
			if err := unchanged(target, before); err != nil {
				return locale.Errorf("unloading stopped after processing %d of %d domains: %s", "выгрузка остановлена после обработки %d из %d доменов: %s", i, len(domains), err)
			}
			if err := m.bootout(ctx, cfg, domain, target); err != nil {
				return locale.Errorf("processed %d of %d domains, plist was not changed: %s", "обработано %d из %d доменов, plist не изменён: %s", i, len(domains), err)
			}
		}
	}
	if err := unchanged(target, before); err != nil {
		return locale.Errorf("plist was not changed by the application after processing domains: %s", "plist не изменён приложением после обработки доменов: %s", err)
	}
	if !enable {
		if current != nil {
			if err := m.remove(ctx, cfg.Scope, target); err != nil {
				return locale.Errorf("job unloaded from checked domains, plist removal was not confirmed: %s", "задание выгружено из проверенных доменов, удаление plist не подтверждено: %s", err)
			}
		}
		return m.pruneLaunchers(ctx, cfg.Scope, launcher, "")
	}

	if current == nil || !bytes.Equal(data, current.data) {
		if err := m.install(ctx, cfg.Scope, target, stage, data, before, false); err != nil {
			if current == nil {
				return m.freshFailure(ctx, cfg, target, domains, data, err)
			}
			return locale.Errorf("job unloaded from checked domains, plist replacement was not confirmed: %s", "задание выгружено из проверенных доменов, замена plist не подтверждена: %s", err)
		}
	}
	for i, domain := range domains {
		if err := m.bootstrap(ctx, cfg.Scope, domain, target); err != nil {
			if current == nil {
				return m.freshFailure(ctx, cfg, target, domains, data, err)
			}
			return locale.Errorf("new plist installed and may load automatically. Processed %d of %d domains, apply again: %s", "новый plist установлен и может загрузиться автоматически. Обработано %d из %d доменов, повторите применение: %s", i, len(domains), err)
		}
	}
	return m.pruneLaunchers(ctx, cfg.Scope, launcher, launcher.path)
}

func (m *Manager) checkDestination(ctx context.Context, scope job.Scope, target string) error {
	if scope == job.UserAgent {
		return m.userDirectories(false)
	}
	return m.rootPath(ctx, target, regular, true)
}

func (m *Manager) checkDaemon(ctx context.Context, j job.Job) error {
	if err := m.checkProgram(ctx, j.ProgramArguments[0]); err != nil {
		return err
	}
	if j.WorkingDirectory != "" {
		if err := m.rootPath(ctx, j.WorkingDirectory, directory, false); err != nil {
			return locale.Errorf("WorkingDirectory: %s", "WorkingDirectory: %s", err)
		}
	}
	for _, output := range [...]struct{ name, path string }{
		{"StandardOutPath", j.StandardOutPath},
		{"StandardErrorPath", j.StandardErrorPath},
	} {
		if output.path != "" {
			if err := m.rootPath(ctx, output.path, outputFile, true); err != nil {
				return locale.Errorf("%s: %s", "%s: %s", output.name, err)
			}
		}
	}
	// Trigger paths decide when the privileged daemon starts, so an
	// unprivileged user must not be able to change them.
	for _, trigger := range [...]struct {
		name  string
		paths []string
	}{{"WatchPaths", j.WatchPaths}, {"QueueDirectories", j.QueueDirectories}} {
		for i, path := range trigger.paths {
			if err := m.rootPath(ctx, path, fileOrDirectory, true); err != nil {
				return locale.Errorf("%s[%d]: %s", "%s[%d]: %s", trigger.name, i, err)
			}
		}
	}
	if j.KeepAlive != nil && j.KeepAlive.Conditions != nil {
		for path := range j.KeepAlive.Conditions.PathState {
			if err := m.rootPath(ctx, path, fileOrDirectory, true); err != nil {
				return locale.Errorf("KeepAlive.PathState[%q]: %s", "KeepAlive.PathState[%q]: %s", path, err)
			}
		}
	}
	return nil
}

// checkProgram verifies the executable that an installed plist will run.
func (m *Manager) checkProgram(ctx context.Context, path string) error {
	if err := m.rootPath(ctx, path, executable, false); err != nil {
		return locale.Errorf("ProgramArguments[0]: %s", "ProgramArguments[0]: %s", err)
	}
	return nil
}

type installedPlist struct {
	info os.FileInfo
	data []byte
}

func (m *Manager) inspect(cfg job.Config, target string) (*installedPlist, error) {
	info, err := os.Lstat(target)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, filesystemError("checking plist", "проверка plist", target, err)
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0022 != 0 {
		return nil, locale.Errorf("cannot change plist with unsafe type or permissions: %q", "нельзя изменить plist с небезопасным типом или правами: %q", target)
	}
	if cfg.Scope == job.UserAgent && !hasOwner(info, uint32(m.uid)) {
		return nil, locale.Errorf("plist belongs to another user: %q", "plist принадлежит другому пользователю: %q", target)
	}
	if info.Size() > maxPlistSize {
		return nil, locale.Errorf("plist is too large for ownership verification: %q", "слишком большой plist для проверки принадлежности: %q", target)
	}
	f, err := os.OpenFile(target, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, filesystemError("opening plist", "открытие plist", target, err)
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil {
		return nil, filesystemError("checking open plist", "проверка открытого plist", target, err)
	}
	if !sameSnapshot(info, opened) {
		return nil, locale.Errorf("plist changed during verification: %q", "plist изменился во время проверки: %q", target)
	}
	data, err := io.ReadAll(io.LimitReader(f, maxPlistSize+1))
	if err != nil {
		return nil, filesystemError("reading plist", "чтение plist", target, err)
	}
	if len(data) > maxPlistSize || !job.OwnsPlist(data, cfg, m.uid) {
		return nil, locale.Errorf("plist does not belong to the application: %q", "plist не принадлежит приложению: %q", target)
	}
	return &installedPlist{info: info, data: data}, nil
}

func unchanged(path string, before os.FileInfo) error {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) && before == nil {
		return nil
	}
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return filesystemError("rechecking plist", "повторная проверка plist", path, err)
	}
	if before == nil || info == nil || !sameSnapshot(before, info) {
		return locale.Errorf("plist changed after verification: %q", "plist изменился после проверки: %q", path)
	}
	return nil
}

func sameSnapshot(a, b os.FileInfo) bool {
	return os.SameFile(a, b) && a.Mode() == b.Mode() && a.Size() == b.Size() && a.ModTime().Equal(b.ModTime()) && a.Sys().(*syscall.Stat_t).Uid == b.Sys().(*syscall.Stat_t).Uid
}

func (m *Manager) userDirectories(create bool) error {
	library := filepath.Join(m.home, "Library")
	for i, path := range [...]string{m.home, library, filepath.Join(library, "LaunchAgents")} {
		info, err := os.Lstat(path)
		if i > 0 && errors.Is(err, os.ErrNotExist) {
			if !create {
				return nil
			}
			if err := os.Mkdir(path, 0700); err != nil && !errors.Is(err, os.ErrExist) {
				return filesystemError("creating directory", "создание каталога", path, err)
			}
			info, err = os.Lstat(path)
		}
		if err != nil {
			return filesystemError("checking directory", "проверка каталога", path, err)
		}
		if !info.IsDir() || !hasOwner(info, uint32(m.uid)) || info.Mode().Perm()&0022 != 0 {
			return locale.Errorf("directory must belong to the user and deny group and other write access: %q", "каталог должен принадлежать пользователю и запрещать запись группе и другим: %q", path)
		}
	}
	return nil
}

func (m *Manager) stage(ctx context.Context, data []byte) (string, error) {
	dir, err := os.MkdirTemp(m.stagingDir, "tui-plist-editor-")
	if err != nil {
		return "", filesystemError("creating temporary directory", "создание временного каталога", m.stagingDir, err)
	}
	path := filepath.Join(dir, "job.plist")
	if err := os.WriteFile(path, data, 0600); err != nil {
		os.RemoveAll(dir)
		return "", filesystemError("writing temporary plist", "запись временного plist", path, err)
	}
	if _, err := m.run(ctx, false, "/usr/bin/plutil", "-lint", "--", path); err != nil {
		os.RemoveAll(dir)
		return "", locale.Errorf("plutil did not confirm plist validity: %s", "plutil не подтвердил корректность plist: %s", err)
	}
	return path, nil
}

func (m *Manager) install(ctx context.Context, scope job.Scope, target, stage string, data []byte, before os.FileInfo, runnable bool) error {
	if scope != job.UserAgent {
		mode := "0644"
		if runnable {
			mode = "0755"
		}
		if err := unchanged(target, before); err != nil {
			return err
		}
		if _, err := m.systemCommand(ctx, scope, false, "/usr/bin/install", "-S", "-o", "root", "-g", "wheel", "-m", mode, stage, target); err != nil {
			return locale.Errorf("installing file %q: %s", "установка файла %q: %s", target, err)
		}
		return nil
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := m.userDirectories(true); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(target), ".tui-plist-editor-")
	if err != nil {
		return filesystemError("preparing file installation", "подготовка к установке файла", target, err)
	}
	defer os.Remove(f.Name())
	_, writeErr := f.Write(data)
	if writeErr == nil && runnable {
		writeErr = f.Chmod(0700)
	}
	if err := errors.Join(writeErr, f.Close()); err != nil {
		return filesystemError("writing file", "запись файла", target, err)
	}
	if err := unchanged(target, before); err != nil {
		return err
	}
	if err := os.Rename(f.Name(), target); err != nil {
		return filesystemError("installing file", "установка файла", target, err)
	}
	return nil
}

func (m *Manager) remove(ctx context.Context, scope job.Scope, target string) error {
	if scope == job.UserAgent {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := os.Remove(target); err != nil {
			return filesystemError("removing file", "удаление файла", target, err)
		}
		return nil
	}
	if _, err := m.systemCommand(ctx, scope, false, "/bin/rm", target); err != nil {
		return locale.Errorf("removing file %q: %s", "удаление файла %q: %s", target, err)
	}
	return nil
}

func (m *Manager) freshFailure(ctx context.Context, cfg job.Config, target string, domains []string, data []byte, cause error) error {
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
	defer cancel()
	if err := m.undoFresh(cleanup, cfg, target, domains, data); err != nil {
		return errors.Join(cause, locale.Errorf("rollback of the new installation was not completed, automatic loading is possible. Apply again or disable the job: %s", "откат новой установки не завершён, возможна автоматическая загрузка. Повторите применение или отключите задание: %s", err))
	}
	return locale.Errorf("new installation rolled back: %s", "новая установка отменена: %s", cause)
}

func (m *Manager) undoFresh(ctx context.Context, cfg job.Config, target string, domains []string, data []byte) error {
	if err := m.checkDestination(ctx, cfg.Scope, target); err != nil {
		return err
	}
	current, err := m.inspect(cfg, target)
	if err != nil {
		return err
	}
	if current == nil {
		for _, domain := range domains {
			if _, err := m.loaded(ctx, cfg, domain, target, false); err != nil {
				return err
			}
		}
		return m.pruneLaunchers(ctx, cfg.Scope, m.launcher(cfg, target), "")
	}
	if !bytes.Equal(current.data, data) {
		return locale.Errorf("plist changed during application: %q", "plist изменился во время применения: %q", target)
	}
	var failures []error
	for _, domain := range domains {
		if err := unchanged(target, current.info); err != nil {
			return errors.Join(append(failures, err)...)
		}
		if err := m.bootout(ctx, cfg, domain, target); err != nil {
			failures = append(failures, err)
		}
	}
	// Keep the marker when an unload is unconfirmed, so the next attempt can still prove ownership.
	if err := errors.Join(failures...); err != nil {
		return err
	}
	if err := unchanged(target, current.info); err != nil {
		return err
	}
	if err := m.remove(ctx, cfg.Scope, target); err != nil {
		return err
	}
	return m.pruneLaunchers(ctx, cfg.Scope, m.launcher(cfg, target), "")
}

func filesystemError(en, ru, path string, err error) error {
	var pathErr *os.PathError
	var linkErr *os.LinkError
	switch {
	case errors.As(err, &pathErr):
		err = pathErr.Err
	case errors.As(err, &linkErr):
		err = linkErr.Err
	}
	return locale.Errorf(en+" %q: %s", ru+" %q: %s", path, err)
}
