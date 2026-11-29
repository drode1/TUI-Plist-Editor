package ui

import (
	"fmt"
	"strings"
	"unicode"

	tea "charm.land/bubbletea/v2"
	"charm.land/huh/v2"
	"charm.land/lipgloss/v2"
	"git.eremezov.ru/e.remezov/tui-plist-editor/internal/job"
	"git.eremezov.ru/e.remezov/tui-plist-editor/internal/locale"
	"github.com/charmbracelet/x/ansi"
)

const (
	minWidth  = 50
	minHeight = 12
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
	s.Focused.TextInput.Placeholder = muted
	return s
}()

func editorTheme(bool) *huh.Styles { return inlineStyles }

type layout struct {
	left, right, rows int
}

func (g layout) width() int { return g.right - 4 }

func (g layout) inlineWidth(f field) int {
	return g.width() - ansi.StringWidth(f.label()) - 4 // cursor prefix and ": "
}

func (m *model) layout() layout {
	width := max(minWidth, m.width)
	left := min(42, max(16, width*3/10))
	rows := max(minHeight, m.height) - 6
	if m.daemonWarning() != "" {
		rows--
	}
	return layout{left: left, right: width - left - 1, rows: rows}
}

func (m *model) fitEditor() {
	if m.editor == nil {
		return
	}
	g := m.layout()
	e := m.editor
	f := m.draft.fieldAt(m.fieldIndex)
	width := g.inlineWidth(f)
	stacked := width < 12
	if e.multiline && !stacked {
		stacked = strings.ContainsRune(e.text, '\n') || ansi.StringWidth(e.text) >= width
	}
	rows := 1
	if stacked {
		width = g.width() - 2
		if e.multiline {
			rows = wrappedRows(e.text, width, min(7, g.rows-sectionRows(m.fieldIndex, f)-1))
		}
	}
	resized := rows != e.height || stacked != e.stacked
	e.stacked = stacked
	if width != e.width {
		e.widget.WithWidth(width)
		e.width = width
	}
	if rows != e.height {
		if e.multiline {
			e.widget.WithHeight(rows)
		}
		e.height = rows
	}
	if resized {
		m.revealField()
	}
}

func wrappedRows(text string, width, limit int) int {
	rows := 0
	for line := range strings.SplitSeq(text, "\n") {
		rows += 1 + ansi.StringWidth(line)/width
		if rows >= limit {
			return limit
		}
	}
	return rows
}

// supportedSize is the single size criterion for the warning view and for every
// gate that starts a launchd action or opens a confirmation.
func (m *model) supportedSize() bool {
	return m.width >= minWidth && m.height >= minHeight
}

func (m *model) View() tea.View {
	t := m.lang.Text
	if !m.supportedSize() {
		view := tea.NewView(ansi.Truncate(t("Resize the window to at least 50 × 12", "Нужно окно от 50 × 12"), max(0, m.width), "…"))
		view.AltScreen = true
		return view
	}

	g := m.layout()
	hasRightFocus := m.inFields || m.doc != nil
	left := frame(fmt.Sprintf(t("YAML files (%d)", "Файлы YAML (%d)"), len(m.jobs)), t("● on · ○ off", "● вкл · ○ выкл"), m.fileLines(g), g.left, g.rows, !hasRightFocus)
	rightTitle, rightFooter, rightLines := m.rightPane(g)
	right := frame(rightTitle, rightFooter, rightLines, g.right, g.rows, hasRightFocus)
	help, actions := m.help()
	var status string
	if m.search != nil {
		status = m.search.input.View()
	} else {
		text, style := m.statusLine()
		status = style.Render(text)
	}
	footer := ""
	if text := m.daemonWarning(); text != "" {
		footer = ansi.Truncate(warning.Render(text), m.width, "…") + "\n"
	}
	footer += ansi.Truncate(status, m.width, "…") + "\n" +
		ansi.Truncate(help, m.width, "…") + "\n" + ansi.Truncate(actions, m.width, "…")
	mode := "NORMAL"
	if m.editor != nil {
		mode = "INSERT"
	}
	top := bold.Render("tui-plist-editor") + muted.Render("  /  launchd") + "  " + accent.Bold(true).Render(mode)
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
	filtering := m.search != nil && !m.inFields && m.search.query != ""
	if filtering {
		total, index = len(m.search.matches), m.search.cursor
		if total == 0 {
			return []string{muted.Render(m.lang.Text("No matching files", "Нет совпадений"))}
		}
	} else if m.draft != nil && m.draft.create {
		total, index, offset = total+1, index+1, 1
		if m.draftRow {
			index = 0
		}
	}
	if total == 0 {
		return []string{muted.Render(m.lang.Text("No YAML files", "Нет YAML-файлов")), "", m.lang.Text("n  New file", "n  Новый файл")}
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
			name := m.lang.Text("+ Draft", "+ Черновик")
			if label != "" {
				name = "+ " + fileName(label, g.left-13)
			}
			lines = append(lines, pointer+warning.Render(name))
			continue
		}
		jobIndex := row - offset
		if filtering {
			jobIndex = m.search.matches[row]
		}
		cfg := &m.jobs[jobIndex]
		status := muted.Render("○ ")
		if cfg.Enabled {
			status = green.Render("● ")
		}
		if jobIndex == m.index && m.draft.pending() && !m.draft.create {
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
	title = m.lang.Text("Parameters", "Параметры")
	if m.draft == nil {
		return title, "", []string{muted.Render(m.lang.Text("Select a file on the left or press n.", "Выберите файл слева или нажмите n."))}
	}
	title += " · " + m.draft.base.Job.Label + ".yaml"
	if m.draft.create {
		title = m.lang.Text("New YAML", "Новый YAML")
	}
	if m.draft.pending() {
		title += " *"
	}
	lines, footer = m.parameterLines(g)
	if count := len(m.draft.unfinished); count > 0 {
		inputs := fmt.Sprintf(m.lang.Text("! %d unfinished", "! незавершённых: %d"), count)
		if footer != "" {
			inputs += " · " + footer
		}
		footer = inputs
	}
	return title, footer, lines
}

// fieldSize counts visual rows, sharing the same geometry for navigation and rendering.
type fieldSize struct {
	values, headings int // Headings include one spacer before all but the first section.
	stacked          bool
}

func (s fieldSize) rows() int {
	n := s.values + s.headings
	if s.stacked {
		n++
	}
	return n
}

func sectionRows(i int, f field) int {
	switch {
	case f.section == "":
		return 0
	case i == 0:
		return 1
	default:
		return 2
	}
}

func (m *model) fieldSize(i int, f field, g layout) fieldSize {
	headings := sectionRows(i, f)
	if i == m.fieldIndex && m.editor != nil {
		return fieldSize{values: m.editor.height, headings: headings, stacked: m.editor.stacked}
	}
	n := max(1, len(f.lines))
	_, unfinished := m.draft.unfinished[f.inputKey()]
	if unfinished {
		n = 1
	}
	stacked := n > 1 || (unfinished || !f.adding() && f.kind != listField) && g.inlineWidth(f) < 12
	return fieldSize{values: n, headings: headings, stacked: stacked}
}

func (m *model) fieldBounds(g layout) (start, end, total int) {
	if m.draft == nil {
		return 0, 0, 0
	}
	selected := m.highlightedField()
	for i := range m.draft.fieldCount() {
		next := total + m.fieldSize(i, m.draft.fieldAt(i), g).rows()
		if i == selected {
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
	for i := range m.draft.fieldCount() {
		f := m.draft.fieldAt(i)
		size := m.fieldSize(i, f, g)
		start := offset
		offset += size.rows()
		if offset <= top {
			continue
		}
		if start >= end {
			break
		}
		if size.headings == 2 {
			if start >= top {
				lines = append(lines, "")
			}
			start++
		}
		if size.headings != 0 {
			if start >= top && start < end {
				lines = append(lines, accent.Bold(true).Render(f.section))
			}
			start++
		}
		input, unfinished := m.draft.unfinished[f.inputKey()]
		label := m.fieldLabel(i, f, unfinished)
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
			case unfinished:
				value = warning.Render(safeText(argumentDisplay(input.text)))
			case f.lines != nil:
				value = accent.Render(safeText(f.lines[y]))
			default:
				text, dim := f.display(m.draft)
				if dim && text == f.placeholder && text != "" {
					text = m.lang.Text("e.g. ", "например, ") + text
				}
				value = safeText(text)
				if dim {
					value = muted.Render(value)
				} else if f.kind == jsonField || f.kind == scopeField || f.kind == argumentField || f.kind == listEntryField {
					value = accent.Render(value)
				}
			}
			if size.stacked {
				lines = append(lines, "  "+value)
			} else if f.kind == listField || f.adding() && editLines == nil && !unfinished {
				lines = append(lines, label)
			} else {
				lines = append(lines, label+muted.Render(": ")+value)
			}
		}
	}
	return lines, rangeText(top, g.rows, total)
}

func (m *model) fieldLabel(i int, f field, unfinished bool) string {
	if m.inFields && m.highlightedField() == i {
		return accent.Bold(true).Render("▸ " + f.label())
	}
	if unfinished {
		return warning.Render("! " + f.label())
	}
	return "  " + f.label()
}

func rangeText(top, rows, total int) string {
	if total <= rows {
		return ""
	}
	return fmt.Sprintf("%d–%d / %d", top+1, min(top+rows, total), total)
}

func (m *model) daemonWarning() string {
	if cfg, ok := m.selected(); m.doc == nil && ok && cfg.Scope == job.Daemon {
		return m.lang.Text("Daemon may run as root. e applies now.", "Демон может запуститься от root. e применяет сразу.")
	}
	return ""
}

func (m *model) statusLine() (string, lipgloss.Style) {
	t := m.lang.Text
	switch {
	case m.busy:
		return t("Working…", "Выполняю операцию…"), muted
	case m.problem != nil:
		text := statusText.Replace(safeText(locale.ErrorText(m.lang, m.problem)))
		if m.editor == nil && m.doc == nil {
			return t("! details · ", "! детали · ") + text, failure
		}
		return text, failure
	case m.quitArmed:
		return m.notice, warning
	case m.notice != "":
		return m.notice, accent
	case m.inFields && m.doc == nil && m.draft != nil:
		f := m.draft.fieldAt(m.fieldIndex)
		if m.editor == nil {
			if input, ok := m.draft.unfinished[f.inputKey()]; ok {
				message := statusText.Replace(safeText(locale.ErrorText(m.lang, input.cause)))
				return t("Unfinished input: ", "Незавершённый ввод: ") + f.label() + ": " + message, warning
			}
		}
		return m.fieldHint(f), muted
	default:
		return "", muted
	}
}

func (m *model) fieldHint(f field) string {
	t := m.lang.Text
	if m.editor != nil && m.editor.quoted {
		return t("This value contains special characters. Edit it as a quoted string.", "В значении есть специальные символы. Редактируйте строку в кавычках.")
	}
	if f.kind != scopeField {
		return f.hint
	}
	scope := m.draft.base.Scope
	if m.editor != nil {
		scope = m.editor.scope
	}
	switch scope {
	case job.UserAgent:
		return t("user-agent: your GUI session. No sudo.", "user-agent: ваш GUI-сеанс. Без sudo.")
	case job.GlobalAgent:
		return t("global-agent: all GUI sessions. Requires sudo.", "global-agent: все GUI-сеансы. Нужен sudo.")
	default:
		return t("daemon: system domain. Requires sudo.", "daemon: системный домен. Нужен sudo.")
	}
}

func (m *model) help() (string, string) {
	t := m.lang.Text
	switch {
	case m.confirm != nil:
		return t("y confirm · n / Esc cancel", "y подтвердить · n / Esc отменить"), t("↑↓ / PgUp / PgDn scroll", "↑↓ / PgUp / PgDn прокрутить")
	case m.doc != nil:
		return t("Esc back · ↑↓ / PgUp / PgDn scroll", "Esc назад · ↑↓ / PgUp / PgDn прокрутить"), t("←→ scroll plist horizontally", "←→ горизонтальная прокрутка plist")
	case m.search != nil:
		return m.searchHelp()
	case m.editor != nil:
		keys := t("Esc keep input · Ctrl+S save YAML", "Esc оставить ввод · Ctrl+S сохранить YAML")
		f := m.draft.fieldAt(m.fieldIndex)
		switch {
		case f.kind == scopeField:
			return t("h/l or ←→ change Scope · Enter accept", "h/l или ←→ сменить область · Enter принять"), keys
		case f.kind == jsonField:
			return t("Enter newline · Tab accept · Ctrl+F format", "Enter новая строка · Tab принять · Ctrl+F формат"), keys
		case m.editor.multiline:
			return t("Enter accept · Alt+Enter newline · Tab next", "Enter принять · Alt+Enter новая строка · Tab дальше"), keys
		default:
			return t("Enter accept · Tab accept and advance", "Enter принять · Tab принять и дальше"), keys
		}
	default:
		navigation := t("i edit · / search · Tab pane · ↑↓ select", "i править · / поиск · Tab панели · ↑↓ выбор")
		if m.inFields {
			f := m.draft.fieldAt(m.fieldIndex)
			if _, unfinished := m.draft.unfinished[f.inputKey()]; unfinished {
				navigation = t("i finish · d discard input · ↑↓ select", "i исправить · d сбросить ввод · ↑↓ выбор")
			} else if f.clearable() {
				navigation = t("d clear · i edit · / search · ↑↓ select", "d очистить · i править · / поиск · ↑↓ выбор")
			}
		}
		if !m.inFields && m.draft != nil && m.draft.create {
			return navigation, t("Del delete saved file · Tab draft · Ctrl+S save", "Del удалить сохранённый · Tab черновик · Ctrl+S сохранить")
		}
		if m.draft.pending() {
			return navigation, t("Ctrl+S save · x discard · p plist", "Ctrl+S сохранить · x сбросить · p plist")
		}
		if m.inFields {
			return navigation, t("n new · p plist · e apply · r reload · q quit", "n новый · p plist · e применить · r обновить · q выход")
		}
		return navigation, t("Del delete · d disable · e apply · n new · r · q", "Del удалить · d отключить · e применить · n новый · r · q")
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
