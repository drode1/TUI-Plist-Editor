package ui

import (
	"bytes"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"git.eremezov.ru/e.remezov/tui-plist-editor/internal/job"
	"git.eremezov.ru/e.remezov/tui-plist-editor/internal/locale"
)

func collectionFieldRow(t *testing.T, d *draft, name string) int {
	t.Helper()
	for row := range d.fieldCount() {
		if d.fieldAt(row).name == name {
			return row
		}
	}
	t.Fatalf("missing field %s", name)
	return -1
}

func TestEnvironmentEntryLiterals(t *testing.T) {
	for _, tt := range []struct{ text, name, value string }{
		{"LANG=en_US.UTF-8", "LANG", "en_US.UTF-8"},
		{"EMPTY=", "EMPTY", ""},
		{"PATH EXTRA=  first=second\n\tthird\r ", "PATH EXTRA", "  first=second\n\tthird\r "},
	} {
		name, value, err := parseEnvEntry(tt.text)
		if err != nil || name != tt.name || value != tt.value {
			t.Fatalf("parseEnvEntry(%q) = (%q, %q, %v)", tt.text, name, value, err)
		}
	}
	for _, text := range []string{"MISSING", "=value", "BAD\nNAME=value", "BAD=bad\x00value"} {
		if _, _, err := parseEnvEntry(text); err == nil {
			t.Errorf("accepted invalid variable %q", text)
		}
	}
}

func TestCalendarEntryLiterals(t *testing.T) {
	for _, tt := range []struct{ text, canonical string }{
		{"Month=12  Weekday=0 Day=31\tMinute=0 Hour=9", "Hour=9 Minute=0 Day=31 Weekday=0 Month=12"},
		{"Hour=9", "Hour=9"},
		{"Minute=0", "Minute=0"},
		{" * ", "*"},
	} {
		entry, err := parseCalendarEntry(tt.text)
		if result := formatCalendarEntry(entry); err != nil || result != tt.canonical {
			t.Fatalf("calendar %q => %q, %v, want %q", tt.text, result, err, tt.canonical)
		}
		roundTrip, err := parseCalendarEntry(tt.canonical)
		if err != nil || !reflect.DeepEqual(entry, roundTrip) {
			t.Fatalf("calendar %q did not survive round trip: %+v, %v", tt.canonical, roundTrip, err)
		}
	}
	for _, text := range []string{
		"", "  ", "* Hour=9", "{\"Hour\":9}", "Hour", "Hours=9", "Hour=", "Hour=9=10", "Hour=9.0", "Hour=9 Hour=9",
		"Hour=24", "Minute=-1", "Minute=60", "Day=0", "Day=32", "Weekday=8", "Month=0", "Month=13",
	} {
		if _, err := parseCalendarEntry(text); err == nil {
			t.Errorf("accepted invalid calendar entry %q", text)
		}
	}
}

func TestDraftCollectionRowsAndRoundTrip(t *testing.T) {
	watchBacking := []string{"/tmp/original watch", "/tmp/outside backing slice"}
	source := job.Config{Scope: job.UserAgent, Job: job.Job{
		Label: "com.example.collections", ProgramArguments: []string{"/usr/bin/true"},
		EnvironmentVariables:  map[string]string{"Z": "unchanged", "A": "before"},
		StartCalendarInterval: job.Schedule{{}},
		WatchPaths:            watchBacking[:1], QueueDirectories: []string{"/tmp/old queue"},
	}}
	d := newDraft(source, false, locale.English)
	initialCount := d.fieldCount()
	envHeader := collectionFieldRow(t, d, "EnvironmentVariables")
	calendarHeader := collectionFieldRow(t, d, "StartCalendarInterval")
	watchHeader := collectionFieldRow(t, d, "WatchPaths")
	queueHeader := collectionFieldRow(t, d, "QueueDirectories")
	for _, tt := range []struct {
		header        int
		name, example string
		literal       bool
	}{
		{envHeader, "+ Add variable", "LANG=en_US.UTF-8", true},
		{calendarHeader, "+ Add calendar rule", "Hour=9 Minute=0", false},
		{watchHeader, "+ Add watch path", "/path/to/watch", false},
		{queueHeader, "+ Add queue directory", "/path/to/queue", false},
	} {
		header := d.fieldAt(tt.header)
		add := d.fieldAt(d.addListRow(tt.header))
		if header.kind != listField || header.clearable() || add.kind != listAddField || !add.adding() || add.clearable() ||
			add.name != tt.name || add.placeholder != tt.example || add.literal() != tt.literal {
			t.Fatalf("bad descriptors for %s: header %+v, add %+v", tt.name, header, add)
		}
		for _, f := range []field{header, add} {
			if text, dim := f.display(d); text != "" || dim {
				t.Fatalf("unexpected display value for %s: %q, %t", f.name, text, dim)
			}
		}
	}
	if text, _ := d.fieldAt(envHeader + 1).display(d); text != "A=before" {
		t.Fatalf("first env row = %q, want sorted A=before", text)
	}
	if text, _ := d.fieldAt(calendarHeader + 1).display(d); text != "*" {
		t.Fatalf("existing empty calendar entry = %q, want *", text)
	}

	for _, tt := range []struct {
		row  int
		text string
	}{
		{envHeader + 1, "Z=collision while renaming"}, {d.addListRow(envHeader), "Z=collision while adding"},
		{calendarHeader + 1, "Hour=24"}, {d.addListRow(calendarHeader), ""},
		{watchHeader + 1, `["/tmp/watch"]`}, {d.addListRow(watchHeader), "relative"},
		{queueHeader + 1, "/tmp/queue\n/tmp/another"}, {d.addListRow(queueHeader), "/tmp/../queue"},
	} {
		if err := d.saveField(tt.row, tt.text); err == nil || d.changed() || d.fieldCount() != initialCount {
			t.Fatalf("invalid %q changed the draft: err=%v, changed=%t, fields=%d", tt.text, err, d.changed(), d.fieldCount())
		}
	}

	save := func(row int, text string) {
		t.Helper()
		if err := d.saveField(row, text); err != nil {
			t.Fatalf("save %q: %v", text, err)
		}
	}
	const value = "  first=second\n\tthird\r "
	save(envHeader+1, "NEW="+value)
	f := d.fieldAt(envHeader + 1)
	e := newEditor(f, d)
	if literal, err := strconv.Unquote(e.text); err != nil || literal != "NEW="+value || !e.quoted || e.multiline {
		t.Fatalf("special env editor = %q, quoted=%t, multiline=%t, err=%v", e.text, e.quoted, e.multiline, err)
	}
	save(d.addListRow(envHeader), "EMPTY=")
	calendarHeader = collectionFieldRow(t, d, "StartCalendarInterval")
	save(calendarHeader+1, "Hour=9 Minute=0")
	save(d.addListRow(calendarHeader), "*")
	watchHeader = collectionFieldRow(t, d, "WatchPaths")
	const watch = "/tmp/watch path = 1 "
	save(d.addListRow(watchHeader), watch)
	if !d.clearField(watchHeader + 1) {
		t.Fatal("watch entry should be clearable")
	}
	queueHeader = collectionFieldRow(t, d, "QueueDirectories")
	const queue = "/tmp/queue path = 2 "
	save(queueHeader+1, queue)
	save(collectionFieldRow(t, d, "StartInterval"), "300")
	outRow := collectionFieldRow(t, d, "StandardOutPath")
	save(outRow, "/tmp/job.log")
	if !d.clearField(outRow) || d.base.Job.StandardOutPath != "" {
		t.Fatal("optional static rows must still support deletion after list changes")
	}

	cfg, err := d.config()
	if err != nil {
		t.Fatal(err)
	}
	j := cfg.Job
	if !reflect.DeepEqual(j.EnvironmentVariables, map[string]string{"NEW": value, "Z": "unchanged", "EMPTY": ""}) ||
		len(j.StartCalendarInterval) != 2 || formatCalendarEntry(j.StartCalendarInterval[0]) != "Hour=9 Minute=0" ||
		formatCalendarEntry(j.StartCalendarInterval[1]) != "*" || j.StartInterval == nil || *j.StartInterval != 300 ||
		!reflect.DeepEqual(j.WatchPaths, []string{watch}) || !reflect.DeepEqual(j.QueueDirectories, []string{queue}) {
		t.Fatalf("incorrect collection values: %+v", j)
	}
	if !reflect.DeepEqual(source.Job.EnvironmentVariables, map[string]string{"A": "before", "Z": "unchanged"}) ||
		!reflect.DeepEqual(source.Job.StartCalendarInterval, job.Schedule{{}}) || watchBacking[0] != "/tmp/original watch" ||
		watchBacking[1] != "/tmp/outside backing slice" || source.Job.QueueDirectories[0] != "/tmp/old queue" ||
		!reflect.DeepEqual(source, d.origin) {
		t.Fatalf("original values changed: %+v, watch backing %q", source.Job, watchBacking)
	}

	store := job.NewStore(t.TempDir(), "")
	if err := store.Save(cfg, true); err != nil {
		t.Fatal(err)
	}
	loaded, err := store.List()
	if err != nil || len(loaded) != 1 || !reflect.DeepEqual(loaded[0].Job, j) {
		t.Fatalf("YAML round trip: %+v, %v", loaded, err)
	}
	plist, err := job.Plist(cfg, 501)
	if err != nil {
		t.Fatal(err)
	}
	loadedPlist, err := job.Plist(loaded[0], 501)
	if err != nil || !bytes.Equal(plist, loadedPlist) {
		t.Fatalf("plist differs after round trip: %v\n%s\n%s", err, plist, loadedPlist)
	}
	for _, part := range []string{"<key>Minute</key>", "<integer>0</integer>", "<key>EMPTY</key>", "<string></string>", watch, queue} {
		if !strings.Contains(string(plist), part) {
			t.Errorf("plist missing %q:\n%s", part, plist)
		}
	}
}

func TestDraftClearingLastCollectionEntryRestoresEmpty(t *testing.T) {
	d := newDraft(job.Config{Scope: job.Daemon, Job: job.Job{WatchPaths: []string{}}}, false, locale.English)
	count := d.fieldCount()
	for _, tt := range []struct{ field, entry string }{
		{"EnvironmentVariables", "EMPTY="}, {"StartCalendarInterval", "Minute=0"},
		{"WatchPaths", "/tmp/watch"}, {"QueueDirectories", "/tmp/queue"},
	} {
		header := collectionFieldRow(t, d, tt.field)
		row := d.addListRow(header)
		if err := d.saveField(row, tt.entry); err != nil || !d.changed() || d.fieldCount() != count+1 {
			t.Fatalf("add %s: err=%v, changed=%t, count=%d", tt.field, err, d.changed(), d.fieldCount())
		}
		if d.fieldAt(row).kind != listEntryField || d.addListRow(header) != row+1 || !d.clearField(row) ||
			d.changed() || d.fieldCount() != count || d.addListRow(header) != row {
			t.Fatalf("clear %s did not restore the original rows and config", tt.field)
		}
	}
	if d.fieldAt(count-1).name != "GroupName" {
		t.Fatal("daemon-only fields should follow all dynamic rows")
	}
}

func TestDraftAddArgumentsBeforeExecutable(t *testing.T) {
	d := newDraft(job.Config{Scope: job.UserAgent, Job: job.Job{Label: "com.example.argv"}}, true, locale.English)
	row := executableField + 1
	if !d.fieldAt(row).adding() || !d.fieldAt(row).literal() || d.fieldAt(row).arg != 1 {
		t.Fatal("the first Add argument row must be available for argv[1]")
	}
	if err := d.saveField(row, ""); err != nil || !d.clearField(row) || d.changed() {
		t.Fatalf("adding and deleting an empty argument should restore missing argv: %v, %+v", err, d.base.Job.ProgramArguments)
	}
	for i, arg := range []string{"with spaces", ""} {
		if err := d.saveField(row+i, arg); err != nil {
			t.Fatal(err)
		}
	}
	if d.argument(0) != "" || d.fieldAt(row+2).arg != 3 || !d.fieldAt(row+2).adding() {
		t.Fatal("the executable slot and next Add row must be reserved")
	}
	if _, err := d.config(); err == nil {
		t.Fatal("a draft without an executable must not save")
	}
	if err := d.saveField(executableField, "relative"); err == nil || d.argument(0) != "" || d.clearField(executableField) {
		t.Fatalf("accepted an invalid executable or cleared its required slot: %v", err)
	}
	if err := d.saveField(executableField, "/usr/bin/true"); err != nil {
		t.Fatal(err)
	}
	cfg, err := d.config()
	if err != nil || !reflect.DeepEqual(cfg.Job.ProgramArguments, []string{"/usr/bin/true", "with spaces", ""}) {
		t.Fatalf("argv = %q, err=%v", cfg.Job.ProgramArguments, err)
	}
}
