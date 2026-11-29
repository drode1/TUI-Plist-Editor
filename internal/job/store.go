package job

import (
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
		cfg, err := s.load(label)
		if err != nil {
			bad = append(bad, locale.Errorf("%q: %s", "%q: %s", entry.Name(), err))
			continue
		}
		result = append(result, cfg)
	}
	return result, errors.Join(bad...)
}

func (s Store) load(label string) (Config, error) {
	var cfg Config
	if err := ValidateLabel(label); err != nil {
		return cfg, err
	}
	path := filepath.Join(s.Dir, label+".yaml")
	info, err := os.Lstat(path)
	if err != nil {
		return cfg, err
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0o022 != 0 {
		return cfg, locale.Errorf("YAML must be a regular file that is not writable by group or others", "YAML должен быть обычным файлом без записи для группы и других пользователей")
	}
	file, err := os.Open(path)
	if err != nil {
		return cfg, err
	}
	defer file.Close()
	if err := decodeYAML(file, &cfg); err != nil {
		return cfg, err
	}
	if cfg.Job.Label != label {
		return cfg, locale.Errorf("Label %q does not match the filename", "Label %q не соответствует имени файла", cfg.Job.Label)
	}
	return cfg, cfg.Validate()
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
		old, err := s.load(cfg.Job.Label)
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
	current, err := s.load(cfg.Job.Label)
	if err != nil {
		return err
	}
	if !reflect.DeepEqual(current, cfg) {
		return locale.Errorf("job changed on disk. Reload YAML and retry", "задание на диске изменилось. Перечитайте YAML и повторите операцию")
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

// MoveScope stages a disabled replacement for the same label. It installs the
// replacement only after retire succeeds on the config currently on disk.
func (s Store) MoveScope(cfg Config, from Config, retire func(Config) error) error {
	if cfg.Scope == from.Scope {
		return locale.Errorf("the new scope must differ from the old scope", "новая область должна отличаться от прежней")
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
	label := cfg.Job.Label
	old, err := s.load(label)
	if err != nil {
		return err
	}
	if !reflect.DeepEqual(old, from) {
		return locale.Errorf("job changed on disk. Reload YAML and retry", "задание на диске изменилось. Перечитайте YAML и повторите операцию")
	}
	tmp, err := s.stage(cfg)
	if err != nil {
		return err
	}
	defer os.Remove(tmp)
	if err := retire(old); err != nil {
		return locale.Errorf("disabling the job in the old scope: %s", "отключение задания в прежней области: %s", err)
	}
	return os.Rename(tmp, filepath.Join(s.Dir, label+".yaml"))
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
