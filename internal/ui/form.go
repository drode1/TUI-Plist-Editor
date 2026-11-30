package ui

import (
	"bytes"
	"encoding/json"
	"reflect"
	"strconv"
	"strings"

	"charm.land/huh/v2"
	"github.com/drode1/TUI-Plist-Editor/internal/job"
	"github.com/drode1/TUI-Plist-Editor/internal/locale"
	"go.yaml.in/yaml/v3"
)

type draft struct {
	base       job.Config
	origin     job.Config
	lang       locale.Language
	create     bool
	dirty      bool
	fields     []field
	envKeys    []string // Sorted on load. New and renamed entries keep their row.
	ownsList   [listGroups]bool
	unfinished map[inputKey]unfinishedInput

	draftText
	originalText draftText
}

type draftText struct {
	interval, keepAlive string
}

func newDraft(cfg job.Config, create bool, lang locale.Language) *draft {
	text := jobTexts(&cfg.Job)
	d := &draft{base: cfg, origin: cfg, create: create, lang: lang, draftText: text, originalText: text}
	d.envKeys = environmentKeys(cfg.Job.EnvironmentVariables)
	d.fields = fieldsFor(d)
	return d
}

// jobTexts serializes the fields that still use text in the draft.
func jobTexts(j *job.Job) (text draftText) {
	if j.StartInterval != nil {
		text.interval = strconv.Itoa(*j.StartInterval)
	}
	if j.KeepAlive != nil {
		value, _ := j.KeepAlive.MarshalYAML()
		text.keepAlive = jsonText(value)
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

func parseInterval(text string) (*int, error) {
	text = strings.TrimSpace(text)
	if text == "" {
		return nil, nil
	}
	seconds, err := strconv.Atoi(text)
	if err != nil || seconds <= 0 {
		return nil, locale.Errorf("enter a positive number of seconds", "нужно положительное целое число секунд")
	}
	return &seconds, nil
}

func parseKeepAlive(text string) (*job.KeepAlive, error) {
	if strings.TrimSpace(text) == "" {
		return nil, nil
	}
	data := []byte(text)
	if !json.Valid(data) {
		var raw json.RawMessage
		err := json.Unmarshal(data, &raw)
		return nil, locale.Errorf("invalid JSON: %s", "некорректный JSON: %s", err)
	}
	var keepAlive *job.KeepAlive
	if err := yaml.Unmarshal(data, &keepAlive); err != nil {
		return nil, err
	}
	if keepAlive != nil {
		if err := keepAlive.Validate(); err != nil {
			return nil, err
		}
	}
	return keepAlive, nil
}

func (d *draft) config() (job.Config, error) {
	cfg := d.base
	j := &cfg.Job
	var err error
	if j.StartInterval, err = parseInterval(d.interval); err != nil {
		return cfg, locale.Errorf("StartInterval: %s", "StartInterval: %s", err)
	}
	if j.KeepAlive, err = parseKeepAlive(d.keepAlive); err != nil {
		return cfg, err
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
	listField
	listEntryField
	listAddField
)

type field struct {
	name, section, hint, placeholder string
	kind                             fieldKind
	value                            *string
	validate                         func(string) error
	required, daemonOnly             bool
	lines                            []string // Multiline JSON, split only when the value changes.
	list                             listGroup
	index                            int // Descriptor index or list entry index.
}

// A row number changes as entries are added or removed. Input is instead
// attached to a descriptor or an entry within one collection.
type inputKey struct {
	kind  fieldKind
	list  listGroup
	index int
}

type unfinishedInput struct {
	text   string
	cause  error
	quoted bool
}

func (f field) inputKey() inputKey {
	key := inputKey{kind: f.kind, list: f.list, index: f.index}
	if f.adding() {
		key.index = 0 // The add row has the same identity at every collection length.
	}
	return key
}

func (d *draft) shiftInputAfterRemoval(f field) {
	if len(d.unfinished) == 0 {
		return
	}
	key := f.inputKey()
	for last := d.listCount(f.list) - 1; key.index < last; {
		next := key
		next.index++
		if input, ok := d.unfinished[next]; ok {
			d.unfinished[key] = input
		} else {
			delete(d.unfinished, key)
		}
		key = next
	}
	delete(d.unfinished, key)
}

func (d *draft) pending() bool {
	return d != nil && (d.create || d.dirty || len(d.unfinished) != 0)
}

func (d *draft) changed() bool {
	return d.draftText != d.originalText || !reflect.DeepEqual(d.base, d.origin)
}

func (f field) adding() bool {
	return f.kind == addArgumentField || f.kind == listAddField
}

func (f field) entry() bool { return f.kind == argumentField || f.kind == listEntryField }

func (f field) literal() bool {
	return f.kind == addArgumentField || f.kind == argumentField && f.index > 0 ||
		(f.kind == listEntryField || f.kind == listAddField) && f.list == envList
}

func (f field) clearable() bool {
	return f.kind == toggleField || f.kind == listEntryField || f.kind == argumentField && f.index > 0 ||
		f.value != nil && !f.required
}

func (f field) label() string {
	if f.kind == argumentField && f.index > 0 {
		return "[" + strconv.Itoa(f.index) + "]"
	}
	if f.kind == listEntryField {
		return "[" + strconv.Itoa(f.index+1) + "]"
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
		if value := d.argument(f.index); value != "" {
			return argumentDisplay(value), false
		}
		if f.index > 0 {
			return d.lang.Text("(empty)", "(пусто)"), true
		}
	case listEntryField:
		value := d.listText(f.list, f.index)
		if f.literal() {
			value = argumentDisplay(value)
		}
		return value, false
	case listField, addArgumentField, listAddField:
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

func (d *draft) saveField(row int, text string) error {
	f := d.fieldAt(row)
	switch f.kind {
	case argumentField, addArgumentField:
		if f.index == 0 {
			if err := job.ValidatePath(text); err != nil {
				return err
			}
		}
		d.setArgument(f.index, text)
		return nil
	case listEntryField, listAddField:
		return d.saveListEntry(f.list, f.index, text)
	case textField, jsonField:
		return d.fields[f.index].accept(text)
	default:
		return locale.Errorf("this field cannot be edited as text", "это поле нельзя редактировать как текст")
	}
}

func (d *draft) clearField(row int) bool {
	f := d.fieldAt(row)
	if !f.clearable() {
		return false
	}
	switch f.kind {
	case argumentField:
		d.shiftInputAfterRemoval(f)
		d.removeArgument(f.index)
	case toggleField:
		d.base.Job.RunAtLoad = false
	case listEntryField:
		d.shiftInputAfterRemoval(f)
		d.clearListEntry(f.list, f.index)
	default:
		*f.value = ""
		d.fields[f.index].lines = nil
	}
	return true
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
		{name: "DisplayName", hint: t("Optional name for this job in macOS Login Items. Does not change Label.", "Необязательное имя задания в объектах входа macOS. Не меняет Label."), placeholder: t("Photo Backup", "Резервная копия фото"), value: &j.DisplayName, validate: job.ValidateDisplayName},
		{name: "Scope", kind: scopeField},
		{name: "ProgramArguments", hint: t("Enter adds an argument. Select [0] to edit the executable.", "Enter добавляет аргумент. Путь к программе задаётся в строке [0]."), kind: listField, list: argvList},
		{name: "WorkingDirectory", hint: t("Directory the program starts in. Optional.", "Рабочий каталог при запуске. Необязательно."), placeholder: "/path/to/workdir", value: &j.WorkingDirectory, validate: optionalPath},
		{name: "EnvironmentVariables", hint: t("One NAME=value per entry. Do not put secrets here.", "Одна строка NAME=value на переменную. Не указывайте секреты."), kind: listField, list: envList},
		{name: "StartCalendarInterval", section: t("SCHEDULE AND TRIGGERS", "РАСПИСАНИЕ И ТРИГГЕРЫ"), hint: t("One rule per entry. Omit a key for any value. Use * for an all-wildcard rule.", "Одно правило на строку. Пропущенный ключ допускает любое значение. Знак * разрешает все значения."), kind: listField, list: calendarList},
		{name: "StartInterval", hint: t("Repeat every N seconds. Independent of calendar times.", "Повтор через N секунд. Не зависит от календаря."), placeholder: "300", value: &d.interval, validate: check(parseInterval)},
		{name: "RunAtLoad", hint: t("Start once when launchd loads the job. Enter toggles it.", "Запустить при загрузке задания. Enter переключает."), kind: toggleField},
		{name: "KeepAlive", hint: t("Keep the job running: true, false, or restart conditions.", "Поддерживать работу: true, false или условия перезапуска."), placeholder: `{"SuccessfulExit":false}`, kind: jsonField, value: &d.keepAlive, validate: check(parseKeepAlive)},
		{name: "WatchPaths", hint: t("Start on changes to these paths. Events can be missed.", "Запуск при изменении путей. События могут пропускаться."), kind: listField, list: watchList},
		{name: "QueueDirectories", hint: t("Run while any listed directory is not empty.", "Работать, пока хотя бы один каталог не пуст."), kind: listField, list: queueList},
		{name: "StandardOutPath", section: t("OUTPUT", "ВЫВОД"), hint: t("Write stdout to this file. Use an absolute path.", "Сохранять stdout в файл. Нужен абсолютный путь."), placeholder: "/path/to/stdout.log", value: &j.StandardOutPath, validate: optionalPath},
		{name: "StandardErrorPath", hint: t("Write stderr to this file. Use an absolute path.", "Сохранять stderr в файл. Нужен абсолютный путь."), placeholder: "/path/to/stderr.log", value: &j.StandardErrorPath, validate: optionalPath},
		// Scope-dependent fields must stay at the end of the descriptor list.
		{name: "UserName", section: t("ACCOUNT", "УЧЁТНАЯ ЗАПИСЬ"), hint: t("Run a daemon as this user. Defaults to root.", "Пользователь, от которого запускается демон. По умолчанию root."), placeholder: "_www", value: &j.UserName, daemonOnly: true},
		{name: "GroupName", hint: t("Daemon group. Defaults to the user's primary group.", "Группа демона. По умолчанию основная группа пользователя."), placeholder: "wheel", value: &j.GroupName, daemonOnly: true},
	}
	for i := range fields {
		fields[i].index = i
		fields[i].split()
	}
	return fields
}

var scopeOrder = [...]job.Scope{job.UserAgent, job.GlobalAgent, job.Daemon}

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
	if f.kind == scopeField {
		keys := huh.NewDefaultKeyMap()
		e.scope = d.base.Scope
		keys.Select.Filter.SetEnabled(false)
		keys.Select.Left.SetKeys("h", "left")
		keys.Select.Right.SetKeys("l", "right")
		var options [len(scopeOrder)]huh.Option[job.Scope]
		for i, scope := range scopeOrder {
			options[i] = huh.NewOption(string(scope), scope)
		}
		selectScope := huh.NewSelect[job.Scope]().Options(options[:]...).Value(&e.scope)
		selectScope.WithKeyMap(keys)
		e.widget = selectScope.Inline(true)
	} else {
		input, unfinished := d.unfinished[f.inputKey()]
		if unfinished {
			e.text, e.quoted = input.text, input.quoted
		} else {
			switch f.kind {
			case argumentField:
				e.text = d.argument(f.index)
			case listEntryField:
				e.text = d.listText(f.list, f.index)
			case textField, jsonField:
				e.text = *f.value
			}
		}
		switch {
		case e.quoted:
			e.singleLine("")
		case f.kind == jsonField:
			e.multilineText(f.placeholder, "enter")
		case !f.literal():
			e.singleLine(f.placeholder)
		case needsArgumentLiteral(e.text) || strings.Count(e.text, "\n") >= maxInputLines:
			e.quote(e.text)
		default:
			e.multilineText(f.placeholder, "alt+enter")
		}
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
