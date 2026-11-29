package job

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"syscall"

	"git.eremezov.ru/e.remezov/tui-plist-editor/internal/locale"

	"go.yaml.in/yaml/v3"
)

const appDir = "tui-plist-editor"

type yamlSnapshot struct {
	info   fs.FileInfo
	digest [sha256.Size]byte
}

type Store struct {
	Dir string
}

func NewStore(home, xdg string) Store {
	if !filepath.IsAbs(xdg) {
		xdg = filepath.Join(home, ".config")
	}
	return Store{Dir: filepath.Join(xdg, appDir)}
}

// List returns all valid records and an error for each invalid record. An
// unrelated malformed record must not prevent editing or disabling a valid job.
func (s Store) List() ([]Config, error) {
	if err := s.checkDir(); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	entries, err := os.ReadDir(s.Dir)
	if err != nil {
		return nil, err
	}
	var result []Config
	var bad []error
	for _, entry := range entries {
		label, ok := strings.CutSuffix(entry.Name(), ".yaml")
		if !ok || entry.IsDir() {
			continue
		}
		cfg, _, err := s.load(label)
		if err != nil {
			bad = append(bad, locale.Errorf("%q: %s", "%q: %s", entry.Name(), err))
			continue
		}
		result = append(result, cfg)
	}
	return result, errors.Join(bad...)
}

func (s Store) load(label string) (Config, fs.FileInfo, error) {
	var cfg Config
	if err := ValidateLabel(label); err != nil {
		return cfg, nil, err
	}
	path := filepath.Join(s.Dir, label+".yaml")
	info, err := os.Lstat(path)
	if err != nil {
		return cfg, nil, err
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0o022 != 0 {
		return cfg, nil, locale.Errorf("YAML must be a regular file that is not writable by group or others", "YAML должен быть обычным файлом без записи для группы и других пользователей")
	}
	file, err := os.Open(path)
	if err != nil {
		return cfg, nil, err
	}
	defer file.Close()
	opened, err := file.Stat()
	if err != nil {
		return cfg, nil, err
	}
	if !sameYAML(info, opened) {
		return cfg, nil, locale.Errorf("YAML changed while loading", "YAML изменился при чтении")
	}
	data, err := io.ReadAll(file)
	if err != nil {
		return cfg, nil, err
	}
	if err := decodeYAML(bytes.NewReader(data), &cfg); err != nil {
		return cfg, nil, err
	}
	if cfg.Job.Label != label {
		return cfg, nil, locale.Errorf("Label %q does not match the filename", "Label %q не соответствует имени файла", cfg.Job.Label)
	}
	cfg.snapshot = &yamlSnapshot{info: opened, digest: sha256.Sum256(data)}
	return cfg, info, cfg.Validate()
}

func decodeYAML(r io.Reader, dst any) error {
	dec := yaml.NewDecoder(r)
	dec.KnownFields(true)
	if err := dec.Decode(dst); err != nil {
		return err
	}
	var second yaml.Node
	if err := dec.Decode(&second); !errors.Is(err, io.EOF) {
		if err != nil {
			return err
		}
		return locale.Errorf("expected one YAML document", "ожидается один документ YAML")
	}
	return nil
}

func (s Store) checkDir() error {
	info, err := os.Lstat(s.Dir)
	if err != nil {
		return err
	}
	if !info.IsDir() || info.Mode().Perm()&0o022 != 0 {
		return locale.Errorf("%q: directory must not be writable by group or others", "%q: нужен каталог без записи для группы и других пользователей", s.Dir)
	}
	return nil
}

// Lock the directory (not a YAML inode, which changes on rename) so an
// installation cannot be recreated in the middle of a move in another TUI.
func (s Store) lock() (*os.File, error) {
	if err := s.checkDir(); err != nil {
		return nil, err
	}
	dir, err := os.Open(s.Dir)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(dir.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		dir.Close()
		return nil, locale.Errorf("could not lock job directory %q: %s", "не удалось заблокировать каталог заданий %q: %s", s.Dir, err)
	}
	return dir, nil // Closing the descriptor releases the lock.
}

// Save installs a complete YAML file atomically. Creating a job never replaces
// another job. Editing must preserve the label and scope already on disk.
func (s Store) Save(cfg Config, create bool) error {
	if err := cfg.Validate(); err != nil {
		return err
	}
	if create {
		if err := os.MkdirAll(s.Dir, 0o700); err != nil {
			return err
		}
	}
	dir, err := s.lock()
	if err != nil {
		return err
	}
	defer dir.Close()
	if !create {
		old, _, err := s.load(cfg.Job.Label)
		if err != nil {
			return err
		}
		if old.Scope != cfg.Scope {
			return locale.Errorf("cannot change the scope of an existing job", "область существующего задания нельзя менять")
		}
	}
	return s.install(cfg, create)
}

func (s Store) install(cfg Config, create bool) error {
	dst := filepath.Join(s.Dir, cfg.Job.Label+".yaml")
	tmp, err := s.stage(cfg)
	if err != nil {
		return err
	}
	defer os.Remove(tmp)
	if create {
		return os.Link(tmp, dst)
	}
	return os.Rename(tmp, dst)
}

// SetEnabled applies the confirmed config only if it is still current on disk.
// Keep the lock until saving the state so a scope move cannot race with apply.
func (s Store) SetEnabled(cfg Config, enable bool, apply func(Config) error) error {
	if err := cfg.ValidateIdentity(); err != nil {
		return err
	}
	dir, err := s.lock()
	if err != nil {
		return err
	}
	defer dir.Close()
	current, _, err := s.match(cfg, nil)
	if err != nil {
		return err
	}
	if err := apply(current); err != nil {
		return err
	}
	if current.Enabled == enable {
		return nil
	}
	current.Enabled = enable
	return s.install(current, false)
}

// Move retires the saved job and installs its replacement disabled.
func (s Store) Move(cfg Config, from Config, retire func(Config) error) error {
	rename := cfg.Job.Label != from.Job.Label
	if !rename && cfg.Scope == from.Scope {
		return locale.Errorf("the new Label or Scope must differ from the old one", "новый Label или Scope должен отличаться от прежнего")
	}
	cfg.Enabled = false
	if err := cfg.Validate(); err != nil {
		return err
	}
	dir, err := s.lock()
	if err != nil {
		return err
	}
	defer dir.Close()
	old, before, err := s.match(from, nil)
	if err != nil {
		return err
	}

	dst := filepath.Join(s.Dir, cfg.Job.Label+".yaml")
	if rename {
		_, err := os.Lstat(dst)
		switch {
		case err == nil:
			return locale.Errorf("destination YAML %q is occupied: %s", "целевой YAML %q занят: %s", dst, fs.ErrExist)
		case !errors.Is(err, fs.ErrNotExist):
			return locale.Errorf("checking destination YAML %q: %s", "проверка целевого YAML %q: %s", dst, err)
		}
	}
	tmp, err := s.stage(cfg)
	if err != nil {
		return err
	}
	defer os.Remove(tmp)
	var staged fs.FileInfo
	if rename {
		staged, err = os.Lstat(tmp)
		if err != nil {
			return err
		}
	}
	if err := retire(old); err != nil {
		return locale.Errorf("disabling the old job: %s", "отключение прежнего задания: %s", err)
	}
	if _, _, err := s.match(old, before); err != nil {
		return err
	}
	if !rename {
		return os.Rename(tmp, dst)
	}

	// The early check avoids unnecessary retirement. Link also refuses a
	// destination created by a writer that does not take the lock.
	if err := os.Link(tmp, dst); err != nil {
		return locale.Errorf("creating destination YAML %q: %s", "создание целевого YAML %q: %s", dst, err)
	}
	src := filepath.Join(s.Dir, from.Job.Label+".yaml")
	// Recheck again after publishing the link, before unlinking the source.
	info, err := os.Lstat(src)
	if err == nil {
		if sameYAML(before, info) {
			err = syscall.Unlink(src)
		} else {
			err = locale.Errorf("original YAML changed during the move", "исходный YAML изменился во время переноса")
		}
	}
	if err != nil {
		cause := locale.Errorf("removing original YAML %q: %s", "удаление исходного YAML %q: %s", src, err)
		if err := removeLinkedYAML(dst, staged); err != nil {
			return errors.Join(cause, locale.Errorf("could not roll back destination YAML %q: %s", "не удалось откатить создание целевого YAML %q: %s", dst, err))
		}
		return locale.Errorf("rolled back destination YAML %q: %s", "создание целевого YAML %q отменено: %s", dst, cause)
	}
	return nil
}

// Delete removes the saved YAML only after retiring the current job.
func (s Store) Delete(cfg Config, retire func(Config) error) error {
	if err := cfg.ValidateIdentity(); err != nil {
		return err
	}
	dir, err := s.lock()
	if err != nil {
		return err
	}
	defer dir.Close()
	current, before, err := s.match(cfg, nil)
	if err != nil {
		return err
	}
	if err := retire(current); err != nil {
		return locale.Errorf("disabling the job before deletion: %s", "отключение задания перед удалением: %s", err)
	}
	if _, _, err := s.match(current, before); err != nil {
		return err
	}
	path := filepath.Join(s.Dir, cfg.Job.Label+".yaml")
	if err := syscall.Unlink(path); err != nil {
		return locale.Errorf("removing YAML %q: %s", "удаление YAML %q: %s", path, err)
	}
	return nil
}

// A writer that ignores the advisory lock can change the file during retire.
// Compare file identity as well as YAML contents when rechecking the snapshot.
func (s Store) match(cfg Config, before fs.FileInfo) (Config, fs.FileInfo, error) {
	current, info, err := s.load(cfg.Job.Label)
	if err != nil {
		return Config{}, nil, err
	}
	saved := cfg.snapshot
	currentSnapshot := current.snapshot
	cfg.snapshot = nil
	current.snapshot = nil
	changed := saved != nil && (!sameYAML(saved.info, currentSnapshot.info) || saved.digest != currentSnapshot.digest)
	if changed || (before != nil && !sameYAML(before, info)) || !reflect.DeepEqual(current, cfg) {
		return Config{}, nil, locale.Errorf("job changed on disk. Reload YAML and retry", "задание на диске изменилось. Перечитайте YAML и повторите операцию")
	}
	current.snapshot = currentSnapshot
	return current, info, nil
}

func sameYAML(a, b fs.FileInfo) bool {
	return os.SameFile(a, b) && a.Mode() == b.Mode() && a.Size() == b.Size() && a.ModTime().Equal(b.ModTime())
}

func removeLinkedYAML(path string, staged fs.FileInfo) error {
	info, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !sameYAML(staged, info) {
		return locale.Errorf("destination YAML changed and was left untouched", "целевой YAML изменился и оставлен без изменений")
	}
	err = syscall.Unlink(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return err
}

func (s Store) stage(cfg Config) (string, error) {
	tmp, err := os.CreateTemp(s.Dir, ".job-*")
	if err != nil {
		return "", err
	}
	name := tmp.Name()
	enc := yaml.NewEncoder(tmp)
	enc.SetIndent(2)
	encodeErr := enc.Encode(cfg)
	closeErr := errors.Join(enc.Close(), tmp.Close())
	if err := errors.Join(encodeErr, closeErr); err != nil {
		os.Remove(name)
		return "", err
	}
	return name, nil
}
