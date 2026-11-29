package ui

import (
	"fmt"
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/huh/v2"
)

type paneSearch struct {
	input       *huh.Input
	query       string
	matches     []int
	cursor      int
	originalTop int
}

func (m *model) beginSearch() tea.Cmd {
	t := m.lang.Text
	placeholder := t("e.g. com.example.task.yaml", "например, com.example.task.yaml")
	if m.inFields {
		placeholder = t("e.g. Scope or /usr/bin/true", "например, Scope или /usr/bin/true")
	}
	s := &paneSearch{originalTop: m.top}
	s.input = huh.NewInput().Prompt("/ ").Placeholder(placeholder).Value(&s.query)
	s.input.WithTheme(huh.ThemeFunc(editorTheme))
	m.search = s
	m.fitSearch()
	return s.input.Focus()
}

func (m *model) fitSearch() {
	if m.search == nil {
		return
	}
	m.search.input.WithWidth(max(minWidth, m.width))
	m.previewSearch()
}

func (m *model) updateSearch(msg tea.Msg) tea.Cmd {
	s := m.search
	if key, ok := msg.(tea.KeyPressMsg); ok {
		switch name := key.String(); name {
		case "esc", "ctrl+c":
			m.restoreSearchTop()
			m.search = nil
			return nil
		case "enter":
			m.acceptSearch()
			return nil
		case "up", "down":
			if len(s.matches) != 0 {
				if name == "up" {
					s.cursor = max(0, s.cursor-1)
				} else {
					s.cursor = min(len(s.matches)-1, s.cursor+1)
				}
				m.previewSearch()
			}
			return nil
		}
	}
	before := s.query
	_, cmd := s.input.Update(msg)
	if before != s.query {
		m.matchSearch()
		m.previewSearch()
	}
	return cmd
}

func (m *model) matchSearch() {
	s := m.search
	s.cursor = 0
	s.matches = s.matches[:0]
	if s.query == "" {
		return
	}
	query := strings.ToLower(s.query)
	contains := func(text string) bool { return strings.Contains(strings.ToLower(text), query) }
	if !m.inFields {
		for i, cfg := range m.jobs {
			if contains(cfg.Job.Label + ".yaml") {
				s.matches = append(s.matches, i)
			}
		}
		return
	}
	cfg := &m.draft.base
	for i, value := range [...]string{cfg.Job.Label, string(cfg.Scope)} {
		if contains(m.draft.fieldAt(i).name) || contains(value) {
			s.matches = append(s.matches, i)
		}
	}
	if contains(m.draft.fieldAt(executableField).name) ||
		len(cfg.Job.ProgramArguments) > 0 && contains(cfg.Job.ProgramArguments[0]) {
		s.matches = append(s.matches, executableField)
	}
	for i := 1; i < len(cfg.Job.ProgramArguments); i++ {
		if contains(cfg.Job.ProgramArguments[i]) {
			s.matches = append(s.matches, executableField+i)
		}
	}
}

func (m *model) previewSearch() {
	if !m.inFields {
		return
	}
	if len(m.search.matches) == 0 {
		m.restoreSearchTop()
		return
	}
	m.revealField()
}

func (m *model) restoreSearchTop() {
	if m.inFields {
		m.top = min(m.search.originalTop, m.lastFieldTop(m.layout()))
	}
}

func (m *model) highlightedField() int {
	if m.inFields && m.search != nil && len(m.search.matches) != 0 {
		return m.search.matches[m.search.cursor]
	}
	return m.fieldIndex
}

func (m *model) acceptSearch() {
	s := m.search
	if s.query == "" {
		m.restoreSearchTop()
		m.search = nil
		return
	}
	if len(s.matches) == 0 {
		return
	}
	hit := s.matches[s.cursor]
	m.search = nil
	if m.inFields {
		m.fieldIndex = hit
		m.status("")
	} else if (hit != m.index || m.draft != nil && m.draft.create) && m.canLeave() {
		m.index = hit
		m.status("")
		m.resetDraft()
	}
}

func (m *model) searchHelp() (string, string) {
	t := m.lang.Text
	s := m.search
	var summary string
	switch {
	case !m.inFields && len(m.jobs) == 0:
		summary = t("No YAML files", "Нет YAML-файлов")
	case s.query == "":
		summary = t("Type to search", "Введите запрос")
	case len(s.matches) == 0:
		summary = t("No matches", "Нет совпадений")
	default:
		summary = fmt.Sprintf(t("Match %d of %d", "Совпадение %d из %d"), s.cursor+1, len(s.matches))
	}
	return summary, t("↑↓ select · Enter accept · Esc cancel", "↑↓ выбор · Enter принять · Esc отменить")
}
