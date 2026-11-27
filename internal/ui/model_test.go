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
	"github.com/charmbracelet/x/ansi"
)

type testManager struct {
	calls   int
	enabled bool
	err     error
}

func (*testManager) Target(cfg job.Config) (string, error) {
	return filepath.Join("/test/Library/LaunchAgents", cfg.Job.Label+".plist"), nil
}

func (m *testManager) Apply(_ context.Context, _ job.Config, enable bool) error {
	m.calls++
	m.enabled = enable
	return m.err
}

func press(m *model, key rune) tea.Cmd {
	_, cmd := m.Update(tea.KeyPressMsg{Code: key, Text: string(key)})
	return cmd
}

func TestToggleStoresOnlySuccessfulOperations(t *testing.T) {
	store := job.NewStore(t.TempDir(), "")
	cfg := job.Config{Scope: job.UserAgent, Job: job.Job{Label: "com.example.task", ProgramArguments: []string{"/usr/bin/true"}}}
	if err := store.Save(cfg, true); err != nil {
		t.Fatal(err)
	}
	manager := new(testManager)
	m := New(context.Background(), store, manager, 501).(*model)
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

func TestFormDecodesStructuredValuesWithoutShellSplitting(t *testing.T) {
	d := newDraft(job.Config{Scope: job.Daemon, Job: job.Job{Label: "com.example.event", UserName: "_www"}}, true)
	d.argv = `["/usr/bin/true","x y","", "a\nb"]`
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

func TestCreateYAMLFromInlineEditors(t *testing.T) {
	store := job.NewStore(t.TempDir(), "")
	seed := job.Config{Scope: job.UserAgent, Job: job.Job{Label: "com.e.first", ProgramArguments: []string{"/usr/bin/true"}}}
	if err := store.Save(seed, true); err != nil {
		t.Fatal(err)
	}
	manager := new(testManager)
	m := New(t.Context(), store, manager, 501).(*model)
	m.Update(tea.WindowSizeMsg{Width: 110, Height: 34})
	m.Update(m.Init()())

	press(m, 'n')
	for _, text := range []string{"com.e.first.yaml", "+ Черновик", "Label", "Scope", "ProgramArguments", "WorkingDirectory", "EnvironmentVariables", "StartCalendarInterval", "StartInterval", "RunAtLoad", "KeepAlive", "WatchPaths", "QueueDirectories", "StandardOutPath", "StandardErrorPath", "UserName", "GroupName"} {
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
	paste(m, `["/usr/bin/true"`)
	if cmd := control(m, 's'); cmd != nil || m.editor == nil {
		t.Fatal("invalid JSON closed the editor or scheduled a write")
	}
	if !strings.Contains(m.View().Content, "ProgramArguments:") {
		t.Fatal("invalid JSON did not identify the field")
	}
	special(m, tea.KeyEnter)
	if !strings.Contains(m.editor.text, "\n") {
		t.Fatal("Enter did not insert a newline in a JSON field")
	}
	paste(m, `,"two words",""]`)
	control(m, 'f')
	for _, line := range []string{`"/usr/bin/true",`, `"two words",`, `""`} {
		if !strings.Contains(ansi.Strip(m.View().Content), "    "+line) {
			t.Fatalf("formatted editor is missing a separate row for %q", line)
		}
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
	wantArgs := []string{"/usr/bin/true", "two words", ""}
	if !ok || got.Job.Label != "com.example.edited" || got.Enabled || got.Scope != job.Daemon || !reflect.DeepEqual(got.Job.ProgramArguments, wantArgs) {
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
	m := New(t.Context(), store, new(testManager), 501).(*model)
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
	m := New(t.Context(), job.NewStore(t.TempDir(), ""), new(testManager), 501).(*model)
	m.Update(loaded{jobs: []job.Config{{Scope: job.UserAgent, Job: job.Job{Label: "com.example.job", ProgramArguments: []string{"/usr/bin/true"}}}}})
	m.Update(tea.WindowSizeMsg{Width: 56, Height: 14})
	special(m, tea.KeyTab)
	special(m, tea.KeyEnd)
	view := ansi.Strip(m.View().Content)
	for _, text := range []string{".yaml", "GroupName", "только daemon"} {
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
		m := New(t.Context(), store, new(testManager), 501).(*model)
		m.Update(m.Init()())
		return m
	}

	clean := newModel()
	special(clean, tea.KeyTab)
	for range 5 {
		special(clean, tea.KeyDown)
	}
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
	special(dirty, tea.KeyTab)
	for range 4 {
		special(dirty, tea.KeyDown)
	}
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
	m := New(t.Context(), store, manager, 501).(*model)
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
