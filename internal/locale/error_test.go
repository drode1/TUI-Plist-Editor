package locale

import (
	"errors"
	"strings"
	"testing"
)

func TestErrorTextPreservesCausesAndTranslatesNestedMessages(t *testing.T) {
	cause := errors.New("OS diagnostic")
	err := Errorf("operation failed: %s", "ошибка операции: %s", Errorf("lock failed: %s", "ошибка блокировки: %s", cause))
	if !errors.Is(err, cause) {
		t.Fatal("original cause was lost")
	}
	for _, tt := range []struct {
		lang Language
		want string
	}{
		{English, "operation failed: lock failed: OS diagnostic"},
		{Russian, "ошибка операции: ошибка блокировки: OS diagnostic"},
	} {
		if got := ErrorText(tt.lang, err); got != tt.want {
			t.Fatalf("error text = %q, want %q", got, tt.want)
		}
		joined := ErrorText(tt.lang, errors.Join(err, cause))
		if !strings.Contains(joined, tt.want) || !strings.HasSuffix(joined, "\nOS diagnostic") {
			t.Fatalf("joined error text = %q", joined)
		}
	}
}
