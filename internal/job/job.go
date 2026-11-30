package job

import (
	"path/filepath"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/drode1/TUI-Plist-Editor/internal/locale"
)

type Scope string

const (
	UserAgent   Scope = "user-agent"
	GlobalAgent Scope = "global-agent"
	Daemon      Scope = "daemon"
)

type Config struct {
	Scope    Scope `yaml:"scope"`
	Enabled  bool  `yaml:"enabled"`
	Job      Job   `yaml:"job"`
	snapshot *yamlSnapshot
}

type Job struct {
	Label                 string            `yaml:"Label"`
	DisplayName           string            `yaml:"DisplayName,omitempty"`
	ProgramArguments      []string          `yaml:"ProgramArguments"`
	WorkingDirectory      string            `yaml:"WorkingDirectory,omitempty"`
	EnvironmentVariables  map[string]string `yaml:"EnvironmentVariables,omitempty"`
	StartCalendarInterval Schedule          `yaml:"StartCalendarInterval,omitempty"`
	StartInterval         *int              `yaml:"StartInterval,omitempty"`
	RunAtLoad             bool              `yaml:"RunAtLoad,omitempty"`
	KeepAlive             *KeepAlive        `yaml:"KeepAlive,omitempty"`
	WatchPaths            []string          `yaml:"WatchPaths,omitempty"`
	QueueDirectories      []string          `yaml:"QueueDirectories,omitempty"`
	StandardOutPath       string            `yaml:"StandardOutPath,omitempty"`
	StandardErrorPath     string            `yaml:"StandardErrorPath,omitempty"`
	UserName              string            `yaml:"UserName,omitempty"`
	GroupName             string            `yaml:"GroupName,omitempty"`
}

var dnsPart = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$`)

func ValidateLabel(label string) error {
	if len(label) <= 249 && strings.Contains(label, ".") {
		valid := true
		for part := range strings.SplitSeq(label, ".") {
			if !dnsPart.MatchString(part) {
				valid = false
				break
			}
		}
		if valid {
			return nil
		}
	}
	return locale.Errorf("Label: enter a lowercase reverse-DNS identifier (for example, com.example.task)", "Label: нужен идентификатор reverse-DNS в нижнем регистре (например, com.example.task)")
}

func (c Config) ValidateIdentity() error {
	switch c.Scope {
	case UserAgent, GlobalAgent, Daemon:
		return ValidateLabel(c.Job.Label)
	default:
		return locale.Errorf("unknown scope %q", "неизвестная область %q", c.Scope)
	}
}

// ValidatePath accepts literal, absolute paths. It must not clean away a path
// component before callers check the actual filesystem object at that component.
func ValidatePath(path string) error {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return locale.Errorf("an absolute path without ~, extra /, . or .. is required", "нужен абсолютный путь без ~, лишних /, . или ..")
	}
	if strings.ContainsFunc(path, unicode.IsControl) || !xmlString(path) {
		return locale.Errorf("path contains invalid characters", "путь содержит недопустимые символы")
	}
	return nil
}

func ValidateDisplayName(name string) error {
	if name == "" {
		return nil
	}
	if len(name) > 255 || strings.TrimSpace(name) != name || strings.HasPrefix(name, ".") ||
		strings.ContainsAny(name, "/:") || strings.ContainsFunc(name, unicode.IsControl) || !xmlString(name) {
		return locale.Errorf("DisplayName: enter a filename up to 255 bytes without /, :, control characters, a leading dot or spaces at the ends", "DisplayName: нужно имя файла до 255 байт без /, :, управляющих символов, точки в начале и пробелов по краям")
	}
	return nil
}

// ValidateEnvironmentVariable checks one literal name and value for launchd.
func ValidateEnvironmentVariable(name, value string) error {
	if name == "" || strings.ContainsRune(name, '=') || strings.ContainsFunc(name, unicode.IsControl) || !xmlString(name) {
		return locale.Errorf("EnvironmentVariables: invalid name %q", "EnvironmentVariables: недопустимое имя %q", name)
	}
	if !xmlString(value) {
		return locale.Errorf("EnvironmentVariables[%q]: invalid characters", "EnvironmentVariables[%q]: недопустимые символы", name)
	}
	return nil
}

func (c Config) Validate() error {
	if err := c.ValidateIdentity(); err != nil {
		return err
	}
	j := &c.Job
	if err := ValidateDisplayName(j.DisplayName); err != nil {
		return err
	}
	if len(j.ProgramArguments) == 0 {
		return locale.Errorf("ProgramArguments: enter an executable", "ProgramArguments: укажите исполняемый файл")
	}
	if err := ValidatePath(j.ProgramArguments[0]); err != nil {
		return locale.Errorf("ProgramArguments[0]: %s", "ProgramArguments[0]: %s", err)
	}
	for i, arg := range j.ProgramArguments[1:] {
		if !xmlString(arg) {
			return locale.Errorf("ProgramArguments[%d]: invalid characters", "ProgramArguments[%d]: недопустимые символы", i+1)
		}
	}
	for _, field := range [...]struct{ name, path string }{
		{"WorkingDirectory", j.WorkingDirectory},
		{"StandardOutPath", j.StandardOutPath},
		{"StandardErrorPath", j.StandardErrorPath},
	} {
		if field.path != "" {
			if err := ValidatePath(field.path); err != nil {
				return locale.Errorf("%s: %s", "%s: %s", field.name, err)
			}
		}
	}
	for _, field := range [...]struct {
		name  string
		paths []string
	}{{"WatchPaths", j.WatchPaths}, {"QueueDirectories", j.QueueDirectories}} {
		for i, path := range field.paths {
			if err := ValidatePath(path); err != nil {
				return locale.Errorf("%s[%d]: %s", "%s[%d]: %s", field.name, i, err)
			}
		}
	}
	for name, value := range j.EnvironmentVariables {
		if err := ValidateEnvironmentVariable(name, value); err != nil {
			return err
		}
	}
	if j.StartInterval != nil && *j.StartInterval <= 0 {
		return locale.Errorf("StartInterval: a positive number of seconds is required", "StartInterval: требуется положительное число секунд")
	}
	if err := j.StartCalendarInterval.Validate(); err != nil {
		return err
	}
	if j.KeepAlive != nil {
		if err := j.KeepAlive.Validate(); err != nil {
			return err
		}
	}
	if c.Scope != Daemon && (j.UserName != "" || j.GroupName != "") {
		return locale.Errorf("UserName and GroupName are only available for daemon", "UserName и GroupName доступны только для daemon")
	}
	for _, name := range [...]string{j.UserName, j.GroupName} {
		if !xmlString(name) || strings.ContainsFunc(name, func(r rune) bool {
			return unicode.IsSpace(r) || unicode.IsControl(r) || r == ':' || r == '/'
		}) {
			return locale.Errorf("UserName and GroupName must be short account names", "UserName и GroupName должны быть короткими именами учётных записей")
		}
	}
	return nil
}

func xmlString(s string) bool {
	for len(s) != 0 {
		r, size := utf8.DecodeRuneInString(s)
		s = s[size:]
		if r == utf8.RuneError && size == 1 {
			return false
		}
		if r < ' ' && r != '\t' && r != '\n' && r != '\r' || r == 0xfffe || r == 0xffff {
			return false
		}
	}
	return true
}
