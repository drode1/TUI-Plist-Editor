package launchd

import (
	"errors"
	"os"
	"slices"
	"strings"
	"syscall"
	"testing"
)

type guardInfo struct {
	os.FileInfo
	mode os.FileMode
	uid  uint32
}

func (g guardInfo) Mode() os.FileMode { return g.mode }
func (g guardInfo) Sys() any          { return &syscall.Stat_t{Uid: g.uid} }

func TestRootPath(t *testing.T) {
	const (
		parent = "/trusted dir"
		leaf   = parent + "/executable\nname"
	)
	for _, tc := range []struct {
		name         string
		path         string
		kind         pathKind
		allowMissing bool
		changed      string
		info         guardInfo
		aclErr       error
		want         string
	}{
		{name: "trusted executable with newline", path: leaf, kind: executable},
		{name: "root as directory", path: "/", kind: directory},
		{name: "existing output from named daemon", path: leaf, kind: outputFile, allowMissing: true, changed: leaf, info: guardInfo{mode: 0600, uid: 501}},
		{name: "missing output", path: parent + "/absent", kind: outputFile, allowMissing: true},
		{name: "missing parent", path: "/absent/output", kind: outputFile, allowMissing: true, want: "/absent"},
		{name: "missing executable", path: parent + "/absent", kind: executable, want: "/absent"},
		{name: "unclean path", path: parent + "/../file", kind: executable, want: "канонический"},
		{name: "symlink ancestor", path: leaf, kind: executable, changed: parent, info: guardInfo{mode: os.ModeSymlink | 0755}, want: "тип"},
		{name: "symlink executable", path: leaf, kind: executable, changed: leaf, info: guardInfo{mode: os.ModeSymlink | 0755}, want: "тип"},
		{name: "nonroot parent", path: leaf, kind: executable, changed: parent, info: guardInfo{mode: os.ModeDir | 0755, uid: 501}, want: "root"},
		{name: "nonroot installed plist", path: leaf, kind: regular, changed: leaf, info: guardInfo{mode: 0600, uid: 501}, want: "root"},
		{name: "output with group write", path: leaf, kind: outputFile, changed: leaf, info: guardInfo{mode: 0660, uid: 501}, want: "запись"},
		{name: "group write", path: leaf, kind: executable, changed: parent, info: guardInfo{mode: os.ModeDir | 0775}, want: "запись"},
		{name: "other write", path: leaf, kind: executable, changed: leaf, info: guardInfo{mode: 0757}, want: "запись"},
		{name: "not executable", path: leaf, kind: executable, changed: leaf, info: guardInfo{mode: 0644}, want: "исполнение"},
		{name: "output device", path: leaf, kind: outputFile, changed: leaf, info: guardInfo{mode: os.ModeDevice | 0600}, want: "тип"},
		{name: "wrong working directory type", path: leaf, kind: directory, want: "тип"},
		{name: "watch file", path: leaf, kind: fileOrDirectory},
		{name: "watch directory", path: parent, kind: fileOrDirectory},
		{name: "missing watch object", path: parent + "/absent", kind: fileOrDirectory, allowMissing: true},
		{name: "nonroot watch object", path: leaf, kind: fileOrDirectory, changed: leaf, info: guardInfo{mode: 0600, uid: 501}, want: "root"},
		{name: "watch with other write", path: leaf, kind: fileOrDirectory, changed: leaf, info: guardInfo{mode: 0757}, want: "запись"},
		{name: "watch symlink", path: leaf, kind: fileOrDirectory, changed: leaf, info: guardInfo{mode: os.ModeSymlink | 0755}, want: "тип"},
		{name: "watch device", path: leaf, kind: fileOrDirectory, changed: leaf, info: guardInfo{mode: os.ModeDevice | 0600}, want: "тип"},
		{name: "parent ACL", path: leaf, kind: executable, changed: parent, info: guardInfo{mode: os.ModeDir | 0755}, aclErr: errors.New("есть ACL"), want: "ACL"},
		{name: "cannot read ACL", path: leaf, kind: executable, changed: leaf, info: guardInfo{mode: 0755}, aclErr: os.ErrPermission, want: "ACL"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			known := map[string]guardInfo{
				"/":    {mode: os.ModeDir | 0755},
				parent: {mode: os.ModeDir | 0755},
				leaf:   {mode: 0755},
			}
			if tc.changed != "" {
				known[tc.changed] = tc.info
			}
			var inspected []string
			guard := rootGuard{
				lstat: func(path string) (os.FileInfo, error) {
					if info, ok := known[path]; ok {
						return info, nil
					}
					return nil, &os.PathError{Op: "lstat", Path: path, Err: os.ErrNotExist}
				},
				acl: func(path string) error {
					inspected = append(inspected, path)
					if path == tc.changed {
						return tc.aclErr
					}
					return nil
				},
			}
			err := guard.check(t.Context(), tc.path, tc.kind, tc.allowMissing)
			if tc.want != "" {
				if err == nil || !strings.Contains(err.Error(), tc.want) {
					t.Fatalf("check error = %v, want %q", err, tc.want)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			want := []string{"/"}
			if tc.path != "/" {
				want = append(want, parent)
			}
			if tc.path == leaf {
				want = append(want, leaf)
			}
			if !slices.Equal(inspected, want) {
				t.Errorf("ACL-checked %q, want %q", inspected, want)
			}
		})
	}
}

func TestRootPathQuotesTerminalControls(t *testing.T) {
	const path = "/not\n\x1b[31mfound"
	g := rootGuard{
		lstat: func(component string) (os.FileInfo, error) {
			if component == "/" {
				return guardInfo{mode: os.ModeDir | 0755}, nil
			}
			return nil, &os.PathError{Op: "lstat", Path: component, Err: os.ErrNotExist}
		},
		acl: func(string) error { return nil },
	}
	err := g.check(t.Context(), path, executable, false)
	if !errors.Is(err, os.ErrNotExist) || strings.ContainsAny(err.Error(), "\n\x1b") {
		t.Fatalf("unsafe or unexpected error: %q", err)
	}
}
