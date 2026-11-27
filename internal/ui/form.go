package ui

import (
	"bytes"
	"encoding/json"
	"fmt"
	"reflect"
	"strconv"
	"strings"

	"charm.land/huh/v2"
	"git.eremezov.ru/e.remezov/tui-plist-editor/internal/job"
	"go.yaml.in/yaml/v3"
)

type draft struct {
	base   job.Config
	origin job.Config // Snapshot of the loaded file: changed() compares every edit against it.
	create bool
	dirty  bool
	fields []field

	argv, env, calendar, interval, keepAlive, watch, queue string
}

func newDraft(cfg job.Config, create bool) *draft {
	d := &draft{base: cfg, origin: cfg, create: create}
	d.argv, d.env, d.calendar, d.interval, d.keepAlive, d.watch, d.queue = jobTexts(&cfg.Job)
	d.fields = fieldsFor(d)
	return d
}

// jobTexts serializes the structured Job values into the editable draft strings.
func jobTexts(j *job.Job) (argv, env, calendar, interval, keepAlive, watch, queue string) {
	if len(j.ProgramArguments) != 0 {
		argv = jsonText(j.ProgramArguments)
	}
	if len(j.EnvironmentVariables) != 0 {
		env = jsonText(j.EnvironmentVariables)
	}
	switch len(j.StartCalendarInterval) {
	case 0:
	case 1:
		calendar = jsonText(j.StartCalendarInterval[0])
	default:
		calendar = jsonText(j.StartCalendarInterval)
	}
	if j.StartInterval != nil {
		interval = strconv.Itoa(*j.StartInterval)
	}
	if j.KeepAlive != nil {
		value, _ := j.KeepAlive.MarshalYAML()
		keepAlive = jsonText(value)
	}
	if len(j.WatchPaths) != 0 {
		watch = jsonText(j.WatchPaths)
	}
	if len(j.QueueDirectories) != 0 {
		queue = jsonText(j.QueueDirectories)
	}
	return argv, env, calendar, interval, keepAlive, watch, queue
}

func jsonText(value any) string {
	data, _ := json.MarshalIndent(value, "", "  ") // Values are typed strings, numbers, booleans and collections.
	return string(data)
}

func formatJSON(text string) (string, error) {
	text = strings.TrimSpace(text)
	if text == "" {
		return "", nil
	}
	var formatted bytes.Buffer
	if err := json.Indent(&formatted, []byte(text), "", "  "); err != nil {
		return "", fmt.Errorf("проверьте формат JSON: %w", err)
	}
	return formatted.String(), nil
}

func parseJSON[T any](text string) (T, error) {
	var value T
	if strings.TrimSpace(text) == "" {
		return value, nil
	}
	if err := json.Unmarshal([]byte(text), &value); err != nil {
		return value, fmt.Errorf("проверьте формат JSON: %w", err)
	}
	return value, nil
}

func parseArguments(text string) ([]string, error) {
	args, err := parseJSON[[]string](text)
	if err != nil {
		return nil, err
	}
	if len(args) == 0 {
		return nil, fmt.Errorf("первый элемент массива - абсолютный путь к программе")
	}
	return args, job.ValidatePath(args[0])
}

func parseInterval(text string) (*int, error) {
	if strings.TrimSpace(text) == "" {
		return nil, nil
	}
	seconds, err := strconv.Atoi(strings.TrimSpace(text))
	if err != nil || seconds <= 0 {
		return nil, fmt.Errorf("нужно положительное целое число секунд")
	}
	return &seconds, nil
}

func parseUnion[T any](text string) (T, error) {
	var result T
	if strings.TrimSpace(text) == "" {
		return result, nil
	}
	data := []byte(text)
	if !json.Valid(data) {
		return result, fmt.Errorf("проверьте формат JSON")
	}
	err := yaml.Unmarshal(data, &result)
	return result, err
}

func parseCalendar(text string) (job.Schedule, error) {
	schedule, err := parseUnion[job.Schedule](text)
	if err == nil {
		err = schedule.Validate()
	}
	return schedule, err
}

func parseKeepAlive(text string) (*job.KeepAlive, error) {
	keepAlive, err := parseUnion[*job.KeepAlive](text)
	if err == nil && keepAlive != nil {
		err = keepAlive.Validate()
	}
	return keepAlive, err
}

func parsePaths(text string) ([]string, error) {
	paths, err := parseJSON[[]string](text)
	if err != nil {
		return nil, err
	}
	for i, path := range paths {
		if err := job.ValidatePath(path); err != nil {
			return nil, fmt.Errorf("элемент %d: %w", i+1, err)
		}
	}
	return paths, nil
}

func (d *draft) config() (job.Config, error) {
	cfg := d.base
	j := &cfg.Job
	var err error
	if j.ProgramArguments, err = parseArguments(d.argv); err != nil {
		return cfg, fmt.Errorf("ProgramArguments: %w", err)
	}
	if j.EnvironmentVariables, err = parseJSON[map[string]string](d.env); err != nil {
		return cfg, fmt.Errorf("EnvironmentVariables: %w", err)
	}
	if j.StartCalendarInterval, err = parseCalendar(d.calendar); err != nil {
		return cfg, err
	}
	if j.StartInterval, err = parseInterval(d.interval); err != nil {
		return cfg, fmt.Errorf("StartInterval: %w", err)
	}
	if j.KeepAlive, err = parseKeepAlive(d.keepAlive); err != nil {
		return cfg, err
	}
	if j.WatchPaths, err = parsePaths(d.watch); err != nil {
		return cfg, fmt.Errorf("WatchPaths: %w", err)
	}
	if j.QueueDirectories, err = parsePaths(d.queue); err != nil {
		return cfg, fmt.Errorf("QueueDirectories: %w", err)
	}
	if cfg.Scope != job.Daemon {
		j.UserName, j.GroupName = "", ""
	}
	return cfg, cfg.Validate()
}

type fieldKind uint8

const (
	textField fieldKind = iota
	jsonField
	scopeField
	toggleField
)

type field struct {
	name, section, hint, empty string
	kind                       fieldKind
	value                      *string
	validate                   func(string) error
	identity, daemonOnly       bool
	lines                      []string // Multiline values, split only when the value changes.
}

func (d *draft) pending() bool { return d != nil && (d.create || d.dirty) }

// changed reports whether the draft differs from the loaded file. Editors mutate
// base in place while the structured values live in the draft strings, so both
// are compared against the origin snapshot.
func (d *draft) changed() bool {
	if !reflect.DeepEqual(d.base, d.origin) {
		return true
	}
	argv, env, calendar, interval, keepAlive, watch, queue := jobTexts(&d.origin.Job)
	return d.argv != argv || d.env != env || d.calendar != calendar || d.interval != interval ||
		d.keepAlive != keepAlive || d.watch != watch || d.queue != queue
}

func (f *field) locked(d *draft) bool {
	return f.identity && !d.create || f.daemonOnly && d.base.Scope != job.Daemon
}

func (f *field) display(d *draft) string {
	if f.daemonOnly && d.base.Scope != job.Daemon {
		return "только daemon"
	}
	switch f.kind {
	case scopeField:
		return string(d.base.Scope)
	case toggleField:
		return strconv.FormatBool(d.base.Job.RunAtLoad)
	default:
		if *f.value != "" {
			return *f.value
		}
		if f.empty != "" {
			return f.empty
		}
		return "—"
	}
}

func (f *field) split() {
	f.lines = nil
	if f.kind == jsonField && strings.ContainsRune(*f.value, '\n') {
		f.lines = strings.Split(*f.value, "\n")
	}
}

func (f *field) accept(text string) (bool, error) {
	if f.validate != nil {
		if err := f.validate(text); err != nil {
			return false, err
		}
	}
	if f.kind == jsonField {
		formatted, err := formatJSON(text)
		if err != nil {
			return false, err
		}
		text = formatted
	}
	if text == *f.value {
		return false, nil
	}
	*f.value = text
	f.split()
	return true, nil
}

func check[T any](parse func(string) (T, error)) func(string) error {
	return func(s string) error {
		_, err := parse(s)
		return err
	}
}

func optionalPath(s string) error {
	if s == "" {
		return nil
	}
	return job.ValidatePath(s)
}

func fieldsFor(d *draft) []field {
	j := &d.base.Job
	fields := []field{
		{name: "Label", section: "ЗАДАНИЕ", hint: "Имя файла и идентификатор: com.example.task", value: &j.Label, validate: job.ValidateLabel, identity: true},
		{name: "Scope", hint: "←/→ сменить область · Enter принять", kind: scopeField, identity: true},
		{name: "ProgramArguments", hint: `["/usr/bin/true", "один аргумент"] · Первый элемент — абсолютный путь`, empty: "[]", kind: jsonField, value: &d.argv, validate: check(parseArguments)},
		{name: "WorkingDirectory", hint: "Абсолютный путь к рабочему каталогу", value: &j.WorkingDirectory, validate: optionalPath},
		{name: "EnvironmentVariables", hint: `{"LANG":"en_US.UTF-8"} · Не указывайте секреты`, empty: "{}", kind: jsonField, value: &d.env, validate: check(parseJSON[map[string]string])},
		{name: "StartCalendarInterval", section: "РАСПИСАНИЕ И ТРИГГЕРЫ", hint: `{"Hour":9,"Minute":0} или массив таких правил`, kind: jsonField, value: &d.calendar, validate: check(parseCalendar)},
		{name: "StartInterval", hint: "Положительное число секунд", value: &d.interval, validate: check(parseInterval)},
		{name: "RunAtLoad", hint: "Enter переключает запуск при загрузке", kind: toggleField},
		{name: "KeepAlive", hint: `true, false или {"SuccessfulExit":false}`, kind: jsonField, value: &d.keepAlive, validate: check(parseKeepAlive)},
		{name: "WatchPaths", hint: `["/absolute/path"] · launchd может пропускать события`, empty: "[]", kind: jsonField, value: &d.watch, validate: check(parsePaths)},
		{name: "QueueDirectories", hint: `["/absolute/queue"] · Запуск, пока каталог не пуст`, empty: "[]", kind: jsonField, value: &d.queue, validate: check(parsePaths)},
		{name: "StandardOutPath", section: "ВЫВОД И УЧЁТНАЯ ЗАПИСЬ", hint: "Абсолютный путь для stdout", value: &j.StandardOutPath, validate: optionalPath},
		{name: "StandardErrorPath", hint: "Абсолютный путь для stderr", value: &j.StandardErrorPath, validate: optionalPath},
		{name: "UserName", hint: "Имя пользователя демона · По умолчанию root", value: &j.UserName, daemonOnly: true},
		{name: "GroupName", hint: "Группа демона · По умолчанию группа пользователя", value: &j.GroupName, daemonOnly: true},
	}
	for i := range fields {
		fields[i].split()
	}
	return fields
}

type inlineEditor struct {
	widget huh.Field
	text   string
	scope  job.Scope
}

func newEditor(f *field, d *draft) *inlineEditor {
	e := &inlineEditor{}
	keys := huh.NewDefaultKeyMap()
	switch f.kind {
	case scopeField:
		e.scope = d.base.Scope
		keys.Select.Filter.SetEnabled(false)
		selectScope := huh.NewSelect[job.Scope]().
			Options(
				huh.NewOption("user-agent", job.UserAgent),
				huh.NewOption("global-agent", job.GlobalAgent),
				huh.NewOption("daemon", job.Daemon),
			).
			Value(&e.scope)
		selectScope.WithKeyMap(keys)
		e.widget = selectScope.Inline(true)
	case jsonField:
		e.text = *f.value
		keys.Text.NewLine.SetKeys("enter", "alt+enter", "ctrl+j")
		keys.Text.Next.SetEnabled(false)
		keys.Text.Submit.SetEnabled(false)
		keys.Text.Editor.SetEnabled(false)
		e.widget = huh.NewText().ExternalEditor(false).Value(&e.text).WithKeyMap(keys)
	default:
		e.text = *f.value
		e.widget = huh.NewInput().Prompt("").Value(&e.text).WithKeyMap(keys)
	}
	e.widget.WithTheme(huh.ThemeFunc(editorTheme))
	return e
}
