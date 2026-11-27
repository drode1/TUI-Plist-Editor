package launchd

import (
	"slices"
	"testing"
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
