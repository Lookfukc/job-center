package jobs

import "testing"

func TestEscapeLike(t *testing.T) {
	for in, want := range map[string]string{
		"novel.stat":  "novel.stat",
		"50%_off":     `50\%\_off`,
		`C:\tmp_100%`: `C:\\tmp\_100\%`,
		"":            "",
	} {
		if got := escapeLike(in); got != want {
			t.Errorf("escapeLike(%q) = %q, want %q", in, got, want)
		}
	}
}
