package ui

import (
	"context"
	"fmt"
	"os/exec"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/huh/v2"
	"git.eremezov.ru/e.remezov/tui-plist-editor/internal/job"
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
	confirm       *request
	doc           *document
}

type request struct {
	cfg    job.Config
	path   string
	enable bool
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

func New(ctx context.Context, store job.Store, manager Manager, uid int) tea.Model {
	return &model{ctx: ctx, store: store, manager: manager, uid: uid, width: 80, height: 24, busy: true}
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
		m.draft = newDraft(cfg, false)
		for i := range m.draft.fields {
			if !m.draft.fields[i].locked(m.draft) {
				m.fieldIndex = i
				break
			}
		}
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
		m.revealField()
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
			m.showError(fmt.Errorf("sudo не предоставил доступ: %w", msg.err))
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
	if m.editor != nil && !m.busy {
		return m, m.updateEditor(msg)
	}
	return m, nil
}

func (m *model) canLeave() bool {
	if m.draft.pending() || m.editor != nil {
		if m.editor != nil {
			m.status("Ctrl+S сохранить YAML · Esc отменить ввод")
		} else {
			m.status("Есть черновик: Ctrl+S сохранить · x сбросить")
		}
		return false
	}
	return true
}

func (m *model) screenKey(key string) tea.Cmd {
	switch key {
	case "q":
		if m.canLeave() {
			return tea.Quit
		}
	case "n":
		if m.canLeave() {
			m.draft = newDraft(job.Config{Scope: job.UserAgent}, true)
			m.fieldIndex, m.top, m.inFields = 0, 0, true
			return m.beginEditor()
		}
	case "ctrl+s":
		return m.save()
	case "x":
		if m.draft.pending() {
			m.resetDraft()
			m.status("Черновик сброшен.")
		}
	case "r":
		if m.canLeave() {
			cfg, _ := m.selected()
			m.status("")
			return m.load(cfg.Job.Label)
		}
	case "p":
		m.preview()
	case "e", "d":
		if m.canLeave() && m.supportedSize() {
			m.beginRequest(key == "e")
		}
	case "!":
		if m.problem != nil {
			m.openDocument("Ошибка", m.problem.Error(), true)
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
		m.fieldIndex = min(m.fieldIndex+1, len(m.draft.fields)-1)
	case "home":
		m.fieldIndex = 0
	case "end":
		m.fieldIndex = len(m.draft.fields) - 1
	default:
		return
	}
	m.revealField()
}

func (m *model) beginEditor() tea.Cmd {
	f := &m.draft.fields[m.fieldIndex]
	if f.locked(m.draft) {
		if f.identity {
			m.status("Label и Scope сохранённого файла нельзя менять.")
		} else {
			m.status("Поле доступно только для daemon.")
		}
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
	m.revealField()
	return m.editor.widget.Focus()
}

func (m *model) updateEditor(msg tea.Msg) tea.Cmd {
	_, cmd := m.editor.widget.Update(msg) // huh fields update their bound value in place.
	return cmd
}

func (m *model) editorKey(msg tea.KeyPressMsg) tea.Cmd {
	f := &m.draft.fields[m.fieldIndex]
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
			m.acceptEditor()
			return nil
		}
	case "ctrl+f":
		if f.kind == jsonField {
			formatted, err := formatJSON(m.editor.text)
			if err != nil {
				m.showError(err)
				return nil
			}
			m.editor.text = formatted
			m.editor.widget.(*huh.Text).Value(&m.editor.text)
			m.status("JSON отформатирован.")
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
	f := &m.draft.fields[m.fieldIndex]
	if f.kind == scopeField {
		m.draft.dirty = m.draft.dirty || m.draft.base.Scope != m.editor.scope
		m.draft.base.Scope = m.editor.scope
	} else {
		changed, err := f.accept(m.editor.text)
		if err != nil {
			m.showError(fmt.Errorf("%s: %w", f.name, err))
			return false
		}
		m.draft.dirty = m.draft.dirty || changed
	}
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
	m.busy = true
	return func() tea.Msg {
		return changed{label: cfg.Job.Label, notice: "YAML сохранён. e применяет его в launchd.", err: m.store.Save(cfg, create)}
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

func (m *model) beginRequest(enable bool) {
	cfg, selected := m.selected()
	if !selected {
		return
	}
	path, err := m.manager.Target(cfg)
	if err != nil {
		m.showError(err)
		return
	}
	m.status("")
	m.confirm = &request{cfg: cfg, path: path, enable: enable}
	m.openDocument("Подтверждение", m.confirm.text(m.uid), true)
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

func (m *model) confirmRequest() tea.Cmd {
	m.busy = true
	if m.confirm.cfg.Scope != job.UserAgent {
		return tea.ExecProcess(exec.Command("/usr/bin/sudo", "-v"), func(err error) tea.Msg {
			return authenticated{err: err}
		})
	}
	return m.apply(*m.confirm)
}

func (m *model) apply(req request) tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(m.ctx, 90*time.Second)
		defer cancel()
		cfg := req.cfg
		result := changed{label: cfg.Job.Label}
		if err := m.manager.Apply(ctx, cfg, req.enable); err != nil {
			result.err = err
			return result
		}
		result.notice = "Задание отключено. YAML сохранён."
		if req.enable {
			result.notice = "Plist установлен. В активных доменах задание передано launchd."
		}
		if cfg.Enabled != req.enable {
			cfg.Enabled = req.enable
			if err := m.store.Save(cfg, false); err != nil {
				result.err = fmt.Errorf("launchd обновлён, но не удалось записать состояние в YAML: %w", err)
			}
		}
		return result
	}
}

func (r request) text(uid int) string {
	var b strings.Builder
	if r.enable && r.cfg.Scope == job.Daemon {
		b.WriteString("ВНИМАНИЕ: демон может запуститься от root.\n")
	}
	if r.enable {
		fmt.Fprintf(&b, "Установить или обновить %s?\n", r.cfg.Job.Label)
	} else {
		fmt.Fprintf(&b, "Отключить %s и удалить его plist? YAML останется.\n", r.cfg.Job.Label)
	}
	fmt.Fprintf(&b, "\n%s\n", r.path)
	switch r.cfg.Scope {
	case job.UserAgent:
		fmt.Fprintf(&b, "Домен: gui/%d. Без sudo.\n", uid)
	case job.GlobalAgent:
		b.WriteString("Домен: gui/<uid> для всех GUI-сеансов. Нужен sudo.\n")
	case job.Daemon:
		b.WriteString("Домен: system. Нужен sudo.\n")
		if r.enable {
			b.WriteString("\nПроверяются права на файл и каталоги, не содержимое аргументов, окружение или зависимости.\n")
		}
	}
	if r.enable && r.cfg.Scope != job.UserAgent {
		b.WriteString("Не храните секреты в EnvironmentVariables: этот plist доступен на чтение всем пользователям.\n")
	}
	return b.String()
}
