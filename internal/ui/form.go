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
	"git.eremezov.ru/e.remezov/tui-plist-editor/internal/locale"
	"go.yaml.in/yaml/v3"
)

type draft struct {
	base     job.Config
	origin   job.Config
	lang     locale.Language
	create   bool
	dirty    bool
	ownsArgs bool
	fields   []field

	draftText
	originalText draftText
}

type draftText struct {
	env, calendar, interval, keepAlive, watch, queue string
}

func newDraft(cfg job.Config, create bool, lang locale.Language) *draft {
	text := jobTexts(&cfg.Job)
	d := &draft{base: cfg, origin: cfg, create: create, lang: lang, draftText: text, originalText: text}
	d.fields = fieldsFor(d)
	return d
}

// jobTexts serializes the structured Job values into the editable draft strings.
func jobTexts(j *job.Job) (text draftText) {
	if len(j.EnvironmentVariables) != 0 {
		text.env = jsonText(j.EnvironmentVariables)
	}
	switch len(j.StartCalendarInterval) {
	case 0:
	case 1:
		text.calendar = jsonText(j.StartCalendarInterval[0])
	default:
		text.calendar = jsonText(j.StartCalendarInterval)
	}
	if j.StartInterval != nil {
		text.interval = strconv.Itoa(*j.StartInterval)
	}
	if j.KeepAlive != nil {
		value, _ := j.KeepAlive.MarshalYAML()
		text.keepAlive = jsonText(value)
	}
	if len(j.WatchPaths) != 0 {
		text.watch = jsonText(j.WatchPaths)
	}
	if len(j.QueueDirectories) != 0 {
		text.queue = jsonText(j.QueueDirectories)
	}
	return text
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
		return "", err
	}
	return formatted.String(), nil
}

func parseJSON[T any](text string) (T, error) {
	var value T
	if strings.TrimSpace(text) == "" {
		return value, nil
	}
	if err := json.Unmarshal([]byte(text), &value); err != nil {
		return value, err
	}
	return value, nil
}

func parseInterval(text string, lang locale.Language) (*int, error) {
	if strings.TrimSpace(text) == "" {
		return nil, nil
	}
	seconds, err := strconv.Atoi(strings.TrimSpace(text))
	if err != nil || seconds <= 0 {
		return nil, fmt.Errorf("%s", lang.Text("enter a positive number of seconds", "нужно положительное целое число секунд"))
	}
	return &seconds, nil
}

func parseUnion[T any](text string) (T, error) {
	var result T
	if strings.TrimSpace(text) == "" {
		return result, nil
	}
	data := []byte(text)
	var raw json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		return result, locale.Errorf("invalid JSON: %s", "некорректный JSON: %s", err)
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
			return nil, locale.Errorf("[%d]: %s", "[%d]: %s", i, err)
		}
	}
	return paths, nil
}

func (d *draft) config() (job.Config, error) {
	cfg := d.base
	j := &cfg.Job
	var err error
	if j.EnvironmentVariables, err = parseJSON[map[string]string](d.env); err != nil {
		return cfg, locale.Errorf("EnvironmentVariables: %s", "EnvironmentVariables: %s", err)
	}
	if j.StartCalendarInterval, err = parseCalendar(d.calendar); err != nil {
		return cfg, err
	}
	if j.StartInterval, err = parseInterval(d.interval, d.lang); err != nil {
		return cfg, locale.Errorf("StartInterval: %s", "StartInterval: %s", err)
	}
	if j.KeepAlive, err = parseKeepAlive(d.keepAlive); err != nil {
		return cfg, err
	}
	if j.WatchPaths, err = parsePaths(d.watch); err != nil {
		return cfg, locale.Errorf("WatchPaths: %s", "WatchPaths: %s", err)
	}
	if j.QueueDirectories, err = parsePaths(d.queue); err != nil {
		return cfg, locale.Errorf("QueueDirectories: %s", "QueueDirectories: %s", err)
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
	argumentField
	addArgumentField
)

type field struct {
	name, section, hint, placeholder string
	kind                             fieldKind
	value                            *string
	validate                         func(string) error
	required, daemonOnly             bool
	lines                            []string // Multiline JSON, split only when the value changes.
	arg                              int
}

func (d *draft) pending() bool { return d != nil && (d.create || d.dirty) }

func (d *draft) changed() bool {
	return d.draftText != d.originalText || !reflect.DeepEqual(d.base, d.origin)
}

func (f *field) locked(d *draft) bool {
	return f.kind == addArgumentField && len(d.base.Job.ProgramArguments) == 0
}

func (f field) label() string {
	if f.kind == argumentField && f.arg > 0 {
		return "[" + strconv.Itoa(f.arg) + "]"
	}
	return f.name
}

func (f field) display(d *draft) (text string, mutedValue bool) {
	switch f.kind {
	case scopeField:
		return string(d.base.Scope), false
	case toggleField:
		return strconv.FormatBool(d.base.Job.RunAtLoad), false
	case argumentField:
		if value := d.argument(f.arg); value != "" {
			return argumentDisplay(value), false
		}
		if f.arg > 0 {
			return d.lang.Text("(empty)", "(пусто)"), true
		}
	case addArgumentField:
		return "", false
	default:
		if *f.value != "" {
			return *f.value, false
		}
	}
	return f.placeholder, true
}

func (f *field) split() {
	f.lines = nil
	if f.kind == jsonField && strings.ContainsRune(*f.value, '\n') {
		f.lines = strings.Split(*f.value, "\n")
	}
}

func (f *field) accept(text string) error {
	if f.validate != nil {
		if err := f.validate(text); err != nil {
			return err
		}
	}
	if f.kind == jsonField {
		formatted, err := formatJSON(text)
		if err != nil {
			return err
		}
		text = formatted
	}
	if text != *f.value {
		*f.value = text
		f.split()
	}
	return nil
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
	t := d.lang.Text
	fields := []field{
		{name: "Label", section: t("JOB", "ЗАДАНИЕ"), hint: t("Reverse-DNS ID. Changing it renames the YAML and plist.", "Идентификатор reverse-DNS. Его смена задаёт новое имя YAML и plist."), placeholder: "com.example.task", value: &j.Label, validate: job.ValidateLabel, required: true},
		{name: "Scope", kind: scopeField},
		{name: "ProgramArguments", hint: t("Absolute path to the executable. Add arguments below.", "Абсолютный путь к программе. Добавляйте аргументы ниже."), placeholder: "/usr/bin/true", kind: argumentField, validate: job.ValidatePath},
		{name: "WorkingDirectory", hint: t("Directory the program starts in. Optional.", "Рабочий каталог при запуске. Необязательно."), placeholder: "/path/to/workdir", value: &j.WorkingDirectory, validate: optionalPath},
		{name: "EnvironmentVariables", hint: t("JSON object of string variables. Do not put secrets here.", "JSON-словарь строковых переменных. Не указывайте секреты."), placeholder: `{"LANG":"en_US.UTF-8"}`, kind: jsonField, value: &d.env, validate: check(parseJSON[map[string]string])},
		{name: "StartCalendarInterval", section: t("SCHEDULE AND TRIGGERS", "РАСПИСАНИЕ И ТРИГГЕРЫ"), hint: t("Calendar times: one JSON object or an array of times.", "Запуск по календарю: один JSON-объект или массив правил."), placeholder: `{"Hour":9,"Minute":0}`, kind: jsonField, value: &d.calendar, validate: check(parseCalendar)},
		{name: "StartInterval", hint: t("Repeat every N seconds. Independent of calendar times.", "Повтор через N секунд. Не зависит от календаря."), placeholder: "300", value: &d.interval, validate: check(func(text string) (*int, error) { return parseInterval(text, d.lang) })},
		{name: "RunAtLoad", hint: t("Start once when launchd loads the job. Enter toggles it.", "Запустить при загрузке задания. Enter переключает."), kind: toggleField},
		{name: "KeepAlive", hint: t("Keep the job running: true, false, or restart conditions.", "Поддерживать работу: true, false или условия перезапуска."), placeholder: `{"SuccessfulExit":false}`, kind: jsonField, value: &d.keepAlive, validate: check(parseKeepAlive)},
		{name: "WatchPaths", hint: t("Start on changes to these paths. Events can be missed.", "Запуск при изменении путей. События могут пропускаться."), placeholder: `["/path/to/watch"]`, kind: jsonField, value: &d.watch, validate: check(parsePaths)},
		{name: "QueueDirectories", hint: t("Run while any listed directory is not empty.", "Работать, пока хотя бы один каталог не пуст."), placeholder: `["/path/to/queue"]`, kind: jsonField, value: &d.queue, validate: check(parsePaths)},
		{name: "StandardOutPath", section: t("OUTPUT", "ВЫВОД"), hint: t("Write stdout to this file. Use an absolute path.", "Сохранять stdout в файл. Нужен абсолютный путь."), placeholder: "/path/to/stdout.log", value: &j.StandardOutPath, validate: optionalPath},
		{name: "StandardErrorPath", hint: t("Write stderr to this file. Use an absolute path.", "Сохранять stderr в файл. Нужен абсолютный путь."), placeholder: "/path/to/stderr.log", value: &j.StandardErrorPath, validate: optionalPath},
		// Scope-dependent fields must stay at the end of the descriptor list.
		{name: "UserName", section: t("ACCOUNT", "УЧЁТНАЯ ЗАПИСЬ"), hint: t("Run a daemon as this user. Defaults to root.", "Пользователь, от которого запускается демон. По умолчанию root."), placeholder: "_www", value: &j.UserName, daemonOnly: true},
		{name: "GroupName", hint: t("Daemon group. Defaults to the user's primary group.", "Группа демона. По умолчанию основная группа пользователя."), placeholder: "wheel", value: &j.GroupName, daemonOnly: true},
	}
	for i := range fields {
		fields[i].split()
	}
	return fields
}

var scopeOrder = [...]job.Scope{job.UserAgent, job.GlobalAgent, job.Daemon}

func (d *draft) cycleScope(step int) {
	for i, scope := range scopeOrder {
		if scope == d.base.Scope {
			d.base.Scope = scopeOrder[(i+step+len(scopeOrder))%len(scopeOrder)]
			d.dirty = d.changed()
			return
		}
	}
}

type inlineEditor struct {
	widget        huh.Field
	text          string
	scope         job.Scope
	width, height int
	multiline     bool
	stacked       bool
	quoted        bool
}

func newEditor(f field, d *draft) *inlineEditor {
	e := &inlineEditor{}
	keys := huh.NewDefaultKeyMap()
	switch f.kind {
	case scopeField:
		e.scope = d.base.Scope
		keys.Select.Filter.SetEnabled(false)
		var options [len(scopeOrder)]huh.Option[job.Scope]
		for i, scope := range scopeOrder {
			options[i] = huh.NewOption(string(scope), scope)
		}
		selectScope := huh.NewSelect[job.Scope]().Options(options[:]...).Value(&e.scope)
		selectScope.WithKeyMap(keys)
		e.widget = selectScope.Inline(true)
	case jsonField:
		e.text = *f.value
		e.multilineText(f.placeholder, "enter")
	case argumentField, addArgumentField:
		e.text = d.argument(f.arg)
		if f.arg == 0 {
			e.singleLine(f.placeholder)
		} else if needsArgumentLiteral(e.text) || strings.Count(e.text, "\n") >= maxInputLines {
			e.quote(e.text)
		} else {
			e.multilineText(f.placeholder, "alt+enter")
		}
	default:
		e.text = *f.value
		e.singleLine(f.placeholder)
	}
	e.widget.WithTheme(huh.ThemeFunc(editorTheme))
	return e
}

func (e *inlineEditor) singleLine(placeholder string) {
	e.widget = huh.NewInput().Prompt("").Placeholder(placeholder).Value(&e.text)
}

func (e *inlineEditor) multilineText(placeholder, newline string) {
	keys := huh.NewDefaultKeyMap()
	keys.Text.NewLine.SetKeys(newline)
	keys.Text.Next.SetEnabled(false)
	keys.Text.Submit.SetEnabled(false)
	keys.Text.Editor.SetEnabled(false)
	e.widget = huh.NewText().ExternalEditor(false).Placeholder(placeholder).Value(&e.text).WithKeyMap(keys)
	e.multiline = true
}

func (e *inlineEditor) quote(text string) {
	e.text = strconv.QuoteToASCII(text)
	e.quoted, e.multiline = true, false
	e.width, e.height = 0, 0
	e.singleLine("")
	e.widget.WithTheme(huh.ThemeFunc(editorTheme))
}
