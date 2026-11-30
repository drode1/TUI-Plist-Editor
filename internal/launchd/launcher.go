package launchd

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"syscall"

	"github.com/drode1/TUI-Plist-Editor/internal/job"
	"github.com/drode1/TUI-Plist-Editor/internal/locale"
)

type launcherSpec struct {
	dir, path, script string
}

func (m *Manager) launcher(cfg job.Config, target string) launcherSpec {
	// Each installation has its own namespace, even when display names collide.
	dir := filepath.Join(filepath.Dir(target), fmt.Sprintf(".tui-plist-editor-%d-%x", m.uid, sha256.Sum256([]byte(cfg.Job.Label))))
	s := launcherSpec{
		dir:    dir,
		script: fmt.Sprintf("#!/bin/sh\n# tui-plist-editor:%d:%s:%s\nexec \"$@\"\n", m.uid, cfg.Scope, cfg.Job.Label),
	}
	if cfg.Job.DisplayName != "" {
		s.path = filepath.Join(dir, cfg.Job.DisplayName)
	}
	return s
}

func (m *Manager) launcherDirectory(ctx context.Context, scope job.Scope, path string) (bool, error) {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, filesystemError("checking launcher directory", "проверка каталога запуска", path, err)
	}
	if scope != job.UserAgent {
		err := m.rootPath(ctx, path, directory, false)
		return err == nil, err
	}
	if !info.IsDir() || !hasOwner(info, uint32(m.uid)) || info.Mode().Perm()&0022 != 0 {
		return false, locale.Errorf("unsafe launcher directory: %q", "небезопасный каталог запуска: %q", path)
	}
	return true, nil
}

func (m *Manager) installLauncher(ctx context.Context, scope job.Scope, s launcherSpec, plistStage string) error {
	present, err := m.launcherDirectory(ctx, scope, s.dir)
	if err != nil {
		return err
	}
	if !present {
		if scope == job.UserAgent {
			if err := m.userDirectories(true); err != nil {
				return err
			}
			err = os.Mkdir(s.dir, 0700)
		} else {
			_, err = m.systemCommand(ctx, scope, false, "/bin/mkdir", "-m", "0755", s.dir)
		}
		if err != nil {
			return filesystemError("creating launcher directory", "создание каталога запуска", s.dir, err)
		}
		if present, err = m.launcherDirectory(ctx, scope, s.dir); err != nil {
			return err
		}
		if !present {
			return filesystemError("checking launcher directory", "проверка каталога запуска", s.dir, os.ErrNotExist)
		}
	}
	info, owned, err := m.inspectLauncher(ctx, scope, s.path, s.script)
	if err != nil || owned {
		return err
	}
	if info != nil {
		return locale.Errorf("launcher path is occupied by a file not managed by the editor: %q", "путь запуска занят файлом, который не принадлежит редактору: %q", s.path)
	}

	stage := filepath.Join(filepath.Dir(plistStage), "launcher")
	data := []byte(s.script)
	if scope != job.UserAgent {
		if err := os.WriteFile(stage, data, 0600); err != nil {
			return filesystemError("writing temporary launcher", "запись временного скрипта запуска", stage, err)
		}
	}
	if err := m.install(ctx, scope, s.path, stage, data, nil, true); err != nil {
		return err
	}
	_, owned, err = m.inspectLauncher(ctx, scope, s.path, s.script)
	if err != nil {
		return err
	}
	if !owned {
		return locale.Errorf("launcher installation could not be verified: %q", "не удалось проверить установленный скрипт запуска: %q", s.path)
	}
	return nil
}

func (m *Manager) inspectLauncher(ctx context.Context, scope job.Scope, path, script string) (os.FileInfo, bool, error) {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, filesystemError("checking launcher", "проверка скрипта запуска", path, err)
	}
	mode := os.FileMode(0755)
	if scope == job.UserAgent {
		mode = 0700
	}
	if info.Mode() != mode || info.Size() != int64(len(script)) {
		return info, false, nil
	}
	if scope == job.UserAgent && !hasOwner(info, uint32(m.uid)) {
		return info, false, nil
	}
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, false, filesystemError("opening launcher", "открытие скрипта запуска", path, err)
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil {
		return nil, false, filesystemError("checking open launcher", "проверка открытого скрипта запуска", path, err)
	}
	if !sameSnapshot(info, opened) {
		return nil, false, locale.Errorf("launcher changed during verification: %q", "скрипт запуска изменился во время проверки: %q", path)
	}
	data, err := io.ReadAll(io.LimitReader(f, int64(len(script)+1)))
	if err != nil {
		return nil, false, filesystemError("reading launcher", "чтение скрипта запуска", path, err)
	}
	if string(data) != script {
		return info, false, nil
	}
	if scope != job.UserAgent {
		if err := m.rootPath(ctx, path, executable, false); err != nil {
			return nil, false, err
		}
	}
	return info, true, nil
}

// Prune only after the old job can no longer launch from these paths.
func (m *Manager) pruneLaunchers(ctx context.Context, scope job.Scope, s launcherSpec, keep string) error {
	present, err := m.launcherDirectory(ctx, scope, s.dir)
	if err != nil || !present {
		return err
	}
	var kept os.FileInfo
	if keep != "" {
		kept, err = os.Lstat(keep)
		if err != nil {
			return filesystemError("checking active launcher", "проверка действующего скрипта запуска", keep, err)
		}
	}
	entries, err := os.ReadDir(s.dir)
	if err != nil {
		return filesystemError("listing launchers", "чтение каталога запуска", s.dir, err)
	}
	remaining := len(entries)
	for _, entry := range entries {
		path := filepath.Join(s.dir, entry.Name())
		if path == keep {
			continue
		}
		info, owned, err := m.inspectLauncher(ctx, scope, path, s.script)
		if err != nil {
			return err
		}
		// Case-insensitive or normalization-insensitive filesystems may
		// list a different spelling for the same active file.
		if !owned || (kept != nil && os.SameFile(kept, info)) {
			continue
		}
		if err := unchanged(path, info); err != nil {
			return err
		}
		if err := m.remove(ctx, scope, path); err != nil {
			return err
		}
		remaining--
	}
	if keep == "" && remaining == 0 {
		if err := ctx.Err(); err != nil {
			return err
		}
		if scope == job.UserAgent {
			err = os.Remove(s.dir)
		} else {
			_, err = m.systemCommand(ctx, scope, false, "/bin/rmdir", s.dir)
		}
		if err != nil {
			return filesystemError("removing launcher directory", "удаление каталога запуска", s.dir, err)
		}
	}
	return nil
}
