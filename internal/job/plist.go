package job

import (
	"bytes"
	"encoding/xml"
	"maps"
	"slices"
	"strconv"
	"strings"
)

const plistHeader = xml.Header + `<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">` + "\n"

var markerLabel = strings.NewReplacer("-", "_") // Labels never contain underscores or XML metacharacters.

func marker(cfg Config, uid int) string {
	return "<!-- tui-plist-editor:" + strconv.Itoa(uid) + ":" + string(cfg.Scope) + ":" + markerLabel.Replace(cfg.Job.Label) + " -->\n"
}

func OwnsPlist(data []byte, cfg Config, uid int) bool {
	rest, ok := bytes.CutPrefix(data, []byte(plistHeader))
	return ok && bytes.HasPrefix(rest, []byte(marker(cfg, uid)))
}

// Plist renders the job. launcher is the absolute path to the named entry
// point, or empty for jobs that launch the configured program directly.
func Plist(cfg Config, uid int, launcher string) ([]byte, error) {
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	if launcher != "" {
		if err := ValidatePath(launcher); err != nil {
			return nil, err
		}
	}
	j := &cfg.Job
	var p plistWriter
	p.WriteString(plistHeader)
	p.WriteString(marker(cfg, uid))
	p.WriteString("<plist version=\"1.0\">\n")
	p.open("dict")
	p.stringField("Label", j.Label)
	p.text("key", "ProgramArguments")
	p.open("array")
	if launcher != "" {
		p.text("string", launcher)
	}
	for _, arg := range j.ProgramArguments {
		p.text("string", arg)
	}
	p.close("array")
	p.stringField("WorkingDirectory", j.WorkingDirectory)
	if len(j.EnvironmentVariables) != 0 {
		p.text("key", "EnvironmentVariables")
		p.open("dict")
		for _, name := range slices.Sorted(maps.Keys(j.EnvironmentVariables)) {
			p.text("key", name)
			p.text("string", j.EnvironmentVariables[name])
		}
		p.close("dict")
	}
	if len(j.StartCalendarInterval) != 0 {
		p.text("key", "StartCalendarInterval")
		if len(j.StartCalendarInterval) > 1 {
			p.open("array")
		}
		for _, c := range j.StartCalendarInterval {
			p.open("dict")
			p.integer("Minute", c.Minute)
			p.integer("Hour", c.Hour)
			p.integer("Day", c.Day)
			p.integer("Weekday", c.Weekday)
			p.integer("Month", c.Month)
			p.close("dict")
		}
		if len(j.StartCalendarInterval) > 1 {
			p.close("array")
		}
	}
	p.integer("StartInterval", j.StartInterval)
	if j.RunAtLoad {
		p.flag("RunAtLoad", true)
	}
	if k := j.KeepAlive; k != nil {
		if k.Conditions == nil {
			p.flag("KeepAlive", k.Always)
		} else {
			p.text("key", "KeepAlive")
			p.open("dict")
			if v := k.Conditions.SuccessfulExit; v != nil {
				p.flag("SuccessfulExit", *v)
			}
			if v := k.Conditions.Crashed; v != nil {
				p.flag("Crashed", *v)
			}
			p.boolMap("PathState", k.Conditions.PathState)
			p.boolMap("OtherJobEnabled", k.Conditions.OtherJobEnabled)
			p.close("dict")
		}
	}
	p.list("WatchPaths", j.WatchPaths)
	p.list("QueueDirectories", j.QueueDirectories)
	p.stringField("StandardOutPath", j.StandardOutPath)
	p.stringField("StandardErrorPath", j.StandardErrorPath)
	p.stringField("UserName", j.UserName)
	p.stringField("GroupName", j.GroupName)
	p.close("dict")
	p.WriteString("</plist>\n")
	return p.Bytes(), nil
}

type plistWriter struct {
	bytes.Buffer
	depth int
}

func (p *plistWriter) indent() {
	for range p.depth {
		p.WriteByte('\t')
	}
}

func (p *plistWriter) open(tag string) {
	p.indent()
	p.WriteByte('<')
	p.WriteString(tag)
	p.WriteString(">\n")
	p.depth++
}

func (p *plistWriter) close(tag string) {
	p.depth--
	p.indent()
	p.WriteString("</")
	p.WriteString(tag)
	p.WriteString(">\n")
}

func (p *plistWriter) text(tag, value string) {
	p.indent()
	p.WriteByte('<')
	p.WriteString(tag)
	p.WriteByte('>')
	// bytes.Buffer never returns write errors.
	_ = xml.EscapeText(&p.Buffer, []byte(value))
	p.WriteString("</")
	p.WriteString(tag)
	p.WriteString(">\n")
}

func (p *plistWriter) stringField(key, value string) {
	if value != "" {
		p.text("key", key)
		p.text("string", value)
	}
}

func (p *plistWriter) integer(key string, value *int) {
	if value != nil {
		p.text("key", key)
		p.text("integer", strconv.Itoa(*value))
	}
}

func (p *plistWriter) flag(key string, value bool) {
	p.text("key", key)
	p.indent()
	if value {
		p.WriteString("<true/>\n")
	} else {
		p.WriteString("<false/>\n")
	}
}

func (p *plistWriter) boolMap(key string, values map[string]bool) {
	if len(values) == 0 {
		return
	}
	p.text("key", key)
	p.open("dict")
	for _, key := range slices.Sorted(maps.Keys(values)) {
		p.flag(key, values[key])
	}
	p.close("dict")
}

func (p *plistWriter) list(key string, values []string) {
	if len(values) == 0 {
		return
	}
	p.text("key", key)
	p.open("array")
	for _, val := range values {
		p.text("string", val)
	}
	p.close("array")
}
