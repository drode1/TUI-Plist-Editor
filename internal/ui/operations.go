package ui

import (
	"context"
	"fmt"
	"os/exec"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"git.eremezov.ru/e.remezov/tui-plist-editor/internal/job"
	"git.eremezov.ru/e.remezov/tui-plist-editor/internal/locale"
)

type request struct {
	cfg         job.Config // The installation to operate on, always in the old Scope for a move.
	path        string
	enable      bool
	destination *job.Config
	newPath     string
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
	m.prompt(request{cfg: cfg, path: path, enable: enable})
}

func (m *model) beginScopeMove(cfg job.Config) {
	if !m.supportedSize() {
		return
	}
	old := m.draft.origin
	oldPath, err := m.manager.Target(old)
	if err != nil {
		m.showError(err)
		return
	}
	newPath, err := m.manager.Target(cfg)
	if err != nil {
		m.showError(err)
		return
	}
	cfg.Enabled = false
	m.prompt(request{cfg: old, path: oldPath, destination: &cfg, newPath: newPath})
}

func (m *model) prompt(r request) {
	m.status("")
	m.confirm = &r
	title := m.lang.Text("Confirm", "Подтверждение")
	if r.destination != nil {
		title = m.lang.Text("Change Scope", "Смена Scope")
	}
	m.openDocument(title, r.text(m.uid, m.lang), true)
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
		t := m.lang.Text
		cfg := req.cfg
		result := changed{label: cfg.Job.Label}
		if req.destination != nil {
			retired := false
			result.err = m.store.MoveScope(*req.destination, cfg, func(old job.Config) error {
				if err := m.manager.Apply(ctx, old, false); err != nil {
					return err
				}
				retired = true
				return nil
			})
			if result.err != nil && retired {
				result.err = locale.Errorf("Old job removed, but YAML was not saved: %s", "Старое задание отключено, но YAML не сохранён: %s", result.err)
			}
			result.notice = t("Scope saved as disabled. Press e to apply.", "Новая область сохранена выключенной. Нажмите e для применения.")
			return result
		}
		applied := false
		result.err = m.store.SetEnabled(cfg, req.enable, func(current job.Config) error {
			err := m.manager.Apply(ctx, current, req.enable)
			applied = err == nil
			return err
		})
		if result.err != nil && applied {
			result.err = locale.Errorf("launchd changed, but the YAML state was not saved: %s", "launchd обновлён, но не удалось записать состояние в YAML: %s", result.err)
		}
		result.notice = t("Job disabled. YAML kept.", "Задание отключено. YAML сохранён.")
		if req.enable {
			result.notice = t("Plist installed. Job submitted to active launchd domains.", "Plist установлен. В активных доменах задание передано launchd.")
		}
		return result
	}
}

func (r request) text(uid int, lang locale.Language) string {
	t := lang.Text
	var b strings.Builder
	if next := r.destination; next != nil {
		fmt.Fprintf(&b, "%s → %s\n", r.cfg.Scope, next.Scope)
		b.WriteString(t("Unload the old job. Save the new Scope disabled.\n", "Выгрузить старое задание. Сохранить новый Scope выключенным.\n"))
	} else {
		if r.enable && r.cfg.Scope == job.Daemon {
			b.WriteString(t("WARNING: the daemon may run as root.\n", "ВНИМАНИЕ: демон может запуститься от root.\n"))
		}
		if r.enable {
			fmt.Fprintf(&b, t("Install or update %s?\n", "Установить или обновить %s?\n"), r.cfg.Job.Label)
		} else {
			fmt.Fprintf(&b, t("Disable %s and remove its plist? YAML is kept.\n", "Отключить %s и удалить его plist? YAML останется.\n"), r.cfg.Job.Label)
		}
	}
	switch r.cfg.Scope {
	case job.UserAgent:
		fmt.Fprintf(&b, t("Domain: gui/%d. No sudo.\n", "Домен: gui/%d. Без sudo.\n"), uid)
	case job.GlobalAgent:
		b.WriteString(t("Domain: gui/<uid> for all GUI sessions. sudo required.\n", "Домен: gui/<uid> для всех GUI-сеансов. Нужен sudo.\n"))
	case job.Daemon:
		b.WriteString(t("Domain: system. sudo required.\n", "Домен: system. Нужен sudo.\n"))
	}
	if r.destination != nil {
		fmt.Fprintf(&b, "%s: %s\n%s: %s\n", t("From", "Из"), r.path, t("To", "В"), r.newPath)
		fmt.Fprintf(&b, "Label: %s\n", r.cfg.Job.Label)
		if r.cfg.Scope == job.Daemon && (r.cfg.Job.UserName != "" || r.cfg.Job.GroupName != "") {
			b.WriteString(t("Agent YAML does not retain UserName or GroupName.\n", "В YAML агента UserName и GroupName не сохраняются.\n"))
		}
		return b.String()
	}
	fmt.Fprintln(&b, r.path)
	if r.enable && r.cfg.Scope == job.Daemon {
		b.WriteString(t("The executable and paths are checked, not arguments, environment, or dependencies.\n", "Проверяются права на файл и каталоги, не содержимое аргументов, окружение или зависимости.\n"))
	}
	if r.enable && r.cfg.Scope != job.UserAgent {
		b.WriteString(t("Do not include secrets in EnvironmentVariables. This plist is readable by all users.\n", "Не храните секреты в EnvironmentVariables: этот plist доступен на чтение всем пользователям.\n"))
	}
	return b.String()
}
