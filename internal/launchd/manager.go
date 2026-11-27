package launchd

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"

	"git.eremezov.ru/e.remezov/tui-plist-editor/internal/job"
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
			return "", fmt.Errorf("неподходящий путь домашнего каталога: %q", m.home)
		}
		if m.uid < 0 || uint64(m.uid) >= 1<<32-1 {
			return "", fmt.Errorf("недопустимый UID: %d", m.uid)
		}
		dir = filepath.Join(m.home, "Library", "LaunchAgents")
	case job.GlobalAgent:
		dir = m.globalAgents
	case job.Daemon:
		dir = m.daemons
	}
	return filepath.Join(dir, cfg.Job.Label+".plist"), nil
}

func (m *Manager) Apply(ctx context.Context, cfg job.Config, enable bool) error {
	if runtime.GOOS != "darwin" {
		return errors.New("операции launchd доступны только в macOS")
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
	var data []byte
	if enable {
		data, err = job.Plist(cfg, m.uid)
		if err != nil {
			return err
		}
		if len(data) > maxPlistSize {
			return errors.New("сгенерированный plist превышает 8 МиБ")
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
	}

	var before os.FileInfo
	if current != nil {
		before = current.info
		// Re-check ownership at mutation time, including services that may have just loaded.
		for i, domain := range domains {
			if err := unchanged(target, before); err != nil {
				return fmt.Errorf("выгрузка остановлена после обработки %d из %d доменов: %w", i, len(domains), err)
			}
			if err := m.bootout(ctx, cfg, domain, target); err != nil {
				return fmt.Errorf("обработано %d из %d доменов, plist не изменён: %w", i, len(domains), err)
			}
		}
	}
	if err := unchanged(target, before); err != nil {
		return fmt.Errorf("plist не изменён приложением после обработки доменов: %w", err)
	}
	if !enable {
		if current == nil {
			return nil
		}
		if err := m.remove(ctx, cfg.Scope, target); err != nil {
			return fmt.Errorf("задание выгружено из проверенных доменов, удаление plist не подтверждено: %w", err)
		}
		return nil
	}

	if current == nil || !bytes.Equal(data, current.data) {
		if err := m.install(ctx, cfg.Scope, target, stage, data, before); err != nil {
			if current == nil {
				return m.freshFailure(ctx, cfg, target, domains, data, err)
			}
			return fmt.Errorf("задание выгружено из проверенных доменов, замена plist не подтверждена: %w", err)
		}
	}
	for i, domain := range domains {
		if err := m.bootstrap(ctx, cfg.Scope, domain, target); err != nil {
			if current == nil {
				return m.freshFailure(ctx, cfg, target, domains, data, err)
			}
			return fmt.Errorf("новый plist установлен и может загрузиться автоматически. Обработано %d из %d доменов, повторите применение: %w", i, len(domains), err)
		}
	}
	return nil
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
			return fmt.Errorf("WorkingDirectory: %w", err)
		}
	}
	for _, output := range [...]struct{ name, path string }{
		{"StandardOutPath", j.StandardOutPath},
		{"StandardErrorPath", j.StandardErrorPath},
	} {
		if output.path != "" {
			if err := m.rootPath(ctx, output.path, outputFile, true); err != nil {
				return fmt.Errorf("%s: %w", output.name, err)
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
				return fmt.Errorf("%s[%d]: %w", trigger.name, i, err)
			}
		}
	}
	if j.KeepAlive != nil && j.KeepAlive.Conditions != nil {
		for path := range j.KeepAlive.Conditions.PathState {
			if err := m.rootPath(ctx, path, fileOrDirectory, true); err != nil {
				return fmt.Errorf("KeepAlive.PathState[%q]: %w", path, err)
			}
		}
	}
	return nil
}

// checkProgram verifies the executable that an installed plist will run.
func (m *Manager) checkProgram(ctx context.Context, path string) error {
	if err := m.rootPath(ctx, path, executable, false); err != nil {
		return fmt.Errorf("ProgramArguments[0]: %w", err)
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
		return nil, filesystemError("проверка plist", target, err)
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0022 != 0 {
		return nil, fmt.Errorf("нельзя изменить plist с небезопасным типом или правами: %q", target)
	}
	if cfg.Scope == job.UserAgent && !hasOwner(info, uint32(m.uid)) {
		return nil, fmt.Errorf("plist принадлежит другому пользователю: %q", target)
	}
	if info.Size() > maxPlistSize {
		return nil, fmt.Errorf("слишком большой plist для проверки принадлежности: %q", target)
	}
	f, err := os.OpenFile(target, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, filesystemError("открытие plist", target, err)
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil {
		return nil, filesystemError("проверка открытого plist", target, err)
	}
	if !sameSnapshot(info, opened) {
		return nil, fmt.Errorf("plist изменился во время проверки: %q", target)
	}
	data, err := io.ReadAll(io.LimitReader(f, maxPlistSize+1))
	if err != nil {
		return nil, filesystemError("чтение plist", target, err)
	}
	if len(data) > maxPlistSize || !job.OwnsPlist(data, cfg, m.uid) {
		return nil, fmt.Errorf("plist не принадлежит приложению: %q", target)
	}
	return &installedPlist{info: info, data: data}, nil
}

func unchanged(path string, before os.FileInfo) error {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) && before == nil {
		return nil
	}
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return filesystemError("повторная проверка plist", path, err)
	}
	if before == nil || info == nil || !sameSnapshot(before, info) {
		return fmt.Errorf("plist изменился после проверки: %q", path)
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
				return filesystemError("создание каталога", path, err)
			}
			info, err = os.Lstat(path)
		}
		if err != nil {
			return filesystemError("проверка каталога", path, err)
		}
		if !info.IsDir() || !hasOwner(info, uint32(m.uid)) || info.Mode().Perm()&0022 != 0 {
			return fmt.Errorf("каталог должен принадлежать пользователю и запрещать запись группе и другим: %q", path)
		}
	}
	return nil
}

func (m *Manager) stage(ctx context.Context, data []byte) (string, error) {
	dir, err := os.MkdirTemp(m.stagingDir, "tui-plist-editor-")
	if err != nil {
		return "", filesystemError("создание временного каталога", m.stagingDir, err)
	}
	path := filepath.Join(dir, "job.plist")
	if err := os.WriteFile(path, data, 0600); err != nil {
		os.RemoveAll(dir)
		return "", filesystemError("запись временного plist", path, err)
	}
	if _, err := m.run(ctx, false, "/usr/bin/plutil", "-lint", "--", path); err != nil {
		os.RemoveAll(dir)
		return "", fmt.Errorf("plutil не подтвердил корректность plist: %w", err)
	}
	return path, nil
}

func (m *Manager) install(ctx context.Context, scope job.Scope, target, stage string, data []byte, before os.FileInfo) error {
	if scope != job.UserAgent {
		if _, err := m.systemCommand(ctx, scope, false, "/usr/bin/install", "-S", "-o", "root", "-g", "wheel", "-m", "0644", stage, target); err != nil {
			return fmt.Errorf("установка plist %q: %w", target, err)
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
		return filesystemError("подготовка к установке plist", target, err)
	}
	defer os.Remove(f.Name())
	_, writeErr := f.Write(data)
	if err := errors.Join(writeErr, f.Close()); err != nil {
		return filesystemError("запись plist", target, err)
	}
	if err := unchanged(target, before); err != nil {
		return err
	}
	if err := os.Rename(f.Name(), target); err != nil {
		return filesystemError("установка plist", target, err)
	}
	return nil
}

func (m *Manager) remove(ctx context.Context, scope job.Scope, target string) error {
	if scope == job.UserAgent {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := os.Remove(target); err != nil {
			return filesystemError("удаление plist", target, err)
		}
		return nil
	}
	if _, err := m.systemCommand(ctx, scope, false, "/bin/rm", target); err != nil {
		return fmt.Errorf("удаление plist %q: %w", target, err)
	}
	return nil
}

func (m *Manager) freshFailure(ctx context.Context, cfg job.Config, target string, domains []string, data []byte, cause error) error {
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
	defer cancel()
	if err := m.undoFresh(cleanup, cfg, target, domains, data); err != nil {
		return errors.Join(cause, fmt.Errorf("откат новой установки не завершён, возможна автоматическая загрузка. Повторите применение или отключите задание: %w", err))
	}
	return fmt.Errorf("новая установка отменена: %w", cause)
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
		return nil
	}
	if !bytes.Equal(current.data, data) {
		return fmt.Errorf("plist изменился во время применения: %q", target)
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
	return m.remove(ctx, cfg.Scope, target)
}

func filesystemError(operation, path string, err error) error {
	var pathErr *os.PathError
	var linkErr *os.LinkError
	switch {
	case errors.As(err, &pathErr):
		err = pathErr.Err
	case errors.As(err, &linkErr):
		err = linkErr.Err
	}
	return fmt.Errorf("%s %q: %w", operation, path, err)
}
