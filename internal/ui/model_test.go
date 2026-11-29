package ui

import (
	"context"
	"errors"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"git.eremezov.ru/e.remezov/tui-plist-editor/internal/job"
	"git.eremezov.ru/e.remezov/tui-plist-editor/internal/locale"
	"github.com/charmbracelet/x/ansi"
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
	if cmd := press(m, 'e'); cmd != nil || !strings.Contains(m.View().Content, "gui/501") {
		t.Fatal("expected a confirmation before applying")
	}
	press(m, 'n')
	check(false, 0)
	manager.err = errors.New("bootstrap refused")
	press(m, 'e')
	m.Update(press(m, 'y')())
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
	press(m, 'e')
	_, reload := m.Update(press(m, 'y')())
	m.Update(reload())
	check(true, 2)
	if !manager.enabled {
		t.Fatal("enable request was inverted")
	}
	press(m, 'd')
	_, reload = m.Update(press(m, 'y')())
	m.Update(reload())
	check(false, 3)
	if manager.enabled {
		t.Fatal("disable request was inverted")
	}
}

func TestFormDecodesStructuredValues(t *testing.T) {
	d := newDraft(job.Config{Scope: job.Daemon, Job: job.Job{
		Label: "com.example.event", UserName: "_www",
		ProgramArguments: []string{"/usr/bin/true", "x y", "", "a\nb"},
	}}, true, locale.English)
	d.env = `{"VAR":"one value"}`
	d.calendar = `[{"Hour":0},{"Weekday":7}]`
	d.keepAlive = `{"SuccessfulExit":false}`
	cfg, err := d.config()
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"/usr/bin/true", "x y", "", "a\nb"}; !reflect.DeepEqual(cfg.Job.ProgramArguments, want) {
		t.Fatalf("argv = %#v, want %#v", cfg.Job.ProgramArguments, want)
	}
	calendar := cfg.Job.StartCalendarInterval
	if len(calendar) != 2 || calendar[0].Hour == nil || *calendar[0].Hour != 0 || calendar[0].Minute != nil {
		t.Fatalf("calendar = %#v", calendar)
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
	for _, text := range []string{"com.e.first.yaml", "+ Черновик", "Label", "Scope", "ProgramArguments", "WorkingDirectory", "EnvironmentVariables", "StartCalendarInterval", "StartInterval", "RunAtLoad", "KeepAlive", "WatchPaths", "QueueDirectories", "StandardOutPath", "StandardErrorPath"} {
		if !strings.Contains(ansi.Strip(m.View().Content), text) {
			t.Fatalf("the two panes must show %q while entering a new label", text)
		}
	}
	paste(m, "com.example.edited")
	special(m, tea.KeyTab)
	special(m, tea.KeyEnter)
	special(m, tea.KeyRight)
	special(m, tea.KeyRight)
	special(m, tea.KeyTab)

	special(m, tea.KeyEnter)
	paste(m, "relative/path")
	if cmd := control(m, 's'); cmd != nil || m.editor == nil {
		t.Fatal("relative executable path closed the editor or scheduled a write")
	}
	if !strings.Contains(m.View().Content, "ProgramArguments:") {
		t.Fatal("invalid executable did not identify the field")
	}
	special(m, tea.KeyEsc)
	special(m, tea.KeyEnter)
	paste(m, "/usr/bin/true")
	special(m, tea.KeyTab)
	special(m, tea.KeyEnter)
	arg := `  ["two words"] $HOME  `
	paste(m, arg)
	special(m, tea.KeyEnter)
	special(m, tea.KeyEnter)
	special(m, tea.KeyEnter) // An explicitly empty argument.

	focusField(t, m, "EnvironmentVariables")
	special(m, tea.KeyEnter)
	paste(m, "{")
	if cmd := control(m, 's'); cmd != nil || m.editor == nil || !strings.Contains(m.View().Content, "EnvironmentVariables:") {
		t.Fatal("invalid JSON closed the editor, scheduled a write or did not identify the field")
	}
	special(m, tea.KeyEnter)
	if !strings.Contains(m.editor.text, "\n") {
		t.Fatal("Enter did not insert a newline in a JSON field")
	}
	paste(m, `"VAR":"one value"}`)
	control(m, 'f')
	if !strings.Contains(ansi.Strip(m.View().Content), `    "VAR": "one value"`) {
		t.Fatal("formatted JSON did not show the key on its own indented row")
	}
	special(m, tea.KeyTab)
	press(m, 'e')
	if m.confirm != nil || manager.calls != 0 {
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
		!reflect.DeepEqual(got.Job.ProgramArguments, wantArgs) || got.Job.EnvironmentVariables["VAR"] != "one value" {
		t.Fatalf("saved and selected wrong job: %+v", got)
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
	press(m, 'n')
	paste(m, "com.example.unsaved")
	special(m, tea.KeyEnter)
	special(m, tea.KeyTab)
	special(m, tea.KeyDown)
	if !m.draft.create || m.index != 0 || !strings.Contains(m.View().Content, "Есть черновик") {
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
	press(clean, 'e')
	if clean.confirm == nil {
		t.Fatal("a returned toggle still blocked applying the saved file")
	}
	special(clean, tea.KeyEsc)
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

func TestTinyWindowBlocksConfirmationsOnBothAxes(t *testing.T) {
	store := job.NewStore(t.TempDir(), "")
	cfg := job.Config{Scope: job.UserAgent, Job: job.Job{Label: "com.example.task", ProgramArguments: []string{"/usr/bin/true"}}}
	if err := store.Save(cfg, true); err != nil {
		t.Fatal(err)
	}
	manager := new(testManager)
	m := New(t.Context(), store, manager, 501, locale.Russian).(*model)
	m.Update(m.Init()())
	for _, size := range []tea.WindowSizeMsg{{Width: 49, Height: 24}, {Width: 80, Height: 11}} {
		press(m, 'e')
		if m.confirm == nil {
			t.Fatal("expected a visible confirmation at a supported size")
		}
		m.Update(size)
		if m.confirm != nil || m.doc != nil {
			t.Fatalf("shrink to %d x %d kept the confirmation open", size.Width, size.Height)
		}
		view := m.View().Content
		if !strings.Contains(view, "50 × 12") || strings.Contains(view, "Установить или обновить") {
			t.Fatalf("the tiny window must show only the size warning: %q", view)
		}
		press(m, 'e')
		press(m, 'd')
		press(m, 'y')
		if m.confirm != nil || manager.calls != 0 {
			t.Fatalf("the tiny window opened or executed an invisible confirmation, calls: %d", manager.calls)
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
	press(m, 'e')
	if m.confirm == nil || !strings.Contains(m.View().Content, "Установить или обновить") {
		t.Fatal("the confirmation must reopen visibly after an explicit e at a supported size")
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
				press(stale, 'e')
				stale.Update(press(stale, 'y')())
				if manager.calls != 2 || stale.problem == nil {
					t.Fatal("a stale TUI could still apply the retired scope")
				}
			}
			press(m, 'e')
			if !strings.Contains(m.View().Content, "/test/Library/LaunchAgents/com.example.task.plist") {
				t.Fatal("apply did not use the new target")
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
				{"ProgramArguments", "relative", tt.path},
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
		{locale.English, "YAML files", "Parameters", "SCHEDULE AND TRIGGERS", "JSON object of string variables"},
		{locale.Russian, "Файлы YAML", "Параметры", "РАСПИСАНИЕ И ТРИГГЕРЫ", "JSON-словарь строковых переменных"},
	} {
		t.Run(tt.left, func(t *testing.T) {
			m := New(t.Context(), job.NewStore(t.TempDir(), ""), new(testManager), 501, tt.lang).(*model)
			m.Update(tea.WindowSizeMsg{Width: 108, Height: 30})
			m.Update(loaded{jobs: []job.Config{{Scope: job.UserAgent, Job: job.Job{
				Label: "com.example.job", ProgramArguments: []string{"/usr/bin/true"},
			}}}})
			focusField(t, m, "EnvironmentVariables")
			special(m, tea.KeyEnter)
			view := ansi.Strip(m.View().Content)
			for _, text := range []string{tt.left, tt.right, tt.hint} {
				if !strings.Contains(view, text) {
					t.Fatalf("localized editor missing %q:\n%s", text, view)
				}
			}
			_, fields, ok := strings.Cut(view, "EnvironmentVariables: ")
			row, rest, _ := strings.Cut(fields, "\n")
			gap, rest, _ := strings.Cut(rest, "\n")
			next, _, _ := strings.Cut(rest, "\n")
			panes := strings.Split(gap, "│")
			if !ok || !strings.Contains(row, `{"LANG":"en_US.UTF-8"}`) || len(panes) != 5 ||
				strings.TrimSpace(panes[3]) != "" || !strings.Contains(next, tt.schedule) {
				t.Fatalf("editor must stay inline and leave exactly one spacer before the next section:\n%s", view)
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
	press(m, 'd')
	if strings.Contains(ansi.Strip(m.View().Content), "OLD1") {
		t.Fatal("cleared JSON still appears in the view")
	}
	focusField(t, m, "ProgramArguments")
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
	m.Update(tea.WindowSizeMsg{Width: 110, Height: 34})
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
	check(job.GlobalAgent, false)
	press(m, 'l')
	check(job.Daemon, true)
	press(m, 'j')
	check(job.GlobalAgent, false)
	press(m, 'j')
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

	press(m, 'd')
	if !strings.Contains(m.View().Content, "YAML is kept") {
		t.Fatal("d on the left should still disable without deleting")
	}
	special(m, tea.KeyEsc)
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
