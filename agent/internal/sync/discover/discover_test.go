package discover

import (
	"reflect"
	"testing"
)

func eq[T any](t *testing.T, got, want T) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %#v, want %#v", got, want)
	}
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// Design D7: the last good address, then the installer's (in its order),
// then the mDNS names, then the ones the server announced; each once.
func TestCandidatesInstalledBeforeNames(t *testing.T) {
	got := Candidates("http://192.0.2.10:8700/", []string{"http://ai-usage.local", "http://192.0.2.20:8700", "http://192.0.2.30:8700"},
		[]string{"http://192.0.2.30:8700", "bad url", "http://192.0.2.10:8700", "http://192.0.2.40:8700"})
	eq(t, got, []string{"http://192.0.2.10:8700", "http://192.0.2.30:8700", "http://192.0.2.40:8700",
		"http://ai-usage.local", "http://ai-usage.local:8700", "http://192.0.2.20:8700"})
}

func TestCandidatesEmptyLastGood(t *testing.T) {
	got := Candidates("", nil, []string{"http://192.0.2.30:8700"})
	eq(t, got, []string{"http://192.0.2.30:8700", "http://ai-usage.local", "http://ai-usage.local:8700"})
	eq(t, MDNSURLs, []string{"http://ai-usage.local", "http://ai-usage.local:8700"})
	// an installer that wrote the name first keeps it first
	got = Candidates("", []string{"http://192.0.2.20:8700"}, []string{"http://ai-usage.local:8700", "http://192.0.2.30:8700"})
	eq(t, got, []string{"http://ai-usage.local:8700", "http://192.0.2.30:8700", "http://ai-usage.local", "http://192.0.2.20:8700"})
}
