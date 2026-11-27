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
	press(m, 'q') // Close the error document, not the program.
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
