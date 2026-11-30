package ui

import (
	"reflect"
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/drode1/TUI-Plist-Editor/internal/job"
	"github.com/drode1/TUI-Plist-Editor/internal/locale"
)

func TestSearchFilesByFullName(t *testing.T) {
	m := &model{width: 80, height: 24, lang: locale.English, jobs: []job.Config{
		{Job: job.Job{Label: "com.example.first"}},
		{Job: job.Job{Label: "com.example.second"}},
	}}
	m.resetDraft()
	original := m.draft
	press(m, '/')
	paste(m, "COM.EXAMPLE.SECOND.YAML")
	if !slices.Equal(m.search.matches, []int{1}) || m.index != 0 || m.draft != original {
		t.Fatal("filename preview must match without changing jobs or drafts")
	}
	special(m, tea.KeyEsc)
	if m.search != nil || m.index != 0 || m.draft != original {
		t.Fatal("escape must leave the file selection unchanged")
	}

	original.dirty = true
	press(m, '/')
	paste(m, "SECOND.YAML")
	special(m, tea.KeyEnter)
	if m.search != nil || m.index != 0 || m.draft != original || !strings.Contains(m.notice, "Unsaved draft") {
		t.Fatal("accepting another file must respect the unsaved draft")
	}

	original.dirty = false
	press(m, '/')
	paste(m, "SECOND.YAML")
	special(m, tea.KeyEnter)
	if m.search != nil || m.index != 1 || m.draft.base.Job.Label != "com.example.second" {
		t.Fatal("enter must select the matching file and load its draft")
	}
}

func TestSearchSelectsSavedFileWithoutReplacingNewDraft(t *testing.T) {
	m := &model{width: 80, height: 24, lang: locale.English, jobs: []job.Config{
		{Scope: job.UserAgent, Job: job.Job{Label: "com.example.first", ProgramArguments: []string{"/usr/bin/true"}}},
	}}
	m.draft = newDraft(job.Config{Scope: job.UserAgent}, true, locale.English)
	m.draftRow = true
	original := m.draft
	press(m, '/')
	paste(m, "first.yaml")
	special(m, tea.KeyEnter)
	cfg, ok := m.selected()
	if m.search != nil || m.draft != original || !ok || cfg.Job.Label != "com.example.first" {
		t.Fatal("search must select the saved file while keeping the new draft")
	}
}

func TestSearchFieldsPreviewsWithoutChangingDraft(t *testing.T) {
	args := make([]string, 30)
	args[0], args[1], args[29] = "/usr/bin/tool", "--first-needle", "--last-needle"
	m := &model{width: 80, height: 14, lang: locale.English, jobs: []job.Config{{
		Scope: job.UserAgent, Job: job.Job{Label: "com.example.search", DisplayName: "Photo Backup", ProgramArguments: args},
	}}}
	m.resetDraft()
	m.focusFields(true)
	m.draft.base.Job.Label = "com.example.draft"
	m.draft.dirty = true
	special(m, tea.KeyPgDown)
	originalIndex, originalTop := m.fieldIndex, m.top
	originalDraft := m.draft
	originalConfig := originalDraft.base
	originalConfig.Job.ProgramArguments = slices.Clone(originalConfig.Job.ProgramArguments)

	for _, tc := range []struct {
		query string
		want  []int
	}{
		{"LAB", []int{0}},
		{"EXAMPLE.DRAFT", []int{0}},
		{"DISPLAYNAME", []int{1}},
		{"PHOTO BACKUP", []int{1}},
		{"SCO", []int{2}},
		{"USER-AGENT", []int{2}},
		{"GRAMARG", []int{programArgumentsField}},
		{"/USR/BIN/TOOL", []int{executableField}},
		{"NEEDLE", []int{executableField + 1, executableField + 29}},
		{"empty argument", nil},
		{"add argument", nil},
		{"WorkingDirectory", nil},
		{"/usr/bin/true", nil},
	} {
		press(m, '/')
		paste(m, tc.query)
		if !slices.Equal(m.search.matches, tc.want) {
			t.Fatalf("query %q: matches %v, want %v", tc.query, m.search.matches, tc.want)
		}
		if len(tc.want) == 0 {
			if help, _ := m.searchHelp(); help != "No matches" {
				t.Fatalf("query %q: no-match help = %q", tc.query, help)
			}
			special(m, tea.KeyEnter)
			if m.search == nil {
				t.Fatalf("query %q: enter closed a search with no matches", tc.query)
			}
		} else if got := m.highlightedField(); got != tc.want[0] {
			t.Fatalf("query %q: preview field = %d, want %d", tc.query, got, tc.want[0])
		}
		special(m, tea.KeyEsc)
		if m.search != nil || m.top != originalTop || m.fieldIndex != originalIndex {
			t.Fatalf("query %q: escape did not restore right pane", tc.query)
		}
	}

	press(m, '/')
	paste(m, "needle")
	special(m, tea.KeyDown)
	lastHit := executableField + 29
	if m.highlightedField() != lastHit || m.fieldIndex != originalIndex || m.top <= originalTop {
		t.Fatal("down must reveal the later match without selecting it")
	}
	if cmd := control(m, 'c'); cmd != nil || m.search != nil || m.top != originalTop || m.fieldIndex != originalIndex {
		t.Fatal("Ctrl+C must cancel search and restore the original viewport")
	}

	press(m, '/')
	paste(m, "needle")
	special(m, tea.KeyDown)
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 15})
	start, _, _ := m.fieldBounds(m.layout())
	if start < m.top || start >= m.top+m.layout().rows {
		t.Fatal("resizing hid the later match")
	}
	special(m, tea.KeyUp)
	if m.highlightedField() != executableField+1 {
		t.Fatal("up must preview the first matching argument")
	}
	special(m, tea.KeyDown)
	special(m, tea.KeyEnter)
	if m.search != nil || m.fieldIndex != lastHit || m.draft != originalDraft ||
		!m.draft.dirty || !reflect.DeepEqual(m.draft.base, originalConfig) {
		t.Fatal("enter must select the later field without changing the dirty draft")
	}
}

func TestSearchEmptyFilePane(t *testing.T) {
	m := &model{width: 80, height: 24, lang: locale.Russian}
	press(m, '/')
	if help, _ := m.searchHelp(); help != "Нет YAML-файлов" {
		t.Fatalf("empty file search help = %q", help)
	}
	special(m, tea.KeyEnter)
	if m.search != nil || m.draft != nil {
		t.Fatal("enter must close the empty query without selecting a file")
	}
}
