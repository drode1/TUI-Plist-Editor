// Package locale selects interface text in English or Russian.
package locale

import "strings"

// Language is an interface language. Its zero value is English.
type Language uint8

const (
	English Language = iota
	Russian
)

// Text returns the translation for l.
func (l Language) Text(en, ru string) string {
	if l == Russian {
		return ru
	}
	return en
}

// FromEnvironment selects a language from LC_ALL, LC_MESSAGES and LANG,
// in that order. The first nonempty setting wins, even if unsupported.
func FromEnvironment(lcAll, lcMessages, lang string) Language {
	for _, value := range [...]string{lcAll, lcMessages, lang} {
		if value == "" {
			continue
		}
		if i := strings.IndexAny(value, "_-.@"); i >= 0 {
			value = value[:i]
		}
		if strings.EqualFold(value, "ru") {
			return Russian
		}
		return English
	}
	return English
}
