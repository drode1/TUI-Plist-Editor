package ui

import (
	"context"
	"errors"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/drode1/TUI-Plist-Editor/internal/job"
	"github.com/drode1/TUI-Plist-Editor/internal/locale"
)

type testManager struct {
	calls   int
	enabled bool
	cfg     job.Config
	err     error
}

func (*testManager) Target(cfg job.Config) (string, error) {
	dir := "/test/Library/LaunchAgents"
	switch cfg.Scope {
	case job.UserAgent:
		dir = "/test/home/Library/LaunchAgents"
	case job.Daemon:
		dir = "/test/Library/LaunchDaemons"
	}
	return filepath.Join(dir, cfg.Job.Label+".plist"), nil
}

func (*testManager) Preview(cfg job.Config) ([]byte, error) {
	return job.Plist(cfg, 501, "")
}

func (m *testManager) Apply(_ context.Context, cfg job.Config, enable bool) error {
	m.calls++
	m.enabled = enable
	m.cfg = cfg
	return m.err
}

func press(m *model, key rune) tea.Cmd {
	_, cmd := m.Update(tea.KeyPressMsg{Code: key, Text: string(key)})
	return cmd
}

func sameJobConfig(a, b job.Config) bool {
	return a.Scope == b.Scope && a.Enabled == b.Enabled && reflect.DeepEqual(a.Job, b.Job)
}

func sameJobConfigs(a []job.Config, b job.Config) bool {
	return len(a) == 1 && sameJobConfig(a[0], b)
}

func TestToggleStoresOnlySuccessfulOperations(t *testing.T) {
	store := job.NewStore(t.TempDir(), "")
	cfg := job.Config{Scope: job.UserAgent, Job: job.Job{Label: "com.example.task", ProgramArguments: []string{"/usr/bin/true"}}}
	if err := store.Save(cfg, true); err != nil {
		t.Fatal(err)
	}
	manager := new(testManager)
	m := New(context.Background(), store, manager, 501, locale.Russian).(*model)
	m.Update(m.Init()())
	check := func(enabled bool, calls int) {
		t.Helper()
		list, err := store.List()
		if err != nil || len(list) != 1 || list[0].Enabled != enabled || manager.calls != calls {
			t.Fatalf("YAML = %+v, error = %v, calls = %d; want enabled=%v, calls=%d", list, err, manager.calls, enabled, calls)
		}
	}
	run := func(key rune) tea.Msg {
		t.Helper()
		cmd := press(m, key)
		if cmd == nil || m.confirm != nil || m.doc != nil {
			t.Fatalf("%c must start the action directly", key)
		}
		return cmd()
	}
	manager.err = errors.New("bootstrap refused")
	m.Update(run('e'))
	check(false, 1)
	if !strings.Contains(m.View().Content, "bootstrap refused") {
		t.Fatal("apply failure not shown")
	}
	press(m, '!')
	if !strings.Contains(m.View().Content, "Ошибка") || !strings.Contains(m.View().Content, "task.yaml") {
		t.Fatal("error details must retain the file pane")
	}
	special(m, tea.KeyEsc)
	manager.err = nil
	_, reload := m.Update(run('e'))
	m.Update(reload())
	check(true, 2)
	if !manager.enabled {
		t.Fatal("enable request was inverted")
	}
	_, reload = m.Update(run('d'))
	m.Update(reload())
	check(false, 3)
	if manager.enabled {
		t.Fatal("disable request was inverted")
	}
}

func TestDaemonWarningVisibleInBothPanes(t *testing.T) {
	for _, tt := range []struct {
		name    string
		lang    locale.Language
		warning string
	}{
		{"English", locale.English, "Daemon may run as root. e applies now."},
		{"Russian", locale.Russian, "Демон может запуститься от root. e применяет сразу."},
	} {
		t.Run(tt.name, func(t *testing.T) {
			store := job.NewStore(t.TempDir(), "")
			cfg := job.Config{Scope: job.Daemon, Job: job.Job{Label: "com.example.daemon", ProgramArguments: []string{"/usr/bin/true"}}}
			if err := store.Save(cfg, true); err != nil {
				t.Fatal(err)
			}
			m := New(t.Context(), store, new(testManager), 501, tt.lang).(*model)
			m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
			m.Update(m.Init()())
			for _, inFields := range []bool{false, true} {
				m.focusFields(inFields)
				for _, notice := range []string{"", "test notice"} {
					m.status(notice)
					view := ansi.Strip(m.View().Content)
					if !strings.Contains(view, tt.warning) {
						t.Fatalf("warning missing with inFields=%v and notice=%q: %s", inFields, notice, view)
					}
					if notice != "" && !strings.Contains(view, notice) {
						t.Fatalf("notice missing with inFields=%v: %s", inFields, view)
					}
				}
			}
		})
	}
}

func TestFormPreservesKeepAliveAndOmitsAccountsForAgents(t *testing.T) {
	d := newDraft(job.Config{Scope: job.Daemon, Job: job.Job{
		Label: "com.example.event", UserName: "_www",
		ProgramArguments: []string{"/usr/bin/true", "x y", "", "a\nb"},
	}}, true, locale.English)
	d.keepAlive = `{"SuccessfulExit":false}`
	cfg, err := d.config()
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"/usr/bin/true", "x y", "", "a\nb"}; !reflect.DeepEqual(cfg.Job.ProgramArguments, want) {
		t.Fatalf("argv = %#v, want %#v", cfg.Job.ProgramArguments, want)
	}
	keep := cfg.Job.KeepAlive
	if keep == nil || keep.Conditions == nil || keep.Conditions.SuccessfulExit == nil || *keep.Conditions.SuccessfulExit {
		t.Fatalf("not the explicit false condition: %+v", keep)
	}
	d.base.Scope = job.UserAgent
	cfg, err = d.config()
	if err != nil || cfg.Job.UserName != "" {
		t.Fatalf("daemon field was accepted for an agent: %+v, %v", cfg.Job, err)
	}
}

func special(m *model, code rune) tea.Cmd {
	_, cmd := m.Update(tea.KeyPressMsg{Code: code})
	return cmd
}

func control(m *model, code rune) tea.Cmd {
	_, cmd := m.Update(tea.KeyPressMsg{Code: code, Mod: tea.ModCtrl})
	return cmd
}

func paste(m *model, s string) {
	m.Update(tea.PasteMsg{Content: s})
}

func focusField(t *testing.T, m *model, label string) {
	t.Helper()
	if !m.inFields {
		special(m, tea.KeyTab)
	}
	special(m, tea.KeyHome)
	for range m.draft.fieldCount() {
		if m.draft.fieldAt(m.fieldIndex).label() == label {
			return
		}
		special(m, tea.KeyDown)
	}
	t.Fatalf("field %q was not reachable", label)
}

func TestCreateYAMLFromInlineEditors(t *testing.T) {
	store := job.NewStore(t.TempDir(), "")
	seed := job.Config{Scope: job.UserAgent, Job: job.Job{Label: "com.e.first", ProgramArguments: []string{"/usr/bin/true"}}}
	if err := store.Save(seed, true); err != nil {
		t.Fatal(err)
	}
	manager := new(testManager)
	m := New(t.Context(), store, manager, 501, locale.Russian).(*model)
	m.Update(tea.WindowSizeMsg{Width: 110, Height: 34})
	m.Update(m.Init()())

	press(m, 'n')
	for _, text := range []string{"com.e.first.yaml", "+ Черновик", "Label", "DisplayName", "Scope", "ProgramArguments", "WorkingDirectory", "EnvironmentVariables", "StartCalendarInterval", "StartInterval", "RunAtLoad", "KeepAlive", "WatchPaths", "QueueDirectories", "StandardOutPath", "StandardErrorPath"} {
		if !strings.Contains(ansi.Strip(m.View().Content), text) {
			t.Fatalf("the two panes must show %q while entering a new label", text)
		}
	}
	paste(m, "com.example.edited")
	special(m, tea.KeyEsc)
	if !strings.Contains(m.View().Content, "NORMAL") {
		t.Fatal("Escape must return to NORMAL")
	}
	focusField(t, m, "Scope")
	special(m, tea.KeyEnter)
	press(m, 'l')
	press(m, 'l')
	special(m, tea.KeyEsc)

	focusField(t, m, "ProgramArguments")
	special(m, tea.KeyEnter)
	special(m, tea.KeyEsc) // Opening and leaving an empty add row does not add a value.
	special(m, tea.KeyEnter)
	arg := `  ["two words"] $HOME  `
	paste(m, arg)
	special(m, tea.KeyEsc)
	special(m, tea.KeyEnter)
	special(m, tea.KeyEnter) // An explicitly empty argument.

	focusField(t, m, "[0] Программа")
	press(m, 'i')
	paste(m, "relative/path")
	if cmd := control(m, 's'); cmd != nil || m.editor == nil || !strings.Contains(m.View().Content, "[0] Программа:") {
		t.Fatal("invalid executable closed the editor, scheduled a write or did not identify the field")
	}
	special(m, tea.KeyEsc)
	if !strings.Contains(m.View().Content, "NORMAL") || !strings.Contains(m.View().Content, "relative/path") {
		t.Fatal("Escape must retain invalid input for correction in NORMAL")
	}
	press(m, 'i')
	if !strings.Contains(m.View().Content, "INSERT") || !strings.Contains(m.View().Content, "relative/path") {
		t.Fatal("i must resume the same input")
	}
	control(m, 'u')
	paste(m, "/usr/bin/true")
	special(m, tea.KeyEsc)

	for _, item := range []struct{ name, text string }{
		{"EnvironmentVariables", "VAR=one value=extra"},
		{"StartCalendarInterval", "Hour=9 Minute=0"},
		{"WatchPaths", "/tmp/one file"},
		{"QueueDirectories", "/tmp/queue directory"},
	} {
		focusField(t, m, item.name)
		special(m, tea.KeyEnter) // The collection header opens its inline Add row.
		paste(m, item.text)
		special(m, tea.KeyEsc)
	}

	focusField(t, m, "KeepAlive")
	special(m, tea.KeyEnter)
	paste(m, "{")
	if cmd := control(m, 's'); cmd != nil || m.editor == nil || !strings.Contains(m.View().Content, "KeepAlive:") {
		t.Fatal("invalid JSON closed the editor, scheduled a write or did not identify the field")
	}
	special(m, tea.KeyEnter)
	paste(m, `"SuccessfulExit":false}`)
	control(m, 'f')
	if !strings.Contains(ansi.Strip(m.View().Content), `    "SuccessfulExit": false`) {
		t.Fatal("formatted KeepAlive did not show the key on its own indented row")
	}
	special(m, tea.KeyEsc)
	if cmd := press(m, 'e'); cmd != nil || manager.calls != 0 {
		t.Fatal("unsaved draft can be applied")
	}
	cmd := control(m, 's')
	if cmd == nil {
		t.Fatalf("save not scheduled: %v", m.problem)
	}
	_, reload := m.Update(cmd())
	if reload == nil {
		t.Fatalf("save failed: %v", m.problem)
	}
	m.Update(reload())
	list, err := store.List()
	if err != nil || len(list) != 2 {
		t.Fatalf("saved jobs = %+v, err = %v", list, err)
	}
	got, ok := m.selected()
	wantArgs := []string{"/usr/bin/true", arg, ""}
	if !ok || got.Job.Label != "com.example.edited" || got.Enabled || got.Scope != job.Daemon ||
		!reflect.DeepEqual(got.Job.ProgramArguments, wantArgs) || got.Job.EnvironmentVariables["VAR"] != "one value=extra" ||
		!reflect.DeepEqual(got.Job.WatchPaths, []string{"/tmp/one file"}) ||
		!reflect.DeepEqual(got.Job.QueueDirectories, []string{"/tmp/queue directory"}) {
		t.Fatalf("saved and selected wrong job: %+v", got)
	}
	schedule := got.Job.StartCalendarInterval
	if len(schedule) != 1 || schedule[0].Hour == nil || *schedule[0].Hour != 9 || schedule[0].Minute == nil || *schedule[0].Minute != 0 {
		t.Fatalf("saved calendar rule = %+v", schedule)
	}
	if manager.calls != 0 {
		t.Fatal("saving YAML applied a launchd job")
	}
	press(m, 'p')
	preview := ansi.Strip(m.View().Content)
	if !strings.Contains(preview, "com.e.first.yaml") || !strings.Contains(preview, "<key>ProgramArguments</key>") {
		t.Fatal("plist preview must use the right pane, without hiding the file list")
	}
}

func TestDirtyDraftStaysSelectedUntilDiscarded(t *testing.T) {
	store := job.NewStore(t.TempDir(), "")
	for _, label := range []string{"com.example.job-alpha", "com.example.job-bravo"} {
		cfg := job.Config{Scope: job.UserAgent, Job: job.Job{Label: label, ProgramArguments: []string{"/usr/bin/true"}}}
		if err := store.Save(cfg, true); err != nil {
			t.Fatal(err)
		}
	}
	m := New(t.Context(), store, new(testManager), 501, locale.Russian).(*model)
	m.Update(m.Init()())
	focusField(t, m, "WorkingDirectory")
	special(m, tea.KeyEnter)
	paste(m, "/tmp/workdir")
	special(m, tea.KeyEsc)
	special(m, tea.KeyTab)
	special(m, tea.KeyDown)
	if !m.draft.pending() || m.index != 0 || !strings.Contains(m.View().Content, "Есть черновик") {
		t.Fatal("file navigation lost the draft")
	}
	press(m, 'x')
	special(m, tea.KeyDown)
	cfg, ok := m.selected()
	if !ok || cfg.Job.Label != "com.example.job-bravo" || m.draft.pending() {
		t.Fatalf("could not switch files after discarding: %+v", cfg)
	}
	for _, name := range []string{"alpha.yaml", "bravo.yaml"} {
		if !strings.Contains(m.View().Content, name) {
			t.Fatalf("truncated file names lost their distinctive ending %q", name)
		}
	}
}

func TestNarrowViewportRetainsFileListAndLastFields(t *testing.T) {
	m := New(t.Context(), job.NewStore(t.TempDir(), ""), new(testManager), 501, locale.Russian).(*model)
	m.Update(loaded{jobs: []job.Config{{Scope: job.UserAgent, Job: job.Job{Label: "com.example.job", ProgramArguments: []string{"/usr/bin/true"}}}}})
	m.Update(tea.WindowSizeMsg{Width: 56, Height: 14})
	special(m, tea.KeyTab)
	special(m, tea.KeyEnd)
	view := ansi.Strip(m.View().Content)
	for _, text := range []string{".yaml", "StandardErrorPath"} {
		if !strings.Contains(view, text) {
			t.Fatalf("after scrolling to the last field the viewport is missing %q", text)
		}
	}
	lines := strings.Split(view, "\n")
	if len(lines) != 14 {
		t.Fatalf("viewport has %d lines, want 14", len(lines))
	}
	for _, line := range lines {
		if ansi.StringWidth(line) > 56 {
			t.Fatalf("viewport spills onto another terminal row: %q", line)
		}
	}
}

func TestRunAtLoadRoundTripTracksRealChanges(t *testing.T) {
	store := job.NewStore(t.TempDir(), "")
	for _, label := range []string{"com.example.job-alpha", "com.example.job-bravo"} {
		cfg := job.Config{Scope: job.UserAgent, Job: job.Job{Label: label, ProgramArguments: []string{"/usr/bin/true"}}}
		if err := store.Save(cfg, true); err != nil {
			t.Fatal(err)
		}
	}
	newModel := func() *model {
		m := New(t.Context(), store, new(testManager), 501, locale.Russian).(*model)
		m.Update(m.Init()())
		return m
	}

	clean := newModel()
	focusField(t, clean, "RunAtLoad")
	special(clean, tea.KeyEnter)
	if !clean.draft.pending() || !clean.draft.base.Job.RunAtLoad {
		t.Fatal("the first RunAtLoad toggle did not mark the draft")
	}
	special(clean, tea.KeyEnter)
	if clean.draft.pending() {
		t.Fatal("a returned RunAtLoad toggle left a phantom draft")
	}
	special(clean, tea.KeyEsc)
	special(clean, tea.KeyDown)
	if cfg, _ := clean.selected(); cfg.Job.Label != "com.example.job-bravo" {
		t.Fatalf("a returned toggle still blocked the file switch: %+v", cfg)
	}
	cmd := press(clean, 'e')
	if cmd == nil || clean.confirm != nil {
		t.Fatal("a returned toggle still blocked applying the saved file")
	}
	_, reload := clean.Update(cmd())
	clean.Update(reload())
	if cmd := press(clean, 'q'); cmd == nil {
		t.Fatal("a returned toggle still blocked quitting")
	}

	dirty := newModel()
	focusField(t, dirty, "StartInterval")
	special(dirty, tea.KeyEnter)
	paste(dirty, "60")
	special(dirty, tea.KeyTab)
	special(dirty, tea.KeyEnter)
	special(dirty, tea.KeyEnter)
	if !dirty.draft.pending() {
		t.Fatal("a returned RunAtLoad toggle cleared the unrelated StartInterval edit")
	}
	if cmd := press(dirty, 'e'); cmd != nil || dirty.confirm != nil {
		t.Fatal("an edited draft can be applied")
	}
	if cmd := press(dirty, 'q'); cmd != nil {
		t.Fatal("an edited draft can be discarded by quitting")
	}
	special(dirty, tea.KeyEsc)
	special(dirty, tea.KeyDown)
	if cfg, _ := dirty.selected(); cfg.Job.Label != "com.example.job-alpha" {
		t.Fatal("an edited draft lost the file selection")
	}
}

func TestTinyWindowBlocksOperationsOnBothAxes(t *testing.T) {
	store := job.NewStore(t.TempDir(), "")
	cfg := job.Config{Scope: job.UserAgent, Job: job.Job{Label: "com.example.task", ProgramArguments: []string{"/usr/bin/true"}}}
	if err := store.Save(cfg, true); err != nil {
		t.Fatal(err)
	}
	manager := new(testManager)
	m := New(t.Context(), store, manager, 501, locale.Russian).(*model)
	m.Update(m.Init()())
	for _, size := range []tea.WindowSizeMsg{{Width: 49, Height: 24}, {Width: 80, Height: 11}} {
		special(m, tea.KeyDelete)
		if m.confirm == nil {
			t.Fatal("expected a visible confirmation at a supported size")
		}
		m.Update(size)
		if m.confirm != nil || m.doc != nil {
			t.Fatalf("shrink to %d x %d kept the confirmation open", size.Width, size.Height)
		}
		view := m.View().Content
		if !strings.Contains(view, "50 × 12") || strings.Contains(view, "Удалить YAML") {
			t.Fatalf("the tiny window must show only the size warning: %q", view)
		}
		if press(m, 'e') != nil || press(m, 'd') != nil || special(m, tea.KeyDelete) != nil || press(m, 'y') != nil ||
			m.confirm != nil || m.busy || manager.calls != 0 {
			t.Fatalf("the tiny window started an invisible operation, calls: %d", manager.calls)
		}
		m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
		if m.confirm != nil {
			t.Fatal("the restore must not resurrect the closed confirmation")
		}
		press(m, 'y')
		if manager.calls != 0 {
			t.Fatal("y after the restore executed a confirmation that was not reopened")
		}
	}
	special(m, tea.KeyDelete)
	if m.confirm == nil || !strings.Contains(m.View().Content, "Удалить YAML") {
		t.Fatal("the confirmation must reopen visibly after Delete at a supported size")
	}
}

func TestSavedScopeMoveRetiresOnlyTheOldJob(t *testing.T) {
	for _, tt := range []struct {
		from, to job.Scope
		enabled  bool
	}{
		{job.UserAgent, job.GlobalAgent, true},
		{job.Daemon, job.GlobalAgent, false},
	} {
		t.Run(string(tt.from), func(t *testing.T) {
			store := job.NewStore(t.TempDir(), "")
			cfg := job.Config{Scope: tt.from, Enabled: tt.enabled, Job: job.Job{
				Label: "com.example.task", ProgramArguments: []string{"/usr/bin/true"},
			}}
			if tt.from == job.Daemon {
				cfg.Job.UserName, cfg.Job.GroupName = "_www", "_www"
			}
			if err := store.Save(cfg, true); err != nil {
				t.Fatal(err)
			}
			manager := new(testManager)
			m := New(t.Context(), store, manager, 501, locale.English).(*model)
			m.Update(tea.WindowSizeMsg{Width: 110, Height: 24})
			m.Update(m.Init()())
			stale := New(t.Context(), store, manager, 501, locale.English).(*model)
			stale.Update(stale.Init()())

			focusField(t, m, "Scope")
			special(m, tea.KeyEnter)
			if tt.from == job.Daemon {
				special(m, tea.KeyLeft)
			} else {
				special(m, tea.KeyRight)
			}
			special(m, tea.KeyEnter)
			focusField(t, m, "WorkingDirectory")
			special(m, tea.KeyEnter)
			paste(m, "/private/tmp")
			special(m, tea.KeyEnter)

			read := func() job.Config {
				t.Helper()
				list, err := store.List()
				if err != nil || len(list) != 1 {
					t.Fatalf("jobs = %+v, err = %v", list, err)
				}
				return list[0]
			}
			confirm := func() tea.Msg {
				t.Helper()
				calls := manager.calls
				cmd := press(m, 'y')
				if cmd == nil {
					t.Fatal("confirmation did not schedule an operation")
				}
				if tt.from != job.UserAgent {
					if manager.calls != calls {
						t.Fatal("old job was touched before authentication")
					}
					// Simulate successful sudo without running it.
					_, cmd = m.Update(authenticated{})
					if cmd == nil {
						t.Fatal("sudo response did not schedule the move")
					}
				}
				return cmd()
			}
			if cmd := control(m, 's'); cmd != nil {
				t.Fatal("Ctrl+S scheduled a move without confirmation")
			}
			view := ansi.Strip(m.View().Content)
			for _, text := range []string{string(tt.from) + " → " + string(tt.to), "Save the new Scope disabled", "From:", "To:"} {
				if !strings.Contains(view, text) {
					t.Fatalf("confirmation missing %q:\n%s", text, view)
				}
			}
			special(m, tea.KeyEsc)
			if got := read(); !sameJobConfig(got, cfg) || manager.calls != 0 {
				t.Fatalf("cancelling the move changed state: %+v, calls %d", got, manager.calls)
			}
			manager.err = errors.New("retirement refused")
			control(m, 's')
			m.Update(confirm())
			if got := read(); !sameJobConfig(got, cfg) || !m.draft.pending() || !strings.Contains(m.View().Content, "retirement refused") {
				t.Fatalf("failed scope move changed state or lost the draft: %+v, %v", got, m.problem)
			}
			manager.err = nil
			control(m, 's')
			_, reload := m.Update(confirm())
			if reload == nil {
				t.Fatalf("scope move did not save: %v", m.problem)
			}
			m.Update(reload())
			got := read()
			if got.Scope != tt.to || got.Enabled || got.Job.Label != cfg.Job.Label || got.Job.WorkingDirectory != "/private/tmp" ||
				got.Job.UserName != "" || got.Job.GroupName != "" {
				t.Fatalf("moved job = %+v", got)
			}
			if manager.calls != 2 || manager.enabled || !sameJobConfig(manager.cfg, cfg) {
				t.Fatalf("move should only disable the original job: %+v, calls %d", manager.cfg, manager.calls)
			}
			if tt.from == job.UserAgent {
				stale.Update(press(stale, 'e')())
				if manager.calls != 2 || stale.problem == nil {
					t.Fatal("a stale TUI could still apply the retired scope")
				}
			}
			if cmd := press(m, 'e'); cmd == nil || m.confirm != nil {
				t.Fatal("applying the new scope must request sudo without another confirmation")
			}
			_, cmd := m.Update(authenticated{})
			if cmd == nil {
				t.Fatal("applying the new scope did not resume after authentication")
			}
			m.Update(cmd())
			if manager.calls != 3 || !manager.enabled || !sameJobConfig(manager.cfg, got) {
				t.Fatalf("apply did not use the new scope: %+v", manager.cfg)
			}
		})
	}
}

func TestInlineValidationUsesSelectedLanguage(t *testing.T) {
	for _, tt := range []struct {
		lang  locale.Language
		label string
		path  string
	}{
		{locale.English, "reverse-DNS identifier", "absolute path"},
		{locale.Russian, "идентификатор reverse-DNS", "абсолютный путь"},
	} {
		t.Run(tt.label, func(t *testing.T) {
			m := New(t.Context(), job.NewStore(t.TempDir(), ""), new(testManager), 501, tt.lang).(*model)
			m.busy = false
			m.draft = newDraft(job.Config{Scope: job.UserAgent, Job: job.Job{Label: "com.example.task", ProgramArguments: []string{"/usr/bin/true"}}}, true, tt.lang)
			m.inFields = true
			for _, item := range []struct {
				field, input, want string
			}{
				{"Label", "invalid", tt.label},
				{tt.lang.Text("[0] Executable", "[0] Программа"), "relative", tt.path},
			} {
				focusField(t, m, item.field)
				m.beginEditor()
				m.editor.text = item.input
				if m.acceptEditor() || !strings.Contains(locale.ErrorText(tt.lang, m.problem), item.want) {
					t.Fatalf("%s: error = %v", item.field, m.problem)
				}
				m.editor = nil
			}
		})
	}
}

func TestLocalizedValidationAndStaleMove(t *testing.T) {
	for _, tt := range []struct {
		lang     locale.Language
		label    string
		path     string
		conflict string
	}{
		{locale.English, "reverse-DNS identifier", "absolute path", "job changed on disk"},
		{locale.Russian, "идентификатор reverse-DNS", "абсолютный путь", "задание на диске изменилось"},
	} {
		t.Run(tt.label, func(t *testing.T) {
			store := job.NewStore(t.TempDir(), "")
			cfg := job.Config{Scope: job.UserAgent, Job: job.Job{Label: "com.example.task", ProgramArguments: []string{"/usr/bin/true"}}}
			if err := store.Save(cfg, true); err != nil {
				t.Fatal(err)
			}
			manager := new(testManager)
			m := New(t.Context(), store, manager, 501, tt.lang).(*model)
			m.Update(m.Init()())
			for _, item := range []struct {
				err  error
				want string
			}{
				{job.ValidateLabel("bad"), tt.label},
				{job.ValidatePath("relative"), tt.path},
			} {
				m.showError(item.err)
				if text := locale.ErrorText(tt.lang, m.problem); !strings.Contains(text, item.want) {
					t.Fatalf("validation error = %q, want %q", text, item.want)
				}
			}
			m.draft.base.Scope = job.GlobalAgent
			m.draft.dirty = true
			current := cfg
			current.Job.WorkingDirectory = "/tmp"
			if err := store.Save(current, false); err != nil {
				t.Fatal(err)
			}
			control(m, 's')
			cmd := press(m, 'y')
			if cmd == nil {
				t.Fatal("move confirmation did not schedule an operation")
			}
			m.Update(cmd())
			if manager.calls != 0 || m.problem == nil || !strings.Contains(locale.ErrorText(tt.lang, m.problem), tt.conflict) {
				t.Fatalf("stale move: calls=%d, error=%v", manager.calls, m.problem)
			}
			press(m, '!')
			if !strings.Contains(m.View().Content, tt.conflict) {
				t.Fatal("localized error details not displayed")
			}
		})
	}
}

func TestEmptyEditorIsCompactAndLocalized(t *testing.T) {
	for _, tt := range []struct {
		lang                        locale.Language
		left, right, schedule, hint string
	}{
		{locale.English, "YAML files", "Parameters", "SCHEDULE AND TRIGGERS", "Directory the program starts in"},
		{locale.Russian, "Файлы YAML", "Параметры", "РАСПИСАНИЕ И ТРИГГЕРЫ", "Рабочий каталог при запуске"},
	} {
		t.Run(tt.left, func(t *testing.T) {
			m := New(t.Context(), job.NewStore(t.TempDir(), ""), new(testManager), 501, tt.lang).(*model)
			m.Update(tea.WindowSizeMsg{Width: 108, Height: 30})
			m.Update(loaded{jobs: []job.Config{{Scope: job.UserAgent, Job: job.Job{
				Label: "com.example.job", ProgramArguments: []string{"/usr/bin/true"},
			}}}})
			focusField(t, m, "WorkingDirectory")
			special(m, tea.KeyEnter)
			view := ansi.Strip(m.View().Content)
			for _, text := range []string{tt.left, tt.right, tt.hint} {
				if !strings.Contains(view, text) {
					t.Fatalf("localized editor missing %q:\n%s", text, view)
				}
			}
			_, fields, ok := strings.Cut(view, "WorkingDirectory: ")
			row, rest, _ := strings.Cut(fields, "\n")
			next, _, _ := strings.Cut(rest, "\n")
			before, _, found := strings.Cut(view, tt.schedule)
			rows := strings.Split(before, "\n")
			if !found || len(rows) < 2 {
				t.Fatalf("missing schedule section:\n%s", view)
			}
			panes := strings.Split(rows[len(rows)-2], "│")
			if !ok || !strings.Contains(row, "/path/to/workdir") || !strings.Contains(next, "EnvironmentVariables") ||
				len(panes) != 5 || strings.TrimSpace(panes[3]) != "" {
				t.Fatalf("editor must stay inline and the next section must have a spacer:\n%s", view)
			}
			if cmd := control(m, 's'); cmd != nil {
				t.Fatal("an untouched placeholder changed YAML")
			}
		})
	}
}

func TestArgumentEditingPreservesSpecialValuesAndOrder(t *testing.T) {
	store := job.NewStore(t.TempDir(), "")
	cfg := job.Config{Scope: job.UserAgent, Job: job.Job{
		Label: "com.example.task", ProgramArguments: []string{"/usr/bin/true", "existing\tvalue\r", "to delete", "also delete"},
		EnvironmentVariables: map[string]string{"OLD1": "x", "OLD2": "y"},
	}}
	if err := store.Save(cfg, true); err != nil {
		t.Fatal(err)
	}
	m := New(t.Context(), store, new(testManager), 501, locale.English).(*model)
	m.Update(m.Init()())
	focusField(t, m, "[1]")
	special(m, tea.KeyEnter)
	special(m, tea.KeyEnter)
	if cmd := control(m, 's'); cmd != nil {
		t.Fatal("opening and accepting a special value changed it")
	}
	focusField(t, m, "[2]")
	press(m, 'd')
	special(m, tea.KeyDelete)
	focusField(t, m, "+ Add argument")
	special(m, tea.KeyEnter)
	paste(m, "new\tvalue\r")
	special(m, tea.KeyEnter)
	special(m, tea.KeyEnter)
	paste(m, "one")
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter, Mod: tea.ModAlt})
	paste(m, "two")
	special(m, tea.KeyEnter)
	focusField(t, m, "EnvironmentVariables")
	special(m, tea.KeyDown)
	press(m, 'd')
	press(m, 'd')
	if strings.Contains(ansi.Strip(m.View().Content), "OLD1") {
		t.Fatal("removed variable still appears in the view")
	}
	focusField(t, m, "[0] Executable")
	press(m, 'd')
	focusField(t, m, "Label")
	press(m, 'd')
	cmd := control(m, 's')
	if cmd == nil {
		t.Fatalf("save not scheduled: %v", m.problem)
	}
	_, reload := m.Update(cmd())
	if reload == nil {
		t.Fatalf("arguments not saved: %v", m.problem)
	}
	m.Update(reload())
	got, _ := m.selected()
	want := []string{"/usr/bin/true", "existing\tvalue\r", "new\tvalue\r", "one\ntwo"}
	if !reflect.DeepEqual(got.Job.ProgramArguments, want) || len(got.Job.EnvironmentVariables) != 0 || got.Job.Label != cfg.Job.Label {
		t.Fatalf("saved job = %+v, want argv %#v, the original Label and no environment", got.Job, want)
	}
}

func TestScopeShortcutsShowOnlyDaemonAccountFields(t *testing.T) {
	m := New(t.Context(), job.NewStore(t.TempDir(), ""), new(testManager), 501, locale.English).(*model)
	m.Update(tea.WindowSizeMsg{Width: 110, Height: 36})
	m.Update(loaded{jobs: []job.Config{{Scope: job.UserAgent, Job: job.Job{
		Label: "com.example.task", ProgramArguments: []string{"/usr/bin/true"},
	}}}})
	focusField(t, m, "Scope")
	check := func(scope job.Scope, visible bool) {
		t.Helper()
		view := ansi.Strip(m.View().Content)
		if !strings.Contains(view, "▸ Scope: "+string(scope)) {
			t.Fatalf("Scope should change in place to %q:\n%s", scope, view)
		}
		for _, text := range []string{"ACCOUNT", "UserName", "GroupName"} {
			if strings.Contains(view, text) != visible {
				t.Fatalf("%s: visibility of %q should be %v", scope, text, visible)
			}
		}
	}
	check(job.UserAgent, false)
	press(m, 'l')
	check(job.UserAgent, false)
	press(m, 'j')
	if !strings.Contains(ansi.Strip(m.View().Content), "▸ ProgramArguments") || m.draft.base.Scope != job.UserAgent {
		t.Fatal("j in NORMAL must navigate rather than change the scope")
	}
	press(m, 'k')
	change := func(key rune) {
		special(m, tea.KeyEnter)
		press(m, key)
		special(m, tea.KeyEsc)
	}
	change('l')
	check(job.GlobalAgent, false)
	change('l')
	check(job.Daemon, true)
	change('h')
	check(job.GlobalAgent, false)
	change('h')
	check(job.UserAgent, false)
	if cmd := control(m, 's'); cmd != nil {
		t.Fatal("cycling back to the saved scope should not open a move prompt")
	}
	special(m, tea.KeyEnd)
	if view := ansi.Strip(m.View().Content); !strings.Contains(view, "▸ StandardErrorPath") {
		t.Fatalf("navigation should end at the last visible field:\n%s", view)
	}
}

func TestRenameSavedLabel(t *testing.T) {
	store := job.NewStore(t.TempDir(), "")
	cfg := job.Config{Scope: job.UserAgent, Enabled: true, Job: job.Job{
		Label: "com.example.before", ProgramArguments: []string{"/usr/bin/true", "preserve me"},
	}}
	if err := store.Save(cfg, true); err != nil {
		t.Fatal(err)
	}
	manager := new(testManager)
	m := New(t.Context(), store, manager, 501, locale.English).(*model)
	m.Update(tea.WindowSizeMsg{Width: 110, Height: 24})
	m.Update(m.Init()())

	focusField(t, m, "Label")
	special(m, tea.KeyEnter)
	control(m, 'u')
	paste(m, "com.example.after")
	if cmd := control(m, 's'); cmd != nil {
		t.Fatal("renaming should require confirmation before touching launchd or YAML")
	}
	for _, text := range []string{"Rename Label", "com.example.before → com.example.after", "com.example.before.plist", "com.example.after.plist"} {
		if !strings.Contains(ansi.Strip(m.View().Content), text) {
			t.Fatalf("rename confirmation missing %q", text)
		}
	}
	special(m, tea.KeyEsc)
	if list, err := store.List(); err != nil || !sameJobConfigs(list, cfg) || manager.calls != 0 {
		t.Fatalf("cancel changed a saved job: %+v, %v, calls %d", list, err, manager.calls)
	}

	control(m, 's')
	cmd := press(m, 'y')
	if cmd == nil {
		t.Fatal("could not confirm rename")
	}
	_, reload := m.Update(cmd())
	if reload == nil {
		t.Fatalf("rename failed: %v", m.problem)
	}
	m.Update(reload())
	got, ok := m.selected()
	if !ok || len(m.jobs) != 1 || got.Enabled || got.Scope != cfg.Scope || got.Job.Label != "com.example.after" ||
		!reflect.DeepEqual(got.Job.ProgramArguments, cfg.Job.ProgramArguments) {
		t.Fatalf("incorrect renamed job selected: %+v", m.jobs)
	}
	if manager.calls != 1 || manager.enabled || !sameJobConfig(manager.cfg, cfg) {
		t.Fatalf("rename must only retire the old job, got %+v (%d calls)", manager.cfg, manager.calls)
	}
}

func TestDeleteTheLastFile(t *testing.T) {
	store := job.NewStore(t.TempDir(), "")
	cfg := job.Config{Scope: job.UserAgent, Enabled: true, Job: job.Job{
		Label: "com.example.last", ProgramArguments: []string{"/usr/bin/true"},
	}}
	if err := store.Save(cfg, true); err != nil {
		t.Fatal(err)
	}
	manager := new(testManager)
	m := New(t.Context(), store, manager, 501, locale.English).(*model)
	m.Update(tea.WindowSizeMsg{Width: 110, Height: 24})
	m.Update(m.Init()())

	if cmd := special(m, tea.KeyBackspace); cmd != nil || !strings.Contains(m.View().Content, "Delete this YAML permanently?") {
		t.Fatal("Backspace should only open a confirmation")
	}
	special(m, tea.KeyEsc)
	if list, err := store.List(); err != nil || !sameJobConfigs(list, cfg) || manager.calls != 0 {
		t.Fatalf("cancelling deletion changed saved state: %+v, %v, calls %d", list, err, manager.calls)
	}
	confirm := func() tea.Msg {
		t.Helper()
		special(m, tea.KeyDelete)
		cmd := press(m, 'y')
		if cmd == nil {
			t.Fatal("Delete did not offer confirmation on the last job")
		}
		return cmd()
	}
	manager.err = errors.New("retirement refused")
	m.Update(confirm())
	if list, err := store.List(); err != nil || !sameJobConfigs(list, cfg) || !strings.Contains(m.View().Content, "retirement refused") {
		t.Fatalf("failed retirement must preserve YAML and show the error: %+v, %v", list, err)
	}
	manager.err = nil
	_, reload := m.Update(confirm())
	if reload == nil {
		t.Fatalf("deletion failed: %v", m.problem)
	}
	m.Update(reload())
	if list, err := store.List(); err != nil || len(list) != 0 {
		t.Fatalf("the last YAML is still present: %+v, %v", list, err)
	}
	if _, ok := m.selected(); ok || !strings.Contains(m.View().Content, "No YAML files") ||
		manager.calls != 2 || manager.enabled || !sameJobConfig(manager.cfg, cfg) {
		t.Fatal("deleting the last file must retire the old job and leave the empty file pane")
	}
	if cmd := special(m, tea.KeyDelete); cmd != nil || m.confirm != nil {
		t.Fatal("deleting on an empty list should have no effect")
	}
}

func TestDeleteSavedJobKeepsNewDraftAndItsIncompleteInput(t *testing.T) {
	store := job.NewStore(t.TempDir(), "")
	old := job.Config{Scope: job.UserAgent, Enabled: true, Job: job.Job{
		Label: "com.example.previous", ProgramArguments: []string{"/usr/bin/true"},
	}}
	if err := store.Save(old, true); err != nil {
		t.Fatal(err)
	}
	manager := new(testManager)
	m := New(t.Context(), store, manager, 501, locale.English).(*model)
	m.Update(tea.WindowSizeMsg{Width: 110, Height: 30})
	m.Update(m.Init()())
	press(m, 'n')
	paste(m, "com.example.new")
	special(m, tea.KeyEsc)
	focusField(t, m, "[0] Executable")
	press(m, 'i')
	paste(m, "unfinished")
	special(m, tea.KeyEsc)
	special(m, tea.KeyTab)
	special(m, tea.KeyDown)
	if cfg, ok := m.selected(); !ok || cfg.Job.Label != old.Job.Label {
		t.Fatal("cannot select an existing job while creating a new one")
	}
	if cmd := special(m, tea.KeyBackspace); cmd != nil || !strings.Contains(m.View().Content, "Delete this YAML permanently?") {
		t.Fatal("the existing job must still require explicit deletion confirmation")
	}
	cmd := press(m, 'y')
	if cmd == nil {
		t.Fatal("cannot confirm deletion")
	}
	_, reload := m.Update(cmd())
	if reload == nil {
		t.Fatalf("cannot delete the saved job: %v", m.problem)
	}
	m.Update(reload())
	if list, err := store.List(); len(list) != 0 || err != nil || manager.calls != 1 ||
		manager.enabled || !sameJobConfig(manager.cfg, old) {
		t.Fatalf("deletion did not just retire the old job: %+v, %v, %+v", list, err, manager)
	}
	view := ansi.Strip(m.View().Content)
	if !strings.Contains(view, "New YAML") || !strings.Contains(view, "unfinished") {
		t.Fatalf("reloading after deletion lost input from the new draft:\n%s", view)
	}

	special(m, tea.KeyTab)
	press(m, 'i')
	control(m, 'u')
	paste(m, "/usr/bin/false")
	special(m, tea.KeyEsc)
	cmd = control(m, 's')
	if cmd == nil {
		t.Fatalf("cannot save the preserved draft: %v", m.problem)
	}
	_, reload = m.Update(cmd())
	if reload == nil {
		t.Fatalf("saving preserved draft failed: %v", m.problem)
	}
	m.Update(reload())
	got, ok := m.selected()
	if !ok || got.Job.Label != "com.example.new" || !reflect.DeepEqual(got.Job.ProgramArguments, []string{"/usr/bin/false"}) {
		t.Fatalf("incorrect job saved after deleting the previous one: %+v", got)
	}
}

func TestDirectPrivilegedActionDoesNotResumeAfterShrinkOrSudoFailure(t *testing.T) {
	store := job.NewStore(t.TempDir(), "")
	cfg := job.Config{Scope: job.Daemon, Job: job.Job{
		Label: "com.example.service", ProgramArguments: []string{"/usr/bin/true"},
	}}
	if err := store.Save(cfg, true); err != nil {
		t.Fatal(err)
	}
	manager := new(testManager)
	m := New(t.Context(), store, manager, 501, locale.English).(*model)
	m.Update(m.Init()())
	start := func() {
		t.Helper()
		if cmd := press(m, 'e'); cmd == nil || m.confirm != nil || manager.calls != 0 {
			t.Fatal("e must request authentication directly before applying the daemon")
		}
		// The terminal command is deliberately not executed.
	}
	start()
	m.Update(tea.WindowSizeMsg{Width: 49, Height: 24})
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	if _, cmd := m.Update(authenticated{}); cmd != nil {
		t.Fatal("a terminal that shrank during authentication must not apply the daemon")
	}
	start()
	if _, cmd := m.Update(authenticated{err: errors.New("denied")}); cmd != nil {
		t.Fatal("failed sudo authentication must not apply the daemon")
	}
	if list, err := store.List(); err != nil || !sameJobConfigs(list, cfg) || manager.calls != 0 {
		t.Fatalf("cancelled requests modified jobs: %+v, %v, calls %d", list, err, manager.calls)
	}
}

func TestUnfinishedInputWarnsButDoesNotBlockOtherFields(t *testing.T) {
	store := job.NewStore(t.TempDir(), "")
	cfg := job.Config{Scope: job.UserAgent, Job: job.Job{
		Label: "com.example.task", ProgramArguments: []string{"/usr/bin/true"},
	}}
	if err := store.Save(cfg, true); err != nil {
		t.Fatal(err)
	}
	m := New(t.Context(), store, new(testManager), 501, locale.English).(*model)
	m.Update(tea.WindowSizeMsg{Width: 110, Height: 34})
	m.Update(m.Init()())

	focusField(t, m, "EnvironmentVariables")
	special(m, tea.KeyEnter)
	paste(m, "NEW_NAME")
	special(m, tea.KeyEsc)
	view := ansi.Strip(m.View().Content)
	if !strings.Contains(view, "NORMAL") || !strings.Contains(view, "NEW_NAME") ||
		!strings.Contains(view, "Unfinished input:") || !strings.Contains(view, "NAME=value") {
		t.Fatalf("Escape did not warn and retain the incomplete variable:\n%s", view)
	}

	special(m, tea.KeyDown) // StartCalendarInterval
	press(m, 'i')
	paste(m, "Hour=24")
	special(m, tea.KeyTab)
	view = ansi.Strip(m.View().Content)
	if !strings.Contains(view, "▸ StartInterval") || !strings.Contains(view, "! 2 unfinished") {
		t.Fatalf("Tab did not leave the incomplete calendar rule and advance:\n%s", view)
	}
	press(m, 'i')
	paste(m, "60")
	special(m, tea.KeyEsc)
	if cmd := control(m, 's'); cmd != nil || !strings.Contains(m.View().Content, "Unfinished input:") {
		t.Fatal("saving must warn without scheduling a write while values are incomplete")
	}
	if list, err := store.List(); err != nil || !sameJobConfigs(list, cfg) {
		t.Fatalf("unfinished input modified the saved YAML: %+v, %v", list, err)
	}
	// Save placed the cursor on the first unfinished value.
	press(m, 'i')
	paste(m, "=with spaces")
	special(m, tea.KeyEsc)
	focusField(t, m, "StartCalendarInterval")
	press(m, 'i')
	control(m, 'u')
	paste(m, "Hour=23")
	special(m, tea.KeyEsc)
	cmd := control(m, 's')
	if cmd == nil {
		t.Fatalf("corrected input did not save: %v", m.problem)
	}
	_, reload := m.Update(cmd())
	if reload == nil {
		t.Fatalf("saving corrected input failed: %v", m.problem)
	}
	m.Update(reload())
	got, _ := m.selected()
	job := got.Job
	if job.EnvironmentVariables["NEW_NAME"] != "with spaces" || job.StartInterval == nil || *job.StartInterval != 60 ||
		len(job.StartCalendarInterval) != 1 || job.StartCalendarInterval[0].Hour == nil || *job.StartCalendarInterval[0].Hour != 23 {
		t.Fatalf("correcting the inputs lost draft changes: %+v", job)
	}
}

func TestUnfinishedCollectionInputFollowsItsEntry(t *testing.T) {
	store := job.NewStore(t.TempDir(), "")
	cfg := job.Config{Scope: job.UserAgent, Job: job.Job{
		Label: "com.example.task", ProgramArguments: []string{"/usr/bin/true"},
		EnvironmentVariables: map[string]string{"A": "remove", "B": "change", "C": "keep"},
	}}
	if err := store.Save(cfg, true); err != nil {
		t.Fatal(err)
	}
	m := New(t.Context(), store, new(testManager), 501, locale.English).(*model)
	m.Update(m.Init()())
	focusField(t, m, "EnvironmentVariables")
	special(m, tea.KeyDown)
	special(m, tea.KeyDown)
	press(m, 'i')
	control(m, 'u')
	paste(m, "B")
	special(m, tea.KeyEsc)
	special(m, tea.KeyUp)
	press(m, 'd')
	press(m, 'i')
	paste(m, "=updated")
	special(m, tea.KeyEsc)
	cmd := control(m, 's')
	if cmd == nil {
		t.Fatalf("could not save after deleting the preceding entry: %v", m.problem)
	}
	_, reload := m.Update(cmd())
	if reload == nil {
		t.Fatalf("corrected entry did not save: %v", m.problem)
	}
	m.Update(reload())
	got, _ := m.selected()
	if want := map[string]string{"B": "updated", "C": "keep"}; !reflect.DeepEqual(got.Job.EnvironmentVariables, want) {
		t.Fatalf("saved variables = %q, want %q", got.Job.EnvironmentVariables, want)
	}
}

func TestTabOpensAddRowsWithoutEditingExistingValues(t *testing.T) {
	hour := 9
	cfg := job.Config{Scope: job.UserAgent, Job: job.Job{
		Label: "com.example.task", ProgramArguments: []string{"/usr/bin/true", "--existing"},
		EnvironmentVariables: map[string]string{"SET": "existing"}, StartCalendarInterval: job.Schedule{{Hour: &hour}},
		WatchPaths: []string{"/tmp/watched"}, QueueDirectories: []string{"/tmp/queued"},
	}}
	m := New(t.Context(), job.NewStore(t.TempDir(), ""), new(testManager), 501, locale.English).(*model)
	m.Update(tea.WindowSizeMsg{Width: 110, Height: 34})
	m.Update(loaded{jobs: []job.Config{cfg}})
	checkInsert := func(label string) {
		t.Helper()
		view := ansi.Strip(m.View().Content)
		if !strings.Contains(view, "INSERT") || !strings.Contains(view, "▸ "+label+":") {
			t.Fatalf("expected to edit %s directly:\n%s", label, view)
		}
	}
	for _, tt := range []struct{ from, add string }{
		{"Scope", "+ Add argument"},
		{"[0] Executable", "+ Add argument"},
		{"WorkingDirectory", "+ Add variable"},
		{"+ Add variable", "+ Add calendar rule"},
		{"KeepAlive", "+ Add watch path"},
		{"+ Add watch path", "+ Add queue directory"},
	} {
		focusField(t, m, tt.from)
		special(m, tea.KeyEnter)
		special(m, tea.KeyTab)
		checkInsert(tt.add)
		special(m, tea.KeyEsc)
	}
	focusField(t, m, "ProgramArguments")
	press(m, 'i')
	checkInsert("+ Add argument")
	if cmd := control(m, 's'); cmd != nil || m.draft.pending() {
		t.Fatal("opening an empty add row and saving should not add an empty entry")
	}
}

func TestUnfinishedInputWarnsBeforeQuitWithoutSaving(t *testing.T) {
	cfg := job.Config{Scope: job.UserAgent, Job: job.Job{
		Label: "com.example.task", ProgramArguments: []string{"/usr/bin/true"},
	}}
	m := New(t.Context(), job.NewStore(t.TempDir(), ""), new(testManager), 501, locale.English).(*model)
	m.Update(loaded{jobs: []job.Config{cfg}})
	focusField(t, m, "EnvironmentVariables")
	press(m, 'i')
	paste(m, "INCOMPLETE")
	special(m, tea.KeyEsc)
	if cmd := press(m, 'q'); cmd != nil || !strings.Contains(m.View().Content, "q again to exit without saving") {
		t.Fatal("the first q must warn before leaving unfinished input")
	}
	if cmd := press(m, 'q'); cmd == nil {
		t.Fatal("q after the warning must allow quitting without saving")
	}
}
