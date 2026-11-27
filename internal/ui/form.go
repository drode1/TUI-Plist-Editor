package ui

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"charm.land/huh/v2"
	"git.eremezov.ru/e.remezov/tui-plist-editor/internal/job"
	"go.yaml.in/yaml/v3"
)

type draft struct {
	base   job.Config
	create bool

	argv, env, calendar, interval, keepAlive, watch, queue string
}

func newDraft(cfg job.Config, create bool) *draft {
	d := &draft{base: cfg, create: create}
	j := &cfg.Job
	if len(j.ProgramArguments) != 0 {
		d.argv = jsonText(j.ProgramArguments)
	}
	if len(j.EnvironmentVariables) != 0 {
		d.env = jsonText(j.EnvironmentVariables)
	}
	switch len(j.StartCalendarInterval) {
	case 0:
	case 1:
		d.calendar = jsonText(j.StartCalendarInterval[0])
	default:
		d.calendar = jsonText(j.StartCalendarInterval)
	}
	if j.StartInterval != nil {
		d.interval = strconv.Itoa(*j.StartInterval)
	}
	if j.KeepAlive != nil {
		value, _ := j.KeepAlive.MarshalYAML()
		d.keepAlive = jsonText(value)
	}
	if len(j.WatchPaths) != 0 {
		d.watch = jsonText(j.WatchPaths)
	}
	if len(j.QueueDirectories) != 0 {
		d.queue = jsonText(j.QueueDirectories)
	}
	return d
}

func jsonText(value any) string {
	data, _ := json.Marshal(value) // The form only formats strings, numbers, booleans and typed collections.
	return string(data)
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

func input(title, help, example string, value *string) *huh.Input {
	return huh.NewInput().Title(title).Description(help).Placeholder(example).Value(value)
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

func (d *draft) form(width, height int) *huh.Form {
	j := &d.base.Job
	var groups []*huh.Group
	if d.create {
		groups = append(groups, huh.NewGroup(
			input("Label", "Имя файла и идентификатор launchd", "com.example.task", &j.Label).Validate(job.ValidateLabel),
			huh.NewSelect[job.Scope]().Title("Область").Value(&d.base.Scope).Options(
				huh.NewOption("User agent - мой GUI-сеанс", job.UserAgent),
				huh.NewOption("Global agent - GUI-сеансы всех пользователей", job.GlobalAgent),
				huh.NewOption("Daemon - системный домен", job.Daemon),
			),
		).Title("Задание"))
	}
	groups = append(groups,
		huh.NewGroup(
			input("ProgramArguments", "Массив JSON. Первый элемент - абсолютный путь. Shell не используется.", `["/usr/bin/true", "один аргумент"]`, &d.argv).
				Validate(check(parseArguments)),
			input("WorkingDirectory", "Необязательный абсолютный путь", "/absolute/directory", &j.WorkingDirectory).
				Validate(optionalPath),
			input("EnvironmentVariables", "Словарь строк JSON. Не указывайте секреты.", `{"LANG":"en_US.UTF-8"}`, &d.env).
				Validate(check(parseJSON[map[string]string])),
		).Title("Команда и окружение"),
		huh.NewGroup(
			input("StartCalendarInterval", "Словарь или массив словарей JSON. Пропущенные поля - любое значение.", `[{"Hour":9,"Minute":0},{"Hour":18,"Minute":0}]`, &d.calendar).
				Validate(check(parseCalendar)),
			input("StartInterval", "Число секунд. Эта настройка независима от календаря.", "300", &d.interval).
				Validate(check(parseInterval)),
		).Title("Расписание"),
		huh.NewGroup(
			huh.NewConfirm().Title("RunAtLoad - запустить при загрузке").Value(&j.RunAtLoad).Affirmative("Да").Negative("Нет"),
			input("KeepAlive", "true, false или словарь условий JSON", `{"SuccessfulExit":false}`, &d.keepAlive).
				Validate(check(parseKeepAlive)),
		).Title("Условия запуска"),
		huh.NewGroup(
			input("WatchPaths", "Массив абсолютных путей. launchd может пропустить события.", `["/absolute/path"]`, &d.watch).
				Validate(check(parsePaths)),
			input("QueueDirectories", "Массив абсолютных путей. Запуск, пока каталог не пуст.", `["/absolute/queue"]`, &d.queue).
				Validate(check(parsePaths)),
		).Title("Файловые триггеры"),
		huh.NewGroup(
			input("StandardOutPath", "Необязательный абсолютный путь для stdout", "/absolute/stdout.log", &j.StandardOutPath).
				Validate(optionalPath),
			input("StandardErrorPath", "Необязательный абсолютный путь для stderr", "/absolute/stderr.log", &j.StandardErrorPath).
				Validate(optionalPath),
		).Title("Вывод"),
		huh.NewGroup(
			input("UserName", "Учётная запись демона. Если не задана, запускается от root.", "", &j.UserName),
			input("GroupName", "Группа демона. Если не задана, используется группа учётной записи.", "", &j.GroupName),
		).Title("Учётная запись демона").WithHideFunc(func() bool { return d.base.Scope != job.Daemon }),
	)
	return huh.NewForm(groups...).WithWidth(width).WithHeight(height)
}
