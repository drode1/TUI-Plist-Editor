package locale

import "testing"

func TestFromEnvironment(t *testing.T) {
	for _, tt := range []struct {
		name                    string
		lcAll, lcMessages, lang string
		want                    Language
	}{
		{name: "unset", want: English},
		{name: "LC_ALL wins", lcAll: "ru_RU.UTF-8", lcMessages: "en_US", lang: "en", want: Russian},
		{name: "LC_MESSAGES wins", lcMessages: "ru_RU@modifier", lang: "en", want: Russian},
		{name: "LANG fallback", lang: "RU-ru", want: Russian},
		{name: "plain Russian", lang: "ru", want: Russian},
		{name: "posix C wins", lcAll: "C", lcMessages: "ru", lang: "ru", want: English},
		{name: "unknown wins", lcMessages: "fr_FR", lang: "ru", want: English},
		{name: "nonempty invalid wins", lcAll: " ", lang: "ru", want: English},
		{name: "unrelated prefix", lang: "rus", want: English},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if got := FromEnvironment(tt.lcAll, tt.lcMessages, tt.lang); got != tt.want {
				t.Errorf("FromEnvironment(%q, %q, %q) = %v, want %v", tt.lcAll, tt.lcMessages, tt.lang, got, tt.want)
			}
		})
	}
}

func TestLanguageText(t *testing.T) {
	var zero Language
	if got := zero.Text("hello", "привет"); got != "hello" {
		t.Errorf("zero.Text = %q, want hello", got)
	}
	if got := Russian.Text("hello", "привет"); got != "привет" {
		t.Errorf("Russian.Text = %q, want привет", got)
	}
}
