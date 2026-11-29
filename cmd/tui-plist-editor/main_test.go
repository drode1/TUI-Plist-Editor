package main

import (
	"bytes"
	"strings"
	"testing"
)

func TestRunLanguageFlags(t *testing.T) {
	t.Setenv("LC_ALL", "")
	t.Setenv("LC_MESSAGES", "ru_RU.UTF-8")
	t.Setenv("LANG", "en_US.UTF-8")

	for _, tt := range []struct {
		name       string
		args       []string
		wantCode   int
		wantOut    string
		stderrText string
	}{
		{name: "environment help", args: []string{"--help"}, stderrText: "Использование:"},
		{name: "explicit English help", args: []string{"--help", "--lang", "en"}, stderrText: "Usage:"},
		{name: "explicit Russian help", args: []string{"--lang=ru", "-h"}, stderrText: "Использование:"},
		{name: "invalid language", args: []string{"--lang=fr", "--version"}, wantCode: 2, stderrText: "укажите en или ru"},
		{name: "empty language", args: []string{"--help", "--lang="}, wantCode: 2, stderrText: "укажите en или ru"},
		{name: "version", args: []string{"--lang=ru", "--version"}, wantOut: "tui-plist-editor " + version + "\n"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var out, stderr bytes.Buffer
			if got := run(tt.args, &out, &stderr); got != tt.wantCode {
				t.Errorf("run(%q) = %d, want %d", tt.args, got, tt.wantCode)
			}
			if got := out.String(); got != tt.wantOut {
				t.Errorf("stdout = %q, want %q", got, tt.wantOut)
			}
			got := stderr.String()
			if (tt.stderrText == "" && got != "") || !strings.Contains(got, tt.stderrText) {
				t.Errorf("stderr = %q, want %q", got, tt.stderrText)
			}
		})
	}
}
