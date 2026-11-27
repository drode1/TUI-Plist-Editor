package ui

import (
	"fmt"
	"strings"
	"unicode"

	tea "charm.land/bubbletea/v2"
)

func (m *model) formWidth() int  { return max(16, min(m.width, 100)) }
func (m *model) formHeight() int { return max(8, m.height-5) }
func (m *model) pageHeight() int { return max(1, m.height-7) }

func (m *model) View() tea.View {
	var b strings.Builder
	b.WriteString("tui-plist-editor\n\n")
	switch {
	case m.busy:
		b.WriteString("Выполняю операцию…")
	case m.doc != nil:
		m.doc.render(&b, m.width, m.pageHeight())
	case m.confirm != nil:
		b.WriteString(safeText(m.confirm.text(m.uid)))
	case m.form != nil:
		if m.draft.create {
			b.WriteString("Новое задание · Esc отменить\n\n")
		} else {
			cfg := &m.draft.base
			fmt.Fprintf(&b, "%s (%s) · Esc отменить\n\n", cfg.Job.Label, cfg.Scope)
		}
		b.WriteString(m.form.View())
	default:
		m.renderList(&b)
	}
	view := tea.NewView(b.String())
	view.AltScreen = true
	return view
}

func (m *model) renderList(b *strings.Builder) {
	fmt.Fprintf(b, "Задания (%d) · YAML\n", len(m.jobs))
	if len(m.jobs) == 0 {
		b.WriteString("Нет заданий. Нажмите n, чтобы создать.\n")
	} else {
		page := m.pageHeight()
		start := max(0, min(m.index-page+1, len(m.jobs)-page))
		for i, cfg := range m.jobs[start:min(start+page, len(m.jobs))] {
			cursor, status := " ", "выкл"
			if i+start == m.index {
				cursor = ">"
			}
			if cfg.Enabled {
				status = "вкл "
			}
			prefix := fmt.Sprintf("%s [%s] %-12s ", cursor, status, cfg.Scope)
			b.WriteString(prefix)
			b.WriteString(visible(cfg.Job.Label, 0, max(8, m.width-21)))
			b.WriteByte('\n')
		}
	}
	if m.notice != "" {
		b.WriteString(visible(m.notice, 0, m.width))
		b.WriteByte('\n')
	}
	b.WriteString("\n↑↓ выбор · n новое · Enter править · p plist · e применить · d отключить\nr перечитать · q выход")
}

type document struct {
	title      string
	lines      []string
	top, left  int
	maxColumns int
}

func newDocument(title, contents string) *document {
	lines := strings.Split(strings.ReplaceAll(safeText(strings.TrimSuffix(contents, "\n")), "\t", "  "), "\n")
	d := &document{title: title, lines: lines}
	for _, line := range lines {
		d.maxColumns = max(d.maxColumns, len(line))
	}
	return d
}

func (d *document) move(key string, height int) {
	switch key {
	case "up", "k":
		d.top--
	case "down", "j":
		d.top++
	case "pgup":
		d.top -= height
	case "pgdown":
		d.top += height
	case "home":
		d.top, d.left = 0, 0
	case "end":
		d.top = len(d.lines)
	case "left":
		d.left = max(0, d.left-8)
	case "right":
		d.left = min(max(0, d.maxColumns-1), d.left+8)
	}
	d.top = max(0, min(d.top, len(d.lines)-height))
}

func (d *document) render(b *strings.Builder, width, height int) {
	top := min(d.top, max(0, len(d.lines)-height))
	end := min(top+height, len(d.lines))
	fmt.Fprintf(b, "%s · %d–%d/%d\n\n", visible(d.title, 0, max(1, width-15)), top+1, end, len(d.lines))
	for _, line := range d.lines[top:end] {
		b.WriteString(visible(line, d.left, width))
		b.WriteByte('\n')
	}
	b.WriteString("\n↑↓/PgUp/PgDn прокрутить · ←→ столбцы · Esc назад")
}

// Never pass control sequences from files or subprocess diagnostics to the terminal.
func safeText(text string) string {
	return strings.Map(func(r rune) rune {
		if r == '\n' || r == '\t' || !unicode.IsControl(r) && !unicode.Is(unicode.Cf, r) {
			return r
		}
		return '�'
	}, text)
}

func visible(line string, skip, width int) string {
	start, col := 0, 0
	for i := range line {
		if col == skip {
			start = i
		}
		if col == skip+width {
			return line[start:i]
		}
		col++
	}
	if skip >= col {
		return ""
	}
	return line[start:]
}
