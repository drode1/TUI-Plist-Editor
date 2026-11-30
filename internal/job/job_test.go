package job

import (
	"encoding/xml"
	"reflect"
	"strings"
	"testing"
)

const exampleJob = `scope: daemon
enabled: true
job:
  Label: com.example.my--task
  ProgramArguments: [/usr/bin/true, "space & <tag>", "", "строка\nстрока"]
  WorkingDirectory: /private/var
  EnvironmentVariables: {Z: "<&>", A: ""}
  StartCalendarInterval: [{Hour: 0, Minute: 0}, {Weekday: 7, Month: 12, Day: 30}]
  StartInterval: 300
  RunAtLoad: true
  KeepAlive: {SuccessfulExit: false, Crashed: true, PathState: {/private/var/run: true}, OtherJobEnabled: {com.example.other: false}}
  WatchPaths: [/private/var/state]
  QueueDirectories: [/private/var/queue]
  StandardOutPath: /private/var/log/example.out
  StandardErrorPath: /private/var/log/example.err
  UserName: _www
  GroupName: wheel
`

func decode(t *testing.T, text string) Config {
	t.Helper()
	var cfg Config
	if err := decodeYAML(strings.NewReader(text), &cfg); err != nil {
		t.Fatal(err)
	}
	return cfg
}

func TestPlistTypesAndEscaping(t *testing.T) {
	cfg := decode(t, exampleJob)
	data, err := Plist(cfg, 501, "")
	if err != nil {
		t.Fatal(err)
	}
	node := readPlist(t, data)
	expected := map[string]any{
		"Label":                "com.example.my--task",
		"ProgramArguments":     []any{"/usr/bin/true", "space & <tag>", "", "строка\nстрока"},
		"WorkingDirectory":     "/private/var",
		"EnvironmentVariables": map[string]any{"A": "", "Z": "<&>"},
		"StartCalendarInterval": []any{
			map[string]any{"Hour": integer("0"), "Minute": integer("0")},
			map[string]any{"Weekday": integer("7"), "Month": integer("12"), "Day": integer("30")},
		},
		"StartInterval":     integer("300"),
		"RunAtLoad":         true,
		"KeepAlive":         map[string]any{"SuccessfulExit": false, "Crashed": true, "PathState": map[string]any{"/private/var/run": true}, "OtherJobEnabled": map[string]any{"com.example.other": false}},
		"WatchPaths":        []any{"/private/var/state"},
		"QueueDirectories":  []any{"/private/var/queue"},
		"StandardOutPath":   "/private/var/log/example.out",
		"StandardErrorPath": "/private/var/log/example.err",
		"UserName":          "_www",
		"GroupName":         "wheel",
	}
	if got := node.value(t); !reflect.DeepEqual(got, expected) {
		t.Fatalf("decoded plist = %#v\nwant %#v", got, expected)
	}
	if !OwnsPlist(data, cfg, 501) || OwnsPlist(data, cfg, 502) {
		t.Fatal("wrong owner accepted or valid owner refused")
	}
	cfg.Job.Label = "com.example.other"
	if OwnsPlist(data, cfg, 501) {
		t.Fatal("marker for a different Label was accepted")
	}
}

func TestPlistSingleCalendarKeepsZeroAndFalse(t *testing.T) {
	cfg := decode(t, `scope: user-agent
job:
  Label: com.example.nightly
  ProgramArguments: [/usr/bin/true]
  StartCalendarInterval: {Hour: 0, Minute: 0}
  KeepAlive: false
`)
	data, err := Plist(cfg, 501, "")
	if err != nil {
		t.Fatal(err)
	}
	values := readPlist(t, data).value(t).(map[string]any)
	if want := (map[string]any{"Hour": integer("0"), "Minute": integer("0")}); !reflect.DeepEqual(values["StartCalendarInterval"], want) {
		t.Fatalf("single calendar = %#v, want %#v", values["StartCalendarInterval"], want)
	}
	if values["KeepAlive"] != false {
		t.Fatalf("explicit false KeepAlive got %#v", values["KeepAlive"])
	}
	if _, exists := values["UserName"]; exists {
		t.Fatal("UserName emitted for agent")
	}
}

func TestInvalidJobs(t *testing.T) {
	for _, tc := range []struct{ old, replacement, inError string }{
		{"scope: daemon", "scope: global-agent", "UserName"},
		{"com.example.my--task", "com.example.abc/def", "Label"},
		{"/usr/bin/true", "true", "ProgramArguments[0]"},
		{"/usr/bin/true", "/usr/bin/../bin/true", "ProgramArguments[0]"},
		{"StartInterval: 300", "StartInterval: 0", "StartInterval"},
		{"Hour: 0", "Hour: 24", "Hour"},
		{"Hour: 0", "Hours: 0", "Hours"},
		{"Minute: 0", "Minute: 1.5", "Minute"},
		{"Crashed: true", "Crashed: 1", "Crashed"},
		{"Crashed: true", "NetworkState: true", "NetworkState"},
		{"A: \"\"", "A=B: \"\"", "EnvironmentVariables"},
		{"/private/var/queue", "~/queue", "QueueDirectories"},
		{"RunAtLoad: true", "RunAtLoop: true", "RunAtLoop"},
	} {
		t.Run(tc.replacement, func(t *testing.T) {
			input := strings.Replace(exampleJob, tc.old, tc.replacement, 1)
			var cfg Config
			err := decodeYAML(strings.NewReader(input), &cfg)
			if err == nil {
				_, err = Plist(cfg, 501, "")
			}
			if err == nil || !strings.Contains(err.Error(), tc.inError) {
				t.Fatalf("error = %v, want %q", err, tc.inError)
			}
		})
	}
}

func TestDisplayNameIsAVisibleFilename(t *testing.T) {
	cfg := decode(t, exampleJob)
	for _, name := range []string{"", "Ежедневная проверка", "Backup & Sync"} {
		cfg.Job.DisplayName = name
		if err := cfg.Validate(); err != nil {
			t.Errorf("name %q rejected: %v", name, err)
		}
	}
	for _, name := range []string{"../outside", ".hidden", "dir/name", "name:part", " leading", "trailing ", "two\nlines", strings.Repeat("я", 128)} {
		cfg.Job.DisplayName = name
		if err := cfg.Validate(); err == nil || !strings.Contains(err.Error(), "DisplayName") {
			t.Errorf("name %q: expected a DisplayName error, got %v", name, err)
		}
	}
}

type integer string

type xmlValue struct {
	XMLName  xml.Name
	Text     string     `xml:",chardata"`
	Children []xmlValue `xml:",any"`
}

func readPlist(t *testing.T, data []byte) xmlValue {
	t.Helper()
	var plist struct {
		XMLName xml.Name `xml:"plist"`
		Dict    xmlValue `xml:"dict"`
	}
	if err := xml.Unmarshal(data, &plist); err != nil {
		t.Fatal(err)
	}
	return plist.Dict
}

func (node xmlValue) value(t *testing.T) any {
	t.Helper()
	switch node.XMLName.Local {
	case "dict":
		values := make(map[string]any)
		for i := 0; i+1 < len(node.Children); i += 2 {
			key := node.Children[i]
			if key.XMLName.Local != "key" {
				t.Fatalf("expected a key, got %#v", key)
			}
			if _, exists := values[key.Text]; exists {
				t.Fatalf("duplicate key %s", key.Text)
			}
			values[key.Text] = node.Children[i+1].value(t)
		}
		if len(node.Children)%2 != 0 {
			t.Fatal("unpaired key")
		}
		return values
	case "array":
		values := make([]any, len(node.Children))
		for i, child := range node.Children {
			values[i] = child.value(t)
		}
		return values
	case "integer":
		return integer(node.Text)
	case "string":
		return node.Text
	case "true":
		return true
	case "false":
		return false
	default:
		t.Fatalf("unexpected plist type %s", node.XMLName.Local)
		return nil
	}
}
