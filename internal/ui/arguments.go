package ui

import (
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"git.eremezov.ru/e.remezov/tui-plist-editor/internal/job"
)

// The executable is always listed. Further arguments and the add row are
// inserted just after it without rebuilding the other field descriptors.
const executableField = 2

// Bubbles v2 clips its textarea buffer after this many rows.
const maxInputLines = 10000

func (d *draft) argumentCount() int { return max(1, len(d.base.Job.ProgramArguments)) }

func (d *draft) fieldCount() int {
	n := len(d.fields)
	if d.base.Scope != job.Daemon {
		for d.fields[n-1].daemonOnly {
			n--
		}
	}
	n += d.argumentCount()
	for group := range listGroups {
		n += d.listCount(group) + 1
	}
	return n
}

func (d *draft) fieldAt(i int) field {
	if i <= executableField {
		return d.fields[i]
	}
	index := i - executableField
	count := d.argumentCount()
	switch {
	case index < count:
		return field{kind: argumentField, arg: index,
			hint:        d.lang.Text("One literal value. d or Delete removes it.", "Одно значение. d или Delete удаляет его."),
			placeholder: d.lang.Text("empty argument", "пустой аргумент")}
	case index == count:
		return field{kind: addArgumentField, arg: count,
			name:        d.lang.Text("+ Add argument", "+ Добавить аргумент"),
			hint:        d.lang.Text("One literal value, even if empty. Alt+Enter inserts a line break.", "Одно буквальное значение, в том числе пустое. Alt+Enter вставляет перевод строки."),
			placeholder: "--verbose"}
	}
	i -= executableField + count + 1
	for _, f := range d.fields[executableField+1:] {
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

func (d *draft) argument(index int) string {
	if index < len(d.base.Job.ProgramArguments) {
		return d.base.Job.ProgramArguments[index]
	}
	return ""
}

func (d *draft) setArgument(index int, value string) {
	args := &d.base.Job.ProgramArguments
	if index > len(*args) {
		// Keep argv[0] available for the executable even when arguments are entered first.
		*args = make([]string, index, index+1)
		d.ownsArgs = true
	}
	if index == len(*args) || (*args)[index] != value {
		replaceOrAppend(args, &d.ownsArgs, index, value)
	}
}

func (d *draft) removeArgument(index int) {
	args := &d.base.Job.ProgramArguments
	original := d.origin.Job.ProgramArguments
	if len(*args) == 2 && (*args)[0] == "" && len(original) == 0 {
		*args, d.ownsArgs = original, false
		return
	}
	removeAt(args, original, &d.ownsArgs, index)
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
