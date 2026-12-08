package homedir

import (
	"os"
	"path/filepath"
	"testing"
)

func TestInPrefersCurrentThenLegacy(t *testing.T) {
	home := t.TempDir()
	current := filepath.Join(home, Name)
	legacy := filepath.Join(home, LegacyName)

	if got := In(home); got != current {
		t.Fatalf("fresh home: got %q, want %q", got, current)
	}
	if err := os.Mkdir(legacy, 0o700); err != nil {
		t.Fatal(err)
	}
	if got := In(home); got != legacy {
		t.Fatalf("legacy only: got %q, want %q", got, legacy)
	}
	if err := os.Mkdir(current, 0o700); err != nil {
		t.Fatal(err)
	}
	if got := In(home); got != current {
		t.Fatalf("both present: got %q, want %q", got, current)
	}
}

func TestInIgnoresLegacyFile(t *testing.T) {
	home := t.TempDir()
	if err := os.WriteFile(filepath.Join(home, LegacyName), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got, want := In(home), filepath.Join(home, Name); got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}
