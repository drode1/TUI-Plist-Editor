package ui

import (
	"fmt"
	"strings"
	"unicode"

	tea "charm.land/bubbletea/v2"
	"charm.land/huh/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

const (
	minWidth  = 50
	minHeight = 12
	valueCol  = 25
)

var (
	bold    = lipgloss.NewStyle().Bold(true)
	muted   = lipgloss.NewStyle().Foreground(lipgloss.Color("8"))
	accent  = lipgloss.NewStyle().Foreground(lipgloss.Color("6"))
	green   = lipgloss.NewStyle().Foreground(lipgloss.Color("2"))
	warning = lipgloss.NewStyle().Foreground(lipgloss.Color("3"))
	failure = lipgloss.NewStyle().Foreground(lipgloss.Color("1"))
)

var statusText = strings.NewReplacer("\n", " · ", "\t", "  ")

var inlineStyles = func() *huh.Styles {
	s := huh.ThemeBase(false)
	s.Focused.Base = lipgloss.NewStyle()
	s.Focused.SelectedOption = accent.Bold(true)
	s.Focused.PrevIndicator = s.Focused.PrevIndicator.Foreground(lipgloss.Color("6"))
	s.Focused.NextIndicator = s.Focused.NextIndicator.Foreground(lipgloss.Color("6"))
	s.Focused.TextInput.Cursor = accent.Background(lipgloss.Color("6"))
	return s
}()

func editorTheme(bool) *huh.Styles { return inlineStyles }

type layout struct {
	left, right, rows int
}

func (g layout) width() int      { return g.right - 4 }
func (g layout) editorRows() int { return min(7, g.rows-2) }

func (m *model) layout() layout {
	width := max(minWidth, m.width)
	left := min(42, max(16, width*3/10))
	return layout{left: left, right: width - left - 1, rows: max(minHeight, m.height) - 6}
}

func (m *model) fitEditor() {
	if m.editor == nil {
		return
	}
	g := m.layout()
	width := g.width() - valueCol
	f := &m.draft.fields[m.fieldIndex]
	if f.kind == jsonField || g.width() < 43 {
		width = g.width() - 2
	}
	m.editor.widget.WithWidth(width)
	if f.kind == jsonField {
		m.editor.widget.WithHeight(g.editorRows())
	}
}

// supportedSize is the single size criterion for the warning view and for every
// gate that opens or executes a launchd confirmation.
func (m *model) supportedSize() bool {
	return m.width >= minWidth && m.height >= minHeight
}

func (m *model) View() tea.View {
	if !m.supportedSize() {
		view := tea.NewView(ansi.Truncate("Нужно окно от 50 × 12", max(0, m.width), "…"))
		view.AltScreen = true
		return view
	}

	g := m.layout()
	hasRightFocus := m.inFields || m.doc != nil
	left := frame(fmt.Sprintf("Файлы YAML (%d)", len(m.jobs)), "● вкл · ○ выкл", m.fileLines(g), g.left, g.rows, !hasRightFocus)
	rightTitle, rightFooter, rightLines := m.rightPane(g)
	right := frame(rightTitle, rightFooter, rightLines, g.right, g.rows, hasRightFocus)
	help, actions := m.help()
	status, style := m.statusLine()
	footer := style.Render(ansi.Truncate(status, m.width, "…")) + "\n" +
		ansi.Truncate(help, m.width, "…") + "\n" + ansi.Truncate(actions, m.width, "…")
	top := bold.Render("tui-plist-editor") + muted.Render("  /  launchd")
	view := tea.NewView(top + "\n" + lipgloss.JoinHorizontal(lipgloss.Top, left, " ", right) + "\n" + footer)
	view.AltScreen = true
	return view
}

func frame(title, footer string, lines []string, width, height int, focused bool) string {
	border := muted
	if focused {
		border = accent
	}
	edge := func(left, text, right string, alignRight bool) string {
		text = ansi.Truncate(text, width-4, "…")
		if text != "" {
			text = " " + bold.Render(text) + " "
		}
		fill := strings.Repeat("─", width-2-ansi.StringWidth(text))
		if alignRight {
			return border.Render(left+fill) + text + border.Render(right)
		}
		return border.Render(left) + text + border.Render(fill+right)
	}
	var b strings.Builder
	b.WriteString(edge("╭", title, "╮", false))
	l, r := border.Render("│ "), border.Render(" │")
	padding := strings.Repeat(" ", width-4)
	for i := range height {
		var line string
		if i < len(lines) {
			line = ansi.Truncate(lines[i], width-4, "…")
		}
		b.WriteByte('\n')
		b.WriteString(l)
		b.WriteString(line)
		b.WriteString(padding[:len(padding)-ansi.StringWidth(line)])
		b.WriteString(r)
	}
	b.WriteByte('\n')
	b.WriteString(edge("╰", footer, "╯", true))
	return b.String()
}

func (m *model) fileLines(g layout) []string {
	total, index, offset := len(m.jobs), m.index, 0
	if m.draft != nil && m.draft.create {
		total, index, offset = total+1, 0, 1
	}
	if total == 0 {
		return []string{muted.Render("Нет YAML-файлов"), "", "n  Новый файл"}
	}
	top := max(0, min(index-g.rows+1, total-g.rows))
	end := min(top+g.rows, total)
	lines := make([]string, 0, end-top)
	for row := top; row < end; row++ {
		pointer := "  "
		if row == index {
			pointer = accent.Render("▸ ")
		}
		if row < offset {
			label := m.draft.base.Job.Label
			name := "+ Черновик"
			if label != "" {
				name = "+ " + fileName(label, g.left-13)
			}
			lines = append(lines, pointer+warning.Render(name))
			continue
		}
		cfg := &m.jobs[row-offset]
		status := muted.Render("○ ")
		if cfg.Enabled {
			status = green.Render("● ")
		}
		if row == index && m.draft.pending() {
			status = warning.Render("* ")
		}
		label := fileName(cfg.Job.Label, g.left-13)
		if row == index {
			label = bold.Render(label)
		}
		lines = append(lines, pointer+status+label)
	}
	return lines
}

// Labels are ASCII reverse-DNS names. Preserve their identifying suffix.
func fileName(label string, width int) string {
	if len(label) > width {
		label = "…" + label[len(label)-width+1:]
	}
	return label + ".yaml"
}

func (m *model) rightPane(g layout) (title, footer string, lines []string) {
	if m.doc != nil {
		return m.doc.title, rangeText(m.doc.top, g.rows, len(m.doc.lines)), m.doc.visible(g)
	}
	if m.draft == nil {
		return "Параметры", "", []string{muted.Render("Выберите файл слева или нажмите n.")}
	}
	title = "Параметры · " + m.draft.base.Job.Label + ".yaml"
	if m.draft.create {
		title = "Новый YAML"
	}
	if m.draft.pending() {
		title += " *"
	}
	lines, footer = m.parameterLines(g)
	return title, footer, lines
}

// fieldSize counts visual rows, sharing the same geometry for navigation and rendering.
type fieldSize struct {
	values           int
	section, stacked bool
}

func (s fieldSize) rows() int {
	n := s.values
	if s.section {
		n++
	}
	if s.stacked {
		n++
	}
	return n
}

func (m *model) fieldSize(i int, g layout) fieldSize {
	f := &m.draft.fields[i]
	n := max(1, len(f.lines))
	if i == m.fieldIndex && m.editor != nil && f.kind == jsonField {
		n = g.editorRows()
	}
	return fieldSize{values: n, section: f.section != "", stacked: n > 1 || g.width() < 43}
}

func (m *model) fieldBounds(g layout) (start, end, total int) {
	if m.draft == nil {
		return 0, 0, 0
	}
	for i := range m.draft.fields {
		next := total + m.fieldSize(i, g).rows()
		if i == m.fieldIndex {
			start, end = total, next
		}
		total = next
	}
	return start, end, total
}

func (m *model) lastFieldTop(g layout) int {
	_, _, total := m.fieldBounds(g)
	return max(0, total-g.rows)
}

func (m *model) revealField() {
	g := m.layout()
	start, end, total := m.fieldBounds(g)
	m.top = min(m.top, max(0, total-g.rows))
	if start < m.top {
		m.top = start
	} else if bottom := min(end, start+g.rows); bottom > m.top+g.rows {
		m.top = bottom - g.rows
	}
}

func (m *model) parameterLines(g layout) ([]string, string) {
	_, _, total := m.fieldBounds(g)
	top := min(m.top, max(0, total-g.rows))
	end := min(top+g.rows, total)
	lines := make([]string, 0, end-top)
	offset := 0
	for i := range m.draft.fields {
		f := &m.draft.fields[i]
		size := m.fieldSize(i, g)
		start := offset
		offset += size.rows()
		if offset <= top {
			continue
		}
		if start >= end {
			break
		}
		if size.section {
			if start >= top {
				lines = append(lines, accent.Bold(true).Render(f.section))
			}
			start++
		}
		label := m.fieldLabel(i, f)
		var editLines []string
		if m.editor != nil && m.fieldIndex == i {
			editLines = strings.Split(m.editor.widget.View(), "\n")
		}
		if size.stacked {
			if start >= top && start < end {
				lines = append(lines, label)
			}
			start++
		}
		for y := max(0, top-start); y < min(size.values, end-start); y++ {
			var value string
			switch {
			case editLines != nil:
				if y < len(editLines) {
					value = editLines[y]
				}
			case f.lines != nil:
				value = accent.Render(safeText(f.lines[y]))
			default:
				value = safeText(f.display(m.draft))
				if value == "—" || f.locked(m.draft) {
					value = muted.Render(value)
				} else if f.kind == jsonField || f.kind == scopeField {
					value = accent.Render(value)
				}
			}
			if size.stacked {
				lines = append(lines, "  "+value)
			} else {
				lines = append(lines, label+strings.Repeat(" ", valueCol-ansi.StringWidth(label))+value)
			}
		}
	}
	return lines, rangeText(top, g.rows, total)
}

func (m *model) fieldLabel(i int, f *field) string {
	if m.inFields && m.fieldIndex == i {
		return accent.Bold(true).Render("▸ " + f.name)
	}
	name := f.name
	if f.locked(m.draft) {
		name = muted.Render(name)
	}
	return "  " + name
}

func rangeText(top, rows, total int) string {
	if total <= rows {
		return ""
	}
	return fmt.Sprintf("%d–%d / %d", top+1, min(top+rows, total), total)
}

func (m *model) statusLine() (string, lipgloss.Style) {
	switch {
	case m.busy:
		return "Выполняю операцию…", muted
	case m.problem != nil:
		text := statusText.Replace(safeText(m.problem.Error()))
		if m.editor == nil && m.doc == nil {
			const details = "! детали · "
			return details + text, failure
		}
		return text, failure
	case m.notice != "":
		return m.notice, accent
	case m.inFields && m.doc == nil && m.draft != nil:
		return m.draft.fields[m.fieldIndex].hint, muted
	default:
		return "", muted
	}
}

func (m *model) help() (string, string) {
	switch {
	case m.confirm != nil:
		return "y подтвердить · n / Esc отменить", "↑↓ / PgUp / PgDn прокрутить"
	case m.doc != nil:
		return "Esc назад · ↑↓ прокрутить · PgUp / PgDn страница", "←→ горизонтальная прокрутка plist"
	case m.editor != nil:
		if m.draft.fields[m.fieldIndex].kind == jsonField {
			return "Enter новая строка · Tab принять · Ctrl+F формат", "Ctrl+S сохранить YAML · Esc отменить поле"
		}
		return "Enter принять · Tab принять и дальше", "Ctrl+S сохранить YAML · Esc отменить поле"
	default:
		const navigation = "Tab панели · ↑↓ выбор · Enter править"
		if m.draft.pending() {
			return navigation, "Ctrl+S сохранить · x сбросить · p plist"
		}
		return navigation + " · n новый", "p plist · e применить · d отключить · r обновить · q"
	}
}

type document struct {
	title     string
	text      string // Original, sanitized text for wrapped documents.
	lines     []string
	top, left int
	columns   int
}

func newDocument(title, contents string, wrap bool) *document {
	text := strings.ReplaceAll(safeText(strings.TrimSuffix(contents, "\n")), "\t", "  ")
	d := &document{title: title}
	if wrap && text != "" {
		d.text = text
	} else {
		d.lines = strings.Split(text, "\n")
		for _, line := range d.lines {
			d.columns = max(d.columns, ansi.StringWidth(line))
		}
	}
	return d
}

func (d *document) resize(g layout) {
	if d.text != "" {
		d.lines = strings.Split(ansi.Hardwrap(d.text, g.width(), true), "\n")
	}
	d.clamp(g)
}

func (d *document) clamp(g layout) {
	d.top = max(0, min(d.top, len(d.lines)-g.rows))
	d.left = max(0, min(d.left, d.columns-g.width()))
}

func (d *document) move(key string, g layout) {
	switch key {
	case "up", "k":
		d.top--
	case "down", "j":
		d.top++
	case "pgup":
		d.top -= g.rows
	case "pgdown":
		d.top += g.rows
	case "home":
		d.top, d.left = 0, 0
	case "end":
		d.top = len(d.lines)
	case "left":
		d.left -= 8
	case "right":
		d.left += 8
	}
	d.clamp(g)
}

func (d *document) visible(g layout) []string {
	lines := d.lines[d.top:min(d.top+g.rows, len(d.lines))]
	if d.left == 0 {
		return lines
	}
	shifted := make([]string, len(lines))
	for i, line := range lines {
		shifted[i] = ansi.Cut(line, d.left, d.left+g.width())
	}
	return shifted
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
