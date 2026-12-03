package sharedread

import (
	"os"
	"path/filepath"
	"sync"
	"testing"
)

// SetOpenTrace sees every open with its access: always read-only.
func TestOpenTrace(t *testing.T) {
	p := filepath.Join(t.TempDir(), ".credentials.json")
	if err := os.WriteFile(p, []byte(`{}`), 0o400); err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var seen []Opened
	restore := SetOpenTrace(func(o Opened) {
		mu.Lock()
		seen = append(seen, o)
		mu.Unlock()
	})
	if _, _, err := ReadFile(p, 10); err != nil {
		t.Fatal(err)
	}
	restore()
	_, _, _ = ReadFile(p, 10) // not traced after restore
	mu.Lock()
	defer mu.Unlock()
	if len(seen) != 1 || seen[0].Path != p || seen[0].Write {
		t.Fatalf("traced %+v", seen)
	}
}
