package locale

import (
	"fmt"
	"strings"
)

// Errorf keeps both translations and the original causes until presentation.
func Errorf(en, ru string, args ...any) error {
	return &message{en: en, ru: ru, args: args}
}

type message struct {
	en, ru string
	args   []any
}

func (m *message) Error() string { return m.text(Russian) }

func (m *message) Unwrap() []error {
	var causes []error
	for _, arg := range m.args {
		if err, ok := arg.(error); ok {
			causes = append(causes, err)
		}
	}
	return causes
}

func (m *message) text(lang Language) string {
	args := make([]any, len(m.args))
	for i, arg := range m.args {
		if err, ok := arg.(error); ok {
			args[i] = ErrorText(lang, err)
		} else {
			args[i] = arg
		}
	}
	return fmt.Sprintf(lang.Text(m.en, m.ru), args...)
}

// ErrorText translates application messages and leaves external diagnostics intact.
func ErrorText(lang Language, err error) string {
	if m, ok := err.(*message); ok {
		return m.text(lang)
	}
	if joined, ok := err.(interface{ Unwrap() []error }); ok {
		var parts []string
		for _, cause := range joined.Unwrap() {
			parts = append(parts, ErrorText(lang, cause))
		}
		return strings.Join(parts, "\n")
	}
	return err.Error()
}
