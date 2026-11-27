package job

import (
	"fmt"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"
)

type Calendar struct {
	Minute  *int `yaml:"Minute,omitempty" json:"Minute,omitempty"`
	Hour    *int `yaml:"Hour,omitempty" json:"Hour,omitempty"`
	Day     *int `yaml:"Day,omitempty" json:"Day,omitempty"`
	Weekday *int `yaml:"Weekday,omitempty" json:"Weekday,omitempty"`
	Month   *int `yaml:"Month,omitempty" json:"Month,omitempty"`
}

type Schedule []Calendar

func (s Schedule) Validate() error {
	for i, c := range s {
		for _, f := range [...]struct {
			name     string
			value    *int
			min, max int
		}{
			{"Minute", c.Minute, 0, 59},
			{"Hour", c.Hour, 0, 23},
			{"Day", c.Day, 1, 31},
			{"Weekday", c.Weekday, 0, 7},
			{"Month", c.Month, 1, 12},
		} {
			if f.value != nil && (*f.value < f.min || *f.value > f.max) {
				return fmt.Errorf("StartCalendarInterval[%d].%s: допустимо %d-%d", i+1, f.name, f.min, f.max)
			}
		}
	}
	return nil
}

func (s Schedule) MarshalYAML() (any, error) {
	if len(s) == 1 {
		return s[0], nil
	}
	return []Calendar(s), nil
}

func (s *Schedule) UnmarshalYAML(node *yaml.Node) error {
	if node.Kind == yaml.MappingNode {
		var c Calendar
		if err := decodeCalendar(node, &c); err != nil {
			return err
		}
		*s = Schedule{c}
		return nil
	}
	if node.Kind != yaml.SequenceNode {
		return fmt.Errorf("StartCalendarInterval: нужен словарь или массив словарей")
	}
	entries := make(Schedule, len(node.Content))
	for i, entry := range node.Content {
		if err := decodeCalendar(entry, &entries[i]); err != nil {
			return fmt.Errorf("StartCalendarInterval[%d]: %w", i+1, err)
		}
	}
	*s = entries
	return nil
}

func decodeCalendar(node *yaml.Node, dst *Calendar) error {
	if err := validateMapping(node, "Minute", "Hour", "Day", "Weekday", "Month"); err != nil {
		return fmt.Errorf("StartCalendarInterval: %w", err)
	}
	for i := 1; i < len(node.Content); i += 2 {
		if node.Content[i].Kind != yaml.ScalarNode || node.Content[i].ShortTag() != "!!int" {
			return fmt.Errorf("%s: требуется целое число", node.Content[i-1].Value)
		}
	}
	return node.Decode(dst)
}

type KeepAlive struct {
	Always     bool
	Conditions *KeepAliveConditions
}

type KeepAliveConditions struct {
	SuccessfulExit  *bool           `yaml:"SuccessfulExit,omitempty" json:"SuccessfulExit,omitempty"`
	Crashed         *bool           `yaml:"Crashed,omitempty" json:"Crashed,omitempty"`
	PathState       map[string]bool `yaml:"PathState,omitempty" json:"PathState,omitempty"`
	OtherJobEnabled map[string]bool `yaml:"OtherJobEnabled,omitempty" json:"OtherJobEnabled,omitempty"`
}

func (k KeepAlive) Validate() error {
	if k.Conditions == nil {
		return nil
	}
	if k.Always {
		return fmt.Errorf("KeepAlive: укажите булево значение или условия, не оба")
	}
	for path := range k.Conditions.PathState {
		if err := ValidatePath(path); err != nil {
			return fmt.Errorf("KeepAlive.PathState[%q]: %w", path, err)
		}
	}
	for label := range k.Conditions.OtherJobEnabled {
		if strings.TrimSpace(label) == "" || !xmlString(label) {
			return fmt.Errorf("KeepAlive.OtherJobEnabled: недопустимый Label %q", label)
		}
	}
	return nil
}

func (k KeepAlive) MarshalYAML() (any, error) {
	if k.Conditions != nil {
		return k.Conditions, nil
	}
	return k.Always, nil
}

func (k *KeepAlive) UnmarshalYAML(node *yaml.Node) error {
	if node.Kind == yaml.ScalarNode && node.ShortTag() == "!!bool" {
		*k = KeepAlive{}
		return node.Decode(&k.Always)
	}
	if err := validateMapping(node, "SuccessfulExit", "Crashed", "PathState", "OtherJobEnabled"); err != nil {
		return fmt.Errorf("KeepAlive: %w", err)
	}
	for i := 0; i < len(node.Content); i += 2 {
		key, value := node.Content[i].Value, node.Content[i+1]
		switch key {
		case "SuccessfulExit", "Crashed":
			if value.Kind != yaml.ScalarNode || value.ShortTag() != "!!bool" {
				return fmt.Errorf("KeepAlive.%s: требуется булево значение", key)
			}
		default:
			if value.Kind != yaml.MappingNode {
				return fmt.Errorf("KeepAlive.%s: требуется словарь булевых значений", key)
			}
			for j := 0; j < len(value.Content); j += 2 {
				entry, flag := value.Content[j], value.Content[j+1]
				if entry.Kind != yaml.ScalarNode || entry.ShortTag() != "!!str" || flag.Kind != yaml.ScalarNode || flag.ShortTag() != "!!bool" {
					return fmt.Errorf("KeepAlive.%s: ожидается строковый ключ и булево значение", key)
				}
			}
		}
	}
	var conditions KeepAliveConditions
	if err := node.Decode(&conditions); err != nil {
		return err
	}
	*k = KeepAlive{Conditions: &conditions}
	return nil
}

func validateMapping(node *yaml.Node, keys ...string) error {
	if node.Kind != yaml.MappingNode {
		return fmt.Errorf("требуется словарь")
	}
	for i := 0; i < len(node.Content); i += 2 {
		key := node.Content[i]
		if key.Kind != yaml.ScalarNode || key.ShortTag() != "!!str" || !slices.Contains(keys, key.Value) {
			return fmt.Errorf("неизвестное поле %q", key.Value)
		}
	}
	return nil
}
