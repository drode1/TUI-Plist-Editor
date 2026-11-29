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
	draftRow      bool // The left cursor is on the new draft, not jobs[index].
	width, height int
	busy          bool
	inFields      bool
	fieldIndex    int
	top           int
	notice        string
	problem       error
	draft         *draft
	editor        *inlineEditor
	inserting     bool
	search        *paneSearch
	confirm       *request
	authRequest   *request
	doc           *document
}

type loaded struct {
	jobs      []job.Config
	label     string
	keepDraft bool
	err       error
}

type changed struct {
	label, notice string
	keepDraft     bool
	err           error
}

type authenticated struct{ err error }

func New(ctx context.Context, store job.Store, manager Manager, uid int, lang locale.Language) tea.Model {
	return &model{ctx: ctx, store: store, manager: manager, uid: uid, lang: lang, width: 80, height: 24, busy: true}
}

func (m *model) Init() tea.Cmd { return m.load("", false) }

func (m *model) load(label string, keepDraft bool) tea.Cmd {
	m.busy = true
	return func() tea.Msg {
		jobs, err := m.store.List()
		return loaded{jobs: jobs, label: label, keepDraft: keepDraft, err: err}
	}
}

func (m *model) selected() (job.Config, bool) {
	if m.draftRow || len(m.jobs) == 0 {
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
	m.draftRow, m.inserting = false, false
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
		if !m.supportedSize() {
			m.authRequest = nil
			if m.confirm != nil {
				m.confirm, m.doc = nil, nil
			}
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
		if msg.keepDraft {
			m.draftRow = len(m.jobs) == 0
		} else {
			m.resetDraft()
		}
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
		return m, m.load(msg.label, msg.keepDraft)
	case authenticated:
		req := m.authRequest
		m.authRequest = nil
		if req == nil {
			// The window became too small to show the active job during sudo.
			m.busy = false
			return m, nil
		}
		if msg.err != nil {
			m.busy = false
			m.confirm, m.doc = nil, nil
			m.showError(locale.Errorf("sudo did not grant access: %s", "sudo не предоставил доступ: %s", msg.err))
			return m, nil
		}
		return m, m.apply(*req)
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
		if m.inserting {
			return m, m.editorKey(msg)
		}
		return m, m.screenKey(key)
	}
	if m.search != nil && !m.busy {
		return m, m.updateSearch(msg)
	}
	if m.inserting && !m.busy {
		return m, m.updateEditor(msg)
	}
	return m, nil
}

func (m *model) canLeave() bool {
	if m.draft.pending() || m.editor != nil {
		if m.inserting {
			m.status(m.lang.Text("Ctrl+S save YAML · Esc keep input", "Ctrl+S сохранить YAML · Esc оставить ввод"))
		} else if m.editor != nil {
			m.status(m.pendingInputHint())
		} else {
			m.status(m.lang.Text("Unsaved draft: Ctrl+S save · x discard", "Есть черновик: Ctrl+S сохранить · x сбросить"))
		}
		return false
	}
	return true
}

func (m *model) screenKey(key string) tea.Cmd {
	if m.inFields && m.editor != nil {
		switch key {
		case "/", "up", "down", "j", "k", "home", "end":
			m.status(m.pendingInputHint())
			return nil
		}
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
			m.draftRow = true
			m.fieldIndex, m.top, m.inFields = 0, 0, true
			return m.beginEditor()
		}
	case "ctrl+s":
		return m.save()
	case "x":
		if m.draft.pending() || m.editor != nil {
			m.resetDraft()
			m.status(m.lang.Text("Draft discarded.", "Черновик сброшен."))
		}
	case "r":
		if m.canLeave() {
			cfg, _ := m.selected()
			m.status("")
			return m.load(cfg.Job.Label, false)
		}
	case "p":
		m.preview()
	case "e":
		return m.beginRequest(enableJob)
	case "d", "delete", "backspace":
		switch {
		case m.inFields:
			m.clearValue()
		case key == "d":
			return m.beginRequest(disableJob)
		default:
			return m.beginRequest(deleteJob)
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
	case "enter", "i":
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

func (m *model) pendingInputHint() string {
	return m.lang.Text("Unfinished input: i edit · d discard input", "Незавершённый ввод: i исправить · d сбросить ввод")
}

func (m *model) focusFields(on bool) {
	m.inFields = on && m.draft != nil
	if m.inFields {
		m.revealField()
	}
}

func (m *model) moveFiles(key string) {
	first, last := 0, len(m.jobs)-1
	if m.draft != nil && m.draft.create {
		first = -1
	}
	if last < first {
		return
	}
	index := m.index
	if m.draftRow {
		index = -1
	}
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
		index = first
	case "end":
		index = last
	default:
		return
	}
	m.selectFile(max(first, min(index, last)))
}

func (m *model) selectFile(index int) {
	if m.draft != nil && m.draft.create {
		m.draftRow = index < 0
		if !m.draftRow {
			m.index = index
		}
		m.status("")
		return
	}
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
	if m.editor != nil {
		m.editor = nil // Explicitly discard the retained invalid edit, not the saved value.
	} else if !d.clearField(m.fieldIndex) {
		return
	}
	d.dirty = d.changed()
	m.status("")
	m.revealField()
}

func (m *model) beginEditor() tea.Cmd {
	if m.editor != nil {
		m.inserting = true
		m.status("")
		m.revealField()
		return m.editor.widget.Focus()
	}
	f := m.draft.fieldAt(m.fieldIndex)
	if f.kind == listField {
		m.fieldIndex = m.draft.addListRow(m.fieldIndex)
		f = m.draft.fieldAt(m.fieldIndex)
	}
	m.status("")
	if f.kind == toggleField {
		m.draft.base.Job.RunAtLoad = !m.draft.base.Job.RunAtLoad
		m.draft.dirty = m.draft.changed()
		m.revealField()
		return nil
	}
	m.editor = newEditor(f, m.draft)
	m.inserting = true
	m.fitEditor()
	return m.editor.widget.Focus()
}

func (m *model) updateEditor(msg tea.Msg) tea.Cmd {
	if paste, ok := msg.(tea.PasteMsg); ok {
		m.status("")
		f := m.draft.fieldAt(m.fieldIndex)
		special := needsArgumentLiteral(paste.Content)
		if f.literal() {
			if special || strings.Count(paste.Content, "\n")+strings.Count(m.editor.text, "\n") >= maxInputLines {
				if m.editor.text != "" {
					m.showError(locale.Errorf("paste special characters into an empty input", "вставляйте специальные символы в пустое поле"))
					return nil
				}
				m.editor.quote(paste.Content)
				m.fitEditor()
				return m.editor.widget.Focus()
			}
		} else if f.kind != jsonField && f.kind != scopeField && (special || strings.ContainsRune(paste.Content, '\n')) {
			m.showError(locale.Errorf("paste one line without control characters", "вставьте одну строку без управляющих символов"))
			return nil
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
		m.inserting = false
		if f.adding() && m.editor.text == "" {
			m.editor = nil // Escape opens no empty entry unless the user supplied a value.
			m.status("")
			m.revealField()
		} else if !m.acceptEditor() {
			return m.editor.widget.Blur() // Keep the invalid buffer attached to this row.
		}
		return nil
	case "ctrl+s":
		return m.save()
	case "tab", "shift+tab":
		if m.acceptEditor() {
			if msg.String() == "shift+tab" {
				m.moveFields("up")
			} else if !f.adding() {
				m.moveFields("down")
			}
		}
		return nil
	case "enter":
		if f.kind != jsonField {
			m.acceptEditor()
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
	default:
		text := m.editor.text
		if m.editor.quoted {
			text, err = strconv.Unquote(text)
		}
		if err == nil {
			err = d.saveField(m.fieldIndex, text)
		}
	}
	if err != nil {
		m.showError(locale.Errorf("%s: invalid value: %s", "%s: неверное значение: %s", f.label(), err))
		return false
	}
	d.dirty = d.changed()
	m.editor = nil
	m.inserting = false
	if f.adding() {
		m.fieldIndex++ // After inserting an entry, the existing add row moves down by one.
	}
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
	if m.draft == nil || !m.acceptEditor() {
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
