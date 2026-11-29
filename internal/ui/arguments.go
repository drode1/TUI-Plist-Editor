package ui

import (
	"slices"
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
	return n + d.argumentCount()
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
			hint:        d.lang.Text("Enter adds one value, even if it contains spaces or is empty.", "Enter добавляет одно значение, в том числе с пробелами или пустое."),
			placeholder: d.lang.Text("e.g. --verbose", "например, --verbose")}
	default:
		return d.fields[i-count]
	}
}

// descriptorIndex maps a static row past the arguments back to its field.
func (d *draft) descriptorIndex(row int) int {
	if row > executableField {
		return row - d.argumentCount()
	}
	return row
}

func (d *draft) argument(index int) string {
	if index < len(d.base.Job.ProgramArguments) {
		return d.base.Job.ProgramArguments[index]
	}
	return ""
}

func (d *draft) setArgument(index int, value string) {
	args := d.base.Job.ProgramArguments
	if index == len(args) {
		if !d.ownsArgs {
			args = slices.Clip(args)
		}
		d.base.Job.ProgramArguments = append(args, value)
		d.ownsArgs = true
	} else if args[index] != value {
		d.ownArguments()[index] = value
	}
}

func (d *draft) removeArgument(index int) {
	d.base.Job.ProgramArguments = slices.Delete(d.ownArguments(), index, index+1)
}

func (d *draft) ownArguments() []string {
	if !d.ownsArgs {
		d.base.Job.ProgramArguments = slices.Clone(d.base.Job.ProgramArguments)
		d.ownsArgs = true
	}
	return d.base.Job.ProgramArguments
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
