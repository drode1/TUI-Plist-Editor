package ui

import (
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"git.eremezov.ru/e.remezov/tui-plist-editor/internal/job"
)

// Label, Scope and the ProgramArguments group lead the form. Search uses their positions.
const (
	programArgumentsField = 2
	executableField       = programArgumentsField + 1
)

// Bubbles v2 clips its textarea buffer after this many rows.
const maxInputLines = 10000

func (d *draft) fieldCount() int {
	n := len(d.fields)
	if d.base.Scope != job.Daemon {
		for d.fields[n-1].daemonOnly {
			n--
		}
	}
	for group := range listGroups {
		n += d.listCount(group) + 1
	}
	return n
}

func (d *draft) fieldAt(i int) field {
	for _, f := range d.fields {
		if i == 0 {
			return f
		}
		i--
		if f.kind == listField {
			entries := d.listCount(f.list)
			if i <= entries {
				return d.listRow(f.list, i, entries)
			}
			i -= entries + 1
		}
	}
	panic("field index out of range")
}

func (d *draft) argumentRow(index, count int) field {
	t := d.lang.Text
	f := field{kind: argumentField, list: argvList, index: index}
	switch index {
	case 0:
		f.name = t("[0] Executable", "[0] Программа")
		f.hint = t("Absolute path to the executable.", "Абсолютный путь к программе.")
		f.placeholder = "/usr/bin/true"
	case count:
		f.kind = addArgumentField
		f.name = t("+ Add argument", "+ Добавить аргумент")
		f.hint = t("One literal value, even if empty. Alt+Enter inserts a line break.", "Одно буквальное значение, в том числе пустое. Alt+Enter вставляет перевод строки.")
		f.placeholder = "--verbose"
	default:
		f.hint = t("One literal value. d or Delete removes it.", "Одно значение. d или Delete удаляет его.")
		f.placeholder = t("empty argument", "пустой аргумент")
	}
	return f
}

func (d *draft) argument(index int) string {
	if index < len(d.base.Job.ProgramArguments) {
		return d.base.Job.ProgramArguments[index]
	}
	return ""
}

func (d *draft) setArgument(index int, value string) {
	args := &d.base.Job.ProgramArguments
	owned := &d.ownsList[argvList]
	if index > len(*args) {
		// Keep argv[0] available for the executable even when arguments are entered first.
		*args = make([]string, index, index+1)
		*owned = true
	}
	if index == len(*args) || (*args)[index] != value {
		replaceOrAppend(args, owned, index, value)
	}
}

func (d *draft) removeArgument(index int) {
	args := &d.base.Job.ProgramArguments
	owned := &d.ownsList[argvList]
	original := d.origin.Job.ProgramArguments
	if len(*args) == 2 && (*args)[0] == "" && len(original) == 0 {
		*args, *owned = original, false
		return
	}
	removeAt(args, original, owned, index)
}

// Bubbles' textarea normalizes tabs and CR and drops other control runes.
// Show a reversible single-string representation when plain input cannot hold
// an existing argument. Ordinary arguments are not parsed as string literals.
func needsArgumentLiteral(s string) bool {
	return strings.ContainsFunc(s, func(r rune) bool {
		return r != '\n' && (unicode.IsControl(r) || r == utf8.RuneError)
	})
}

func argumentDisplay(s string) string {
	if strings.ContainsRune(s, '\n') || needsArgumentLiteral(s) {
		return strconv.Quote(s)
	}
	return s
}
