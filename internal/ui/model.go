package ui

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/huh/v2"
	"git.eremezov.ru/e.remezov/tui-plist-editor/internal/job"
	"git.eremezov.ru/e.remezov/tui-plist-editor/internal/locale"
)

type Manager interface {
	Target(job.Config) (string, error)
	Apply(context.Context, job.Config, bool) error
}

type model struct {
	ctx     context.Context
	store   job.Store
	manager Manager
	uid     int
	lang    locale.Language

	jobs          []job.Config
	index         int
	width, height int
	busy          bool
	inFields      bool
	fieldIndex    int
	top           int
	notice        string
	problem       error
	draft         *draft
	editor        *inlineEditor
	search        *paneSearch
	confirm       *request
	doc           *document
}

type loaded struct {
	jobs  []job.Config
	label string
	err   error
}

type changed struct {
	label, notice string
	err           error
}

type authenticated struct{ err error }

func New(ctx context.Context, store job.Store, manager Manager, uid int, lang locale.Language) tea.Model {
	return &model{ctx: ctx, store: store, manager: manager, uid: uid, lang: lang, width: 80, height: 24, busy: true}
}

func (m *model) Init() tea.Cmd { return m.load("") }

func (m *model) load(label string) tea.Cmd {
	m.busy = true
	return func() tea.Msg {
		jobs, err := m.store.List()
		return loaded{jobs: jobs, label: label, err: err}
	}
}

func (m *model) selected() (job.Config, bool) {
	if len(m.jobs) == 0 {
		return job.Config{}, false
	}
	return m.jobs[m.index], true
}

func (m *model) status(text string) {
	m.notice, m.problem = text, nil
}

func (m *model) showError(err error) {
	m.notice, m.problem = "", err
}

func (m *model) resetDraft() {
	m.editor, m.draft = nil, nil
	m.fieldIndex, m.top = 0, 0
	if cfg, ok := m.selected(); ok {
		m.draft = newDraft(cfg, false, m.lang)
	} else {
		m.inFields = false
	}
}

func (m *model) openDocument(title, text string, wrap bool) {
	m.doc = newDocument(title, text, wrap)
	m.doc.resize(m.layout())
}

func (m *model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		m.fitEditor()
		if m.confirm != nil && !m.supportedSize() {
			m.confirm, m.doc = nil, nil
		}
		if m.doc != nil {
			m.doc.resize(m.layout())
		}
		if m.search != nil {
			m.fitSearch()
		} else {
			m.revealField()
		}
		return m, nil
	case loaded:
		m.busy = false
		m.jobs = msg.jobs
		m.index = max(0, min(m.index, len(m.jobs)-1))
		for i, cfg := range m.jobs {
			if cfg.Job.Label == msg.label {
				m.index = i
				break
			}
		}
		m.resetDraft()
		if msg.err != nil {
			m.showError(msg.err)
		}
		return m, nil
	case changed:
		m.busy = false
		m.confirm, m.doc = nil, nil
		if msg.err != nil {
			m.showError(msg.err)
			return m, nil
		}
		m.inFields = false
		m.status(msg.notice)
		return m, m.load(msg.label)
	case authenticated:
		if msg.err != nil {
			m.busy = false
			m.confirm, m.doc = nil, nil
			m.showError(locale.Errorf("sudo did not grant access: %s", "sudo не предоставил доступ: %s", msg.err))
			return m, nil
		}
		if m.confirm == nil {
			// The window shrank below the supported size while sudo was asking.
			m.busy = false
			return m, nil
		}
		return m, m.apply(*m.confirm)
	case tea.KeyPressMsg:
		if m.busy {
			return m, nil
		}
		if m.search != nil {
			return m, m.updateSearch(msg)
		}
		key := msg.String()
		if key == "ctrl+c" {
			if m.canLeave() {
				return m, tea.Quit
			}
			return m, nil
		}
		if m.doc != nil {
			return m, m.documentKey(key)
		}
		if m.editor != nil {
			return m, m.editorKey(msg)
		}
		return m, m.screenKey(key)
	}
	if m.search != nil && !m.busy {
		return m, m.updateSearch(msg)
	}
	if m.editor != nil && !m.busy {
		return m, m.updateEditor(msg)
	}
	return m, nil
}

func (m *model) canLeave() bool {
	if m.draft.pending() || m.editor != nil {
		if m.editor != nil {
			m.status(m.lang.Text("Ctrl+S save YAML · Esc cancel input", "Ctrl+S сохранить YAML · Esc отменить ввод"))
		} else {
			m.status(m.lang.Text("Unsaved draft: Ctrl+S save · x discard", "Есть черновик: Ctrl+S сохранить · x сбросить"))
		}
		return false
	}
	return true
}

func (m *model) screenKey(key string) tea.Cmd {
	if (key == "j" || key == "l") && m.inFields && m.draft.fieldAt(m.fieldIndex).kind == scopeField {
		step := -1
		if key == "l" {
			step = 1
		}
		m.draft.cycleScope(step)
		m.status("")
		m.revealField()
		return nil
	}
	switch key {
	case "/":
		return m.beginSearch()
	case "q":
		if m.canLeave() {
			return tea.Quit
		}
	case "n":
		if m.canLeave() {
			m.draft = newDraft(job.Config{Scope: job.UserAgent}, true, m.lang)
			m.fieldIndex, m.top, m.inFields = 0, 0, true
			return m.beginEditor()
		}
	case "ctrl+s":
		return m.save()
	case "x":
		if m.draft.pending() {
			m.resetDraft()
			m.status(m.lang.Text("Draft discarded.", "Черновик сброшен."))
		}
	case "r":
		if m.canLeave() {
			cfg, _ := m.selected()
			m.status("")
			return m.load(cfg.Job.Label)
		}
	case "p":
		m.preview()
	case "e":
		m.beginRequest(enableJob)
	case "d", "delete", "backspace":
		switch {
		case m.inFields:
			m.clearValue()
		case key == "d":
			m.beginRequest(disableJob)
		default:
			m.beginRequest(deleteJob)
		}
	case "!":
		if m.problem != nil {
			m.openDocument(m.lang.Text("Error", "Ошибка"), locale.ErrorText(m.lang, m.problem), true)
		}
	case "tab", "shift+tab":
		m.focusFields(!m.inFields)
	case "esc", "left", "h":
		m.focusFields(false)
	case "right", "l":
		m.focusFields(true)
	case "enter":
		m.focusFields(true)
		if m.inFields {
			return m.beginEditor()
		}
	default:
		if m.inFields {
			m.moveFields(key)
		} else {
			m.moveFiles(key)
		}
	}
	return nil
}

func (m *model) focusFields(on bool) {
	m.inFields = on && m.draft != nil
	if m.inFields {
		m.revealField()
	}
}

func (m *model) moveFiles(key string) {
	index := m.index
	switch key {
	case "up", "k":
		index--
	case "down", "j":
		index++
	case "pgup":
		index -= m.layout().rows
	case "pgdown":
		index += m.layout().rows
	case "home":
		index = 0
	case "end":
		index = len(m.jobs) - 1
	default:
		return
	}
	index = max(0, min(index, len(m.jobs)-1))
	if index != m.index && m.canLeave() {
		m.index = index
		m.status("")
		m.resetDraft()
	}
}

func (m *model) moveFields(key string) {
	g := m.layout()
	switch key {
	case "pgup":
		m.top = max(0, m.top-g.rows)
		return
	case "pgdown":
		m.top = min(m.top+g.rows, m.lastFieldTop(g))
		return
	case "up", "k":
		m.fieldIndex = max(0, m.fieldIndex-1)
	case "down", "j":
		m.fieldIndex = min(m.fieldIndex+1, m.draft.fieldCount()-1)
	case "home":
		m.fieldIndex = 0
	case "end":
		m.fieldIndex = m.draft.fieldCount() - 1
	default:
		return
	}
	m.status("")
	m.revealField()
}

func (m *model) clearValue() {
	d := m.draft
	f := d.fieldAt(m.fieldIndex)
	switch {
	case f.kind == argumentField && f.arg > 0:
		d.removeArgument(f.arg)
	case f.kind == toggleField:
		d.base.Job.RunAtLoad = false
	case f.value != nil && !f.required:
		*f.value = ""
		d.fields[d.descriptorIndex(m.fieldIndex)].lines = nil
	default:
		return
	}
	d.dirty = d.changed()
	m.status("")
	m.revealField()
}

func (m *model) beginEditor() tea.Cmd {
	f := m.draft.fieldAt(m.fieldIndex)
	if f.locked(m.draft) {
		m.status(m.lang.Text("Enter the executable path first.", "Сначала укажите путь к программе."))
		m.revealField()
		return nil
	}
	m.status("")
	if f.kind == toggleField {
		m.draft.base.Job.RunAtLoad = !m.draft.base.Job.RunAtLoad
		m.draft.dirty = m.draft.changed()
		m.revealField()
		return nil
	}
	m.editor = newEditor(f, m.draft)
	m.fitEditor()
	return m.editor.widget.Focus()
}

func (m *model) updateEditor(msg tea.Msg) tea.Cmd {
	if paste, ok := msg.(tea.PasteMsg); ok {
		m.status("")
		f := m.draft.fieldAt(m.fieldIndex)
		if f.kind == argumentField || f.kind == addArgumentField {
			switch {
			case f.arg == 0 && (strings.ContainsRune(paste.Content, '\n') || needsArgumentLiteral(paste.Content)):
				m.showError(fmt.Errorf("%s", m.lang.Text("Paste a single absolute executable path.", "Вставьте один абсолютный путь к программе.")))
				return nil
			case f.arg > 0 && (needsArgumentLiteral(paste.Content) || strings.Count(paste.Content, "\n")+strings.Count(m.editor.text, "\n") >= maxInputLines):
				if m.editor.text != "" {
					m.showError(fmt.Errorf("%s", m.lang.Text("Paste special characters into an empty argument.", "Вставляйте специальные символы в пустой аргумент.")))
					return nil
				}
				m.editor.quote(paste.Content)
				m.fitEditor()
				return m.editor.widget.Focus()
			}
		}
	}
	before := m.editor.text
	_, cmd := m.editor.widget.Update(msg) // huh fields update their bound value in place.
	if m.editor.text != before {
		m.fitEditor()
	}
	return cmd
}

func (m *model) editorKey(msg tea.KeyPressMsg) tea.Cmd {
	f := m.draft.fieldAt(m.fieldIndex)
	switch msg.String() {
	case "esc":
		m.editor = nil
		m.status("")
		m.revealField()
		return nil
	case "ctrl+s":
		return m.save()
	case "tab", "shift+tab":
		if m.acceptEditor() {
			if msg.String() == "tab" {
				m.moveFields("down")
			} else {
				m.moveFields("up")
			}
		}
		return nil
	case "enter":
		if f.kind != jsonField {
			if m.acceptEditor() && f.kind == addArgumentField {
				m.moveFields("down")
			}
			return nil
		}
	case "ctrl+f":
		if f.kind == jsonField {
			formatted, err := formatJSON(m.editor.text)
			if err != nil {
				m.showError(fmt.Errorf("%s: %w", m.lang.Text("Invalid JSON", "Некорректный JSON"), err))
				return nil
			}
			m.editor.text = formatted
			m.editor.widget.(*huh.Text).Value(&m.editor.text)
			m.fitEditor()
			m.status(m.lang.Text("JSON formatted.", "JSON отформатирован."))
			return nil
		}
	}
	m.status("")
	return m.updateEditor(msg)
}

func (m *model) acceptEditor() bool {
	if m.editor == nil {
		return true
	}
	d := m.draft
	f := d.fieldAt(m.fieldIndex)
	var err error
	switch f.kind {
	case scopeField:
		d.base.Scope = m.editor.scope
	case argumentField, addArgumentField:
		text := m.editor.text
		if m.editor.quoted {
			text, err = strconv.Unquote(text)
		}
		if err == nil && f.validate != nil {
			err = f.validate(text)
		}
		if err == nil {
			d.setArgument(f.arg, text)
		}
	default:
		err = d.fields[d.descriptorIndex(m.fieldIndex)].accept(m.editor.text)
	}
	if err != nil {
		m.showError(locale.Errorf("%s: invalid value: %s", "%s: неверное значение: %s", f.label(), err))
		return false
	}
	d.dirty = d.changed()
	m.editor = nil
	m.status("")
	m.revealField()
	return true
}

func (m *model) save() tea.Cmd {
	if !m.acceptEditor() || !m.draft.pending() {
		return nil
	}
	cfg, err := m.draft.config()
	if err != nil {
		m.showError(err)
		return nil
	}
	create := m.draft.create
	if !create && (cfg.Scope != m.draft.origin.Scope || cfg.Job.Label != m.draft.origin.Job.Label) {
		m.beginMove(cfg)
		return nil
	}
	m.busy = true
	return func() tea.Msg {
		notice := m.lang.Text("YAML saved. Press e to apply it to launchd.", "YAML сохранён. e применяет его в launchd.")
		return changed{label: cfg.Job.Label, notice: notice, err: m.store.Save(cfg, create)}
	}
}

func (m *model) preview() {
	if m.draft == nil {
		return
	}
	cfg, err := m.draft.config()
	if err != nil {
		m.showError(err)
		return
	}
	data, err := job.Plist(cfg, m.uid)
	if err != nil {
		m.showError(err)
		return
	}
	m.openDocument(cfg.Job.Label+".plist", string(data), false)
}

func (m *model) documentKey(key string) tea.Cmd {
	if m.confirm != nil {
		switch key {
		case "esc", "n", "q":
			m.confirm, m.doc = nil, nil
		case "y":
			if m.supportedSize() {
				return m.confirmRequest()
			}
		default:
			m.doc.move(key, m.layout())
		}
	} else if key == "esc" || key == "q" {
		m.doc = nil
	} else {
		m.doc.move(key, m.layout())
	}
	return nil
}
