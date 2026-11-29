package ui

import (
	"maps"
	"slices"
	"strconv"
	"strings"

	"git.eremezov.ru/e.remezov/tui-plist-editor/internal/job"
	"git.eremezov.ru/e.remezov/tui-plist-editor/internal/locale"
)

type listGroup uint8

const (
	envList listGroup = iota
	calendarList
	watchList
	queueList
	argvList
	listGroups
)

func environmentKeys(variables map[string]string) []string {
	return slices.Sorted(maps.Keys(variables))
}

func (d *draft) listCount(group listGroup) int {
	j := &d.base.Job
	switch group {
	case envList:
		return len(d.envKeys)
	case calendarList:
		return len(j.StartCalendarInterval)
	case watchList:
		return len(j.WatchPaths)
	case queueList:
		return len(j.QueueDirectories)
	case argvList:
		return max(1, len(j.ProgramArguments))
	default:
		panic("unknown list group")
	}
}

func (d *draft) addListRow(row int) int {
	return row + d.listCount(d.fieldAt(row).list) + 1
}

func (d *draft) listRow(group listGroup, index, count int) field {
	if group == argvList {
		return d.argumentRow(index, count)
	}
	t := d.lang.Text
	f := field{kind: listEntryField, list: group, index: index}
	var addEN, addRU string
	switch group {
	case envList:
		addEN, addRU = "+ Add variable", "+ Добавить переменную"
		f.hint = t("NAME=value. The value may be empty or contain spaces and =.", "NAME=value. Значение может быть пустым или содержать пробелы и =.")
		f.placeholder = "LANG=en_US.UTF-8"
	case calendarList:
		addEN, addRU = "+ Add calendar rule", "+ Добавить правило"
		f.hint = t("Minute, Hour, Day, Weekday, Month. Use * alone for all times.", "Minute, Hour, Day, Weekday, Month. Одиночный * допускает любой момент.")
		f.placeholder = "Hour=9 Minute=0"
	case watchList:
		addEN, addRU = "+ Add watch path", "+ Добавить путь"
		f.hint = t("One absolute path to watch for changes.", "Один абсолютный путь для наблюдения за изменениями.")
		f.placeholder = "/path/to/watch"
	case queueList:
		addEN, addRU = "+ Add queue directory", "+ Добавить каталог"
		f.hint = t("One absolute path to a queue directory.", "Один абсолютный путь к каталогу очереди.")
		f.placeholder = "/path/to/queue"
	}
	if index == count {
		f.kind = listAddField
		f.name = t(addEN, addRU)
	}
	return f
}

func (d *draft) listText(group listGroup, index int) string {
	j := &d.base.Job
	switch group {
	case envList:
		name := d.envKeys[index]
		return name + "=" + j.EnvironmentVariables[name]
	case calendarList:
		return formatCalendarEntry(j.StartCalendarInterval[index])
	case watchList:
		return j.WatchPaths[index]
	case queueList:
		return j.QueueDirectories[index]
	default:
		panic("unknown list group")
	}
}

func (d *draft) saveListEntry(group listGroup, index int, text string) error {
	j := &d.base.Job
	owned := &d.ownsList[group]
	switch group {
	case envList:
		return d.saveEnvEntry(index, text)
	case calendarList:
		entry, err := parseCalendarEntry(text)
		if err != nil {
			return err
		}
		replaceOrAppend(&j.StartCalendarInterval, owned, index, entry)
	case watchList, queueList:
		if err := job.ValidatePath(text); err != nil {
			return err
		}
		paths := &j.WatchPaths
		if group == queueList {
			paths = &j.QueueDirectories
		}
		if index == len(*paths) || (*paths)[index] != text {
			replaceOrAppend(paths, owned, index, text)
		}
	}
	return nil
}

func (d *draft) clearListEntry(group listGroup, index int) {
	j, original := &d.base.Job, &d.origin.Job
	owned := &d.ownsList[group]
	switch group {
	case envList:
		if len(d.envKeys) == 1 {
			j.EnvironmentVariables = nil
			if len(original.EnvironmentVariables) == 0 {
				j.EnvironmentVariables = original.EnvironmentVariables
			}
			*owned = false
		} else {
			delete(d.ownEnv(), d.envKeys[index])
		}
		d.envKeys = slices.Delete(d.envKeys, index, index+1)
	case calendarList:
		removeAt(&j.StartCalendarInterval, original.StartCalendarInterval, owned, index)
	case watchList:
		removeAt(&j.WatchPaths, original.WatchPaths, owned, index)
	case queueList:
		removeAt(&j.QueueDirectories, original.QueueDirectories, owned, index)
	}
}

func replaceOrAppend[S ~[]E, E any](items *S, owned *bool, index int, value E) {
	if index == len(*items) {
		if !*owned {
			*items = slices.Clip(*items)
		}
		*items = append(*items, value)
	} else {
		if !*owned {
			*items = slices.Clone(*items)
		}
		(*items)[index] = value
	}
	*owned = true
}

func removeAt[S ~[]E, E any](items *S, original S, owned *bool, index int) {
	if len(*items) == 1 {
		// Preserve the original representation of an empty list after add then remove.
		*items = nil
		if len(original) == 0 {
			*items = original
		}
		*owned = false
		return
	}
	if !*owned {
		*items = slices.Clone(*items)
		*owned = true
	}
	*items = slices.Delete(*items, index, index+1)
}

func parseEnvEntry(text string) (name, value string, err error) {
	name, value, ok := strings.Cut(text, "=")
	if !ok {
		return "", "", locale.Errorf("enter a variable as NAME=value", "введите переменную в виде NAME=value")
	}
	return name, value, job.ValidateEnvironmentVariable(name, value)
}

func (d *draft) saveEnvEntry(index int, text string) error {
	name, value, err := parseEnvEntry(text)
	if err != nil {
		return err
	}
	variables := d.base.Job.EnvironmentVariables
	adding := index == len(d.envKeys)
	if !adding && d.envKeys[index] == name {
		if variables[name] != value {
			d.ownEnv()[name] = value
		}
		return nil
	}
	if _, exists := variables[name]; exists {
		return locale.Errorf("variable %q already exists", "переменная %q уже существует", name)
	}
	variables = d.ownEnv()
	if adding {
		d.envKeys = append(d.envKeys, name)
	} else {
		delete(variables, d.envKeys[index])
		d.envKeys[index] = name
	}
	variables[name] = value
	return nil
}

func (d *draft) ownEnv() map[string]string {
	variables := &d.base.Job.EnvironmentVariables
	if !d.ownsList[envList] {
		if *variables == nil {
			*variables = make(map[string]string)
		} else {
			*variables = maps.Clone(*variables)
		}
		d.ownsList[envList] = true
	}
	return *variables
}

type calendarPart struct {
	key   string
	value **int
}

func calendarParts(entry *job.Calendar) [5]calendarPart {
	return [5]calendarPart{
		{"Hour", &entry.Hour}, {"Minute", &entry.Minute}, {"Day", &entry.Day},
		{"Weekday", &entry.Weekday}, {"Month", &entry.Month},
	}
}

func parseCalendarEntry(text string) (job.Calendar, error) {
	var entry job.Calendar
	text = strings.TrimSpace(text)
	if text == "*" {
		return entry, nil
	}
	if text == "" {
		return entry, locale.Errorf("enter a calendar rule or * for all times", "введите правило календаря или * для любого момента")
	}
	parts := calendarParts(&entry)
	for token := range strings.FieldsSeq(text) {
		key, value, ok := strings.Cut(token, "=")
		if !ok {
			return job.Calendar{}, locale.Errorf("enter %q as Key=number", "укажите %q в виде Ключ=число", token)
		}
		var target **int
		for _, part := range parts {
			if key == part.key {
				target = part.value
				break
			}
		}
		if target == nil {
			return job.Calendar{}, locale.Errorf("unknown calendar key %q", "неизвестный ключ календаря %q", key)
		}
		if *target != nil {
			return job.Calendar{}, locale.Errorf("calendar key %q is repeated", "ключ календаря %q повторяется", key)
		}
		number, err := strconv.Atoi(value)
		if err != nil {
			return job.Calendar{}, locale.Errorf("%s: an integer is required", "%s: требуется целое число", key)
		}
		*target = &number
	}
	if err := (job.Schedule{entry}).Validate(); err != nil {
		return job.Calendar{}, err
	}
	return entry, nil
}

func formatCalendarEntry(entry job.Calendar) string {
	var buf [48]byte // All five keys and their longest valid values fit on the stack.
	text := buf[:0]
	for _, part := range calendarParts(&entry) {
		if *part.value == nil {
			continue
		}
		if len(text) != 0 {
			text = append(text, ' ')
		}
		text = append(text, part.key...)
		text = append(text, '=')
		text = strconv.AppendInt(text, int64(**part.value), 10)
	}
	if len(text) == 0 {
		return "*"
	}
	return string(text)
}
