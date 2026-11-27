package job

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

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
			bad = append(bad, fmt.Errorf("%q: %w", entry.Name(), err))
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
		return cfg, fmt.Errorf("YAML должен быть обычным файлом без записи для группы и других пользователей")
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
		return cfg, fmt.Errorf("Label %q не соответствует имени файла", cfg.Job.Label)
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
		return fmt.Errorf("ожидается один документ YAML")
	}
	return nil
}

func (s Store) checkDir() error {
	info, err := os.Lstat(s.Dir)
	if err != nil {
		return err
	}
	if !info.IsDir() || info.Mode().Perm()&0o022 != 0 {
		return fmt.Errorf("%q: нужен каталог без записи для группы и других пользователей", s.Dir)
	}
	return nil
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
	if err := s.checkDir(); err != nil {
		return err
	}
	label := cfg.Job.Label
	if !create {
		old, err := s.load(label)
		if err != nil {
			return err
		}
		if old.Scope != cfg.Scope {
			return fmt.Errorf("область существующего задания нельзя менять")
		}
	}
	dst := filepath.Join(s.Dir, label+".yaml")
	tmp, err := os.CreateTemp(s.Dir, ".job-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	enc := yaml.NewEncoder(tmp)
	enc.SetIndent(2)
	encodeErr := enc.Encode(cfg)
	closeErr := errors.Join(enc.Close(), tmp.Close())
	if err := errors.Join(encodeErr, closeErr); err != nil {
		return err
	}
	if create {
		return os.Link(tmp.Name(), dst)
	}
	return os.Rename(tmp.Name(), dst)
}
