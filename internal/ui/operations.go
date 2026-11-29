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

type jobAction uint8

const (
	disableJob jobAction = iota
	enableJob
	deleteJob
	moveJob
)

type request struct {
	cfg         job.Config // The installation to operate on, always the old identity for a move.
	path        string
	action      jobAction
	destination *job.Config
	newPath     string
}

func (m *model) beginRequest(action jobAction) {
	if !m.supportedSize() || !m.canLeave() {
		return
	}
	cfg, selected := m.selected()
	if !selected {
		return
	}
	path, err := m.manager.Target(cfg)
	if err != nil {
		m.showError(err)
		return
	}
	m.prompt(request{cfg: cfg, path: path, action: action})
}

func (m *model) beginMove(cfg job.Config) {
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
	m.prompt(request{cfg: old, path: oldPath, action: moveJob, destination: &cfg, newPath: newPath})
}

func (m *model) prompt(r request) {
	m.status("")
	m.confirm = &r
	title := m.lang.Text("Confirm", "Подтверждение")
	switch r.action {
	case deleteJob:
		title = m.lang.Text("Delete YAML", "Удаление YAML")
	case moveJob:
		switch {
		case r.cfg.Job.Label == r.destination.Job.Label:
			title = m.lang.Text("Change Scope", "Смена Scope")
		case r.cfg.Scope == r.destination.Scope:
			title = m.lang.Text("Rename Label", "Смена Label")
		default:
			title = m.lang.Text("Change Label and Scope", "Смена Label и Scope")
		}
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
		retired := false
		retire := func(old job.Config) error {
			err := m.manager.Apply(ctx, old, false)
			retired = err == nil
			return err
		}
		switch req.action {
		case moveJob:
			result.label = req.destination.Job.Label
			result.err = m.store.Move(*req.destination, cfg, retire)
			if result.err != nil && retired {
				result.err = locale.Errorf("Old job removed, but the YAML move failed: %s", "Старое задание отключено, но перенос YAML не удался: %s", result.err)
			}
			result.notice = t("New identity saved as disabled. Press e to apply.", "Новая конфигурация сохранена выключенной. Нажмите e для применения.")
			return result
		case deleteJob:
			result.label = ""
			result.err = m.store.Delete(cfg, retire)
			if result.err != nil && retired {
				result.err = locale.Errorf("Job disabled, but deleting its YAML failed: %s", "Задание отключено, но YAML удалить не удалось: %s", result.err)
			}
			result.notice = t("Job and YAML deleted.", "Задание и YAML удалены.")
			return result
		}
		enable := req.action == enableJob
		applied := false
		result.err = m.store.SetEnabled(cfg, enable, func(current job.Config) error {
			err := m.manager.Apply(ctx, current, enable)
			applied = err == nil
			return err
		})
		if result.err != nil && applied {
			result.err = locale.Errorf("launchd changed, but the YAML state was not saved: %s", "launchd обновлён, но не удалось записать состояние в YAML: %s", result.err)
		}
		result.notice = t("Job disabled. YAML kept.", "Задание отключено. YAML сохранён.")
		if enable {
			result.notice = t("Plist installed. Job submitted to active launchd domains.", "Plist установлен. В активных доменах задание передано launchd.")
		}
		return result
	}
}

func (r request) text(uid int, lang locale.Language) string {
	t := lang.Text
	var b strings.Builder
	switch r.action {
	case moveJob:
		next := r.destination
		if r.cfg.Scope != next.Scope {
			fmt.Fprintf(&b, "%s → %s\n", r.cfg.Scope, next.Scope)
		}
		if r.cfg.Job.Label == next.Job.Label {
			b.WriteString(t("Unload the old job. Save the new Scope disabled.\n", "Выгрузить старое задание. Сохранить новый Scope выключенным.\n"))
		} else {
			b.WriteString(t("Unload the old job. Rename its YAML and save the new job disabled.\n", "Выгрузить старое задание. Переименовать YAML и сохранить новое задание выключенным.\n"))
			fmt.Fprintf(&b, "Label: %s → %s\n", r.cfg.Job.Label, next.Job.Label)
		}
	case deleteJob:
		b.WriteString(t("Delete this YAML permanently?\nUnload the job and remove its plist first.\n", "Удалить YAML безвозвратно?\nСначала выгрузить задание и удалить его plist.\n"))
		fmt.Fprintf(&b, "YAML: %s.yaml\n", r.cfg.Job.Label)
	case enableJob:
		if r.cfg.Scope == job.Daemon {
			b.WriteString(t("WARNING: the daemon may run as root.\n", "ВНИМАНИЕ: демон может запуститься от root.\n"))
		}
		fmt.Fprintf(&b, t("Install or update %s?\n", "Установить или обновить %s?\n"), r.cfg.Job.Label)
	case disableJob:
		fmt.Fprintf(&b, t("Disable %s and remove its plist? YAML is kept.\n", "Отключить %s и удалить его plist? YAML останется.\n"), r.cfg.Job.Label)
	}
	switch r.cfg.Scope {
	case job.UserAgent:
		fmt.Fprintf(&b, t("Domain: gui/%d. No sudo.\n", "Домен: gui/%d. Без sudo.\n"), uid)
	case job.GlobalAgent:
		b.WriteString(t("Domain: gui/<uid> for all GUI sessions. sudo required.\n", "Домен: gui/<uid> для всех GUI-сеансов. Нужен sudo.\n"))
	case job.Daemon:
		b.WriteString(t("Domain: system. sudo required.\n", "Домен: system. Нужен sudo.\n"))
	}
	if r.action == moveJob {
		fmt.Fprintf(&b, "%s: %s\n%s: %s\n", t("From", "Из"), r.path, t("To", "В"), r.newPath)
		if r.cfg.Job.Label == r.destination.Job.Label {
			fmt.Fprintf(&b, "Label: %s\n", r.cfg.Job.Label)
		}
		if r.cfg.Scope == job.Daemon && r.destination.Scope != job.Daemon && (r.cfg.Job.UserName != "" || r.cfg.Job.GroupName != "") {
			b.WriteString(t("Agent YAML does not retain UserName or GroupName.\n", "В YAML агента UserName и GroupName не сохраняются.\n"))
		}
		return b.String()
	}
	fmt.Fprintln(&b, r.path)
	if r.action == enableJob && r.cfg.Scope == job.Daemon {
		b.WriteString(t("The executable and paths are checked, not arguments, environment, or dependencies.\n", "Проверяются права на файл и каталоги, не содержимое аргументов, окружение или зависимости.\n"))
	}
	if r.action == enableJob && r.cfg.Scope != job.UserAgent {
		b.WriteString(t("Do not include secrets in EnvironmentVariables. This plist is readable by all users.\n", "Не храните секреты в EnvironmentVariables: этот plist доступен на чтение всем пользователям.\n"))
	}
	return b.String()
}
