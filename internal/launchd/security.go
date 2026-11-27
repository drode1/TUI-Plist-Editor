package launchd

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

type pathKind uint8

const (
	directory pathKind = iota
	regular
	executable
	outputFile
	// fileOrDirectory is a daemon trigger path: launchd watches files and
	// directories alike, so the guard must not narrow the accepted types.
	fileOrDirectory
)

type rootGuard struct {
	acl   func(string) error
	lstat func(string) (os.FileInfo, error)
}

func canonicalPath(path string) bool {
	return filepath.IsAbs(path) && filepath.Clean(path) == path && strings.IndexByte(path, 0) < 0
}

func hasOwner(info os.FileInfo, uid uint32) bool {
	stat, ok := info.Sys().(*syscall.Stat_t)
	return ok && stat != nil && stat.Uid == uid
}

func validKind(kind pathKind, mode os.FileMode) bool {
	switch kind {
	case directory:
		return mode.IsDir()
	case fileOrDirectory:
		return mode.IsDir() || mode.IsRegular()
	default:
		return mode.IsRegular()
	}
}

func (g rootGuard) check(ctx context.Context, path string, final pathKind, allowMissing bool) error {
	if !canonicalPath(path) {
		return fmt.Errorf("требуется канонический абсолютный путь: %q", path)
	}
	for end := 1; ; {
		if err := ctx.Err(); err != nil {
			return err
		}
		component := path[:end]
		isLast := end == len(path)
		kind := directory
		if isLast {
			kind = final
		}
		info, err := g.lstat(component)
		if err != nil {
			if isLast && allowMissing && errors.Is(err, os.ErrNotExist) {
				return nil
			}
			return filesystemError("проверка привилегированного пути", component, err)
		}
		mode := info.Mode()
		if !validKind(kind, mode) {
			return fmt.Errorf("недопустимый тип компонента пути: %q", component)
		}
		// A named daemon can own its log file. Only root can change which
		// object the log path refers to because its parents are checked first.
		if kind != outputFile && !hasOwner(info, 0) {
			return fmt.Errorf("компонент пути должен принадлежать root: %q", component)
		}
		if mode.Perm()&0022 != 0 {
			return fmt.Errorf("компонент пути должен запрещать запись группе и другим: %q", component)
		}
		if kind == executable && mode.Perm()&0111 == 0 {
			return fmt.Errorf("файл не имеет права на исполнение: %q", component)
		}
		if err := g.acl(component); err != nil {
			return fmt.Errorf("проверка ACL для %q: %w", component, err)
		}
		if isLast {
			return nil
		}
		start := end
		if end != 1 {
			start++
		}
		next := strings.IndexByte(path[start:], '/')
		if next < 0 {
			end = len(path)
		} else {
			end = start + next
		}
	}
}
