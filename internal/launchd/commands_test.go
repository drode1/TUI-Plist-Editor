package launchd

import (
	"context"
	"errors"
	"slices"
	"testing"

	"git.eremezov.ru/e.remezov/tui-plist-editor/internal/job"
	"git.eremezov.ru/e.remezov/tui-plist-editor/internal/locale"
)

func TestProcessUIDs(t *testing.T) {
	uids, err := processUIDs([]byte(" 501 503\n 0 501\n 502 0\n503 502\n"))
	if want := []uint32{0, 501, 502, 503}; err != nil || !slices.Equal(uids, want) {
		t.Fatalf("processUIDs = %v, %v, want %v", uids, err, want)
	}
	for _, bad := range []string{"RUID UID\n", "1\n", "1 2 3\n", "1 -1\n", "4294967296 1\n", "4294967295 1\n"} {
		if _, err := processUIDs([]byte(bad)); err == nil {
			t.Errorf("accepted invalid ps output %q", bad)
		}
	}
}

func TestPrintedSourcePath(t *testing.T) {
	const (
		service = "gui/501/net.example.service"
		path    = "/Library/LaunchAgents/net.example.service.plist"
		header  = service + " = {\n"
		entry   = "\tpath = " + path + "\n"
	)
	for _, tc := range []struct {
		name string
		out  string
		want bool
	}{
		{"normal", header + "\tactive count = 0\n" + entry + "\ttype = LaunchAgent\n}\n", true},
		{"no active count", header + entry + "}\n", true},
		{"unknown format", "\t" + header + entry + "}\n", false},
		{"another service", "gui/502/net.example.service = {\n" + entry + "}\n", false},
		{"another path", header + "\tpath = /other.plist\n}\n", false},
		{"path lookalike", header + "\tpath = " + path + ".backup\n}\n", false},
		{"not the property", header + "\tstdout path = " + path + "\n}\n", false},
		{"nested path", header + "\targuments = {\n\t" + entry + "\t}\n}\n", false},
		{"forged path after arguments", header + "\targuments = {\n" + entry + "\t}\n}\n", false},
		{"two paths", header + entry + "\tpath = /other.plist\n}\n", false},
		{"invalid active count", header + "\tactive count = unexpected\n" + entry + "}\n", false},
		{"truncated", header + entry, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := printedFrom([]byte(tc.out), service, path); got != tc.want {
				t.Errorf("printedFrom = %t, want %t", got, tc.want)
			}
		})
	}
}

func TestLaunchdErrorsLocalizedWithoutSystemOperations(t *testing.T) {
	cause := errors.New("external diagnostic")
	probeCause := errors.New("probe diagnostic")
	m := New("/home/user", 501)
	cfg := job.Config{Scope: job.UserAgent, Job: job.Job{Label: "example.job"}}
	m.run = func(_ context.Context, _ bool, _ string, args ...string) ([]byte, error) {
		if args[0] == "bootstrap" {
			return nil, cause
		}
		return nil, probeCause
	}
	err := m.bootstrap(context.Background(), cfg.Scope, "gui/501", "/tmp/example.plist")
	if !errors.Is(err, cause) || !errors.Is(err, probeCause) {
		t.Fatal("bootstrap lost a cause")
	}
	for _, tc := range []struct {
		lang locale.Language
		want string
	}{
		{locale.English, "loading plist \"/tmp/example.plist\" into domain \"gui/501\": external diagnostic\nchecking domain \"gui/501\": probe diagnostic"},
		{locale.Russian, "загрузка plist \"/tmp/example.plist\" в домен \"gui/501\": external diagnostic\nпроверка домена \"gui/501\": probe diagnostic"},
	} {
		if got := locale.ErrorText(tc.lang, err); got != tc.want {
			t.Errorf("bootstrap error = %q, want %q", got, tc.want)
		}
	}

	m.run = func(context.Context, bool, string, ...string) ([]byte, error) {
		return []byte("unverified output"), nil
	}
	_, err = m.loaded(context.Background(), cfg, "gui/501", "/tmp/example.plist", true)
	for _, tc := range []struct {
		lang locale.Language
		want string
	}{
		{locale.English, "ownership of loaded job \"gui/501/example.job\" is not confirmed by file \"/tmp/example.plist\""},
		{locale.Russian, "принадлежность загруженного задания \"gui/501/example.job\" не подтверждена файлом \"/tmp/example.plist\""},
	} {
		if got := locale.ErrorText(tc.lang, err); got != tc.want {
			t.Errorf("ownership error = %q, want %q", got, tc.want)
		}
	}
}
