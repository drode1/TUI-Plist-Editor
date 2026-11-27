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
	notice        string
	draft         *draft
	form          *huh.Form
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

func (m *model) showError(err error) {
	m.doc = newDocument("Ошибка", err.Error())
}

func (m *model) initForm() tea.Cmd {
	m.form = m.draft.form(m.formWidth(), m.formHeight())
	return m.form.Init()
}

func (m *model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		if m.form != nil {
			m.form.WithWidth(m.formWidth()).WithHeight(m.formHeight())
		}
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
		if msg.err != nil {
			m.showError(msg.err)
		}
		return m, nil
	case changed:
		m.busy = false
		m.confirm = nil
		if msg.err != nil {
			m.showError(msg.err)
			return m, nil
		}
		m.form, m.draft = nil, nil
		m.notice = msg.notice
		return m, m.load(msg.label)
	case authenticated:
		if msg.err != nil {
			m.busy = false
			m.confirm = nil
			m.showError(fmt.Errorf("sudo не предоставил доступ: %w", msg.err))
			return m, nil
		}
		return m, m.apply(*m.confirm)
	case tea.KeyPressMsg:
		if m.busy {
			return m, nil
		}
		key := msg.String()
		if key == "ctrl+c" {
			return m, tea.Quit
		}
		if m.doc != nil {
			if key == "esc" || key == "q" {
				m.doc = nil
				if m.draft != nil {
					return m, m.initForm()
				}
			} else {
				m.doc.move(key, m.pageHeight())
			}
			return m, nil
		}
		if m.confirm != nil {
			return m, m.confirmKey(key)
		}
		if m.form == nil {
			return m, m.listKey(key)
		}
		if key == "esc" {
			m.form, m.draft = nil, nil
			return m, nil
		}
	}
	if m.form != nil && m.doc == nil && !m.busy {
		form, cmd := m.form.Update(msg)
		m.form = form.(*huh.Form)
		if m.form.State == huh.StateCompleted {
			cfg, err := m.draft.config()
			if err != nil {
				m.showError(err)
				return m, nil
			}
			create := m.draft.create
			m.busy = true
			return m, func() tea.Msg {
				return changed{label: cfg.Job.Label, notice: "YAML сохранён. Чтобы применить его в launchd, нажмите e.", err: m.store.Save(cfg, create)}
			}
		}
		return m, cmd
	}
	return m, nil
}

func (m *model) listKey(key string) tea.Cmd {
	cfg, selected := m.selected()
	switch key {
	case "q", "esc":
		return tea.Quit
	case "up", "k":
		m.index = max(0, m.index-1)
	case "down", "j":
		m.index = max(0, min(m.index+1, len(m.jobs)-1))
	case "pgup":
		m.index = max(0, m.index-m.pageHeight())
	case "pgdown":
		m.index = max(0, min(m.index+m.pageHeight(), len(m.jobs)-1))
	case "home":
		m.index = 0
	case "end":
		m.index = max(0, len(m.jobs)-1)
	case "r":
		return m.load(cfg.Job.Label)
	case "n":
		m.draft = newDraft(job.Config{Scope: job.UserAgent}, true)
		return m.initForm()
	case "enter":
		if selected {
			m.draft = newDraft(cfg, false)
			return m.initForm()
		}
	case "p":
		if selected {
			data, err := job.Plist(cfg, m.uid)
			if err != nil {
				m.showError(err)
			} else {
				m.doc = newDocument(cfg.Job.Label+".plist", string(data))
			}
		}
	case "e", "d":
		if selected {
			path, err := m.manager.Target(cfg)
			if err != nil {
				m.showError(err)
			} else {
				m.confirm = &request{cfg: cfg, path: path, enable: key == "e"}
			}
		}
	}
	return nil
}

func (m *model) confirmKey(key string) tea.Cmd {
	switch key {
	case "esc", "n":
		m.confirm = nil
	case "y":
		m.busy = true
		if m.confirm.cfg.Scope != job.UserAgent {
			return tea.ExecProcess(exec.Command("/usr/bin/sudo", "-v"), func(err error) tea.Msg {
				return authenticated{err: err}
			})
		}
		return m.apply(*m.confirm)
	}
	return nil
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
			b.WriteString("\nВНИМАНИЕ: демон может запуститься от root. Проверяются права на файл и каталоги, не содержимое аргументов, окружение или зависимости.\n")
		}
	}
	if r.enable && r.cfg.Scope != job.UserAgent {
		b.WriteString("Не храните секреты в EnvironmentVariables: этот plist доступен на чтение всем пользователям.\n")
	}
	b.WriteString("\ny подтвердить · n / Esc отменить")
	return b.String()
}
