package creds

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Deep-In-Sight/ai-usage-client/agent/internal/clock"
)

// The refresh token is seen only as "there is one": the parsed form has no
// field that could hold its value, and Login says only CanRefresh.
func TestCanRefreshPresenceOnly(t *testing.T) {
	const refresh = "fake-refresh-token-0123456789"
	for _, c := range []struct {
		body string
		want bool
	}{
		{`"refreshToken":"` + refresh + `",`, true},
		{`"refreshToken":"",`, false},
		{`"refreshToken":null,`, false},
		{`"refreshToken":42,`, false},
		{``, false},
	} {
		l, _, err := parseCreds([]byte(`{"claudeAiOauth":{` + c.body + `"accessToken":"` + fakeToken + `","expiresAt":1}}`))
		must(t, err)
		if l.CanRefresh != c.want {
			t.Fatalf("%s: CanRefresh %v, want %v", c.body, l.CanRefresh, c.want)
		}
	}

	// the parsed struct pins its fields: none is a string named for the
	// refresh token
	var r rawCreds
	oauth := reflect.TypeOf(r.ClaudeAiOauth).Elem()
	var fields []string
	for i := 0; i < oauth.NumField(); i++ {
		f := oauth.Field(i)
		fields = append(fields, f.Name+" "+f.Type.Kind().String()+" "+f.Tag.Get("json"))
	}
	want := []string{
		"AccessToken string accessToken",
		"ExpiresAt slice expiresAt",
		"SubscriptionType string subscriptionType",
		"RateLimitTier string rateLimitTier",
		"RefreshToken bool refreshToken",
	}
	if strings.Join(fields, "; ") != strings.Join(want, "; ") {
		t.Fatalf("rawCreds.ClaudeAiOauth fields\n%s\nwant\n%s", strings.Join(fields, "\n"), strings.Join(want, "\n"))
	}
	// and nothing of the value reaches Login
	l, tok, _ := parseCreds([]byte(`{"claudeAiOauth":{"refreshToken":"` + refresh + `","accessToken":"a"}}`))
	b, _ := json.Marshal(l)
	if strings.Contains(string(b), refresh) || strings.Contains(tok, refresh) {
		t.Fatal("the refresh token's value was kept")
	}
}

// Reload reads at once, even inside the macOS 10-minute gap that Current
// keeps for keychain sign-ins.
func TestReloadSkipsMacGap(t *testing.T) {
	ctx := context.Background()
	h := t.TempDir()
	var mu sync.Mutex
	item := credsJSON(t0.Add(-time.Minute))
	kc := func(context.Context, string) ([]byte, error) {
		mu.Lock()
		defer mu.Unlock()
		return []byte(item), nil
	}
	clk := clock.NewFake(t0)
	r := NewReader(Options{Home: h, UseKeychain: true, Keychain: kc, Clock: clk})
	eq(t, r.Current(ctx).State(clk.Now()), "expired")
	// Claude Code renewed its keychain item; nothing on disk changed
	mu.Lock()
	item = credsJSON(t0.Add(8 * time.Hour))
	mu.Unlock()
	clk.Advance(time.Minute)
	eq(t, r.Current(ctx).State(clk.Now()), "expired") // Current waits for the gap
	reads := r.Reads()
	l := r.Reload(ctx)
	eq(t, r.Reads(), reads+1)
	eq(t, l.State(clk.Now()), "ok")
	eq(t, l.ExpiresAt.Equal(t0.Add(8*time.Hour).Truncate(time.Millisecond)), true)
	eq(t, r.Current(ctx).State(clk.Now()), "ok")
}

// The stamp of a file sign-in is its size and time; of a keychain sign-in a
// hash of the item. Equal stamps compare equal with ==.
func TestStamp(t *testing.T) {
	ctx := context.Background()
	h := t.TempDir()
	r := NewReader(Options{Home: h, Clock: clock.NewFake(t0)})
	none, err := r.Stamp(ctx)
	must(t, err)
	p := writeCreds(t, filepath.Join(h, ".claude"), t0)
	a, err := r.Stamp(ctx)
	must(t, err)
	if a == none {
		t.Fatal("a new file kept the stamp of no file")
	}
	b, _ := r.Stamp(ctx)
	eq(t, a == b, true)
	eq(t, a.Key() == b.Key(), true)
	touchLater(t, p, time.Second)
	c, _ := r.Stamp(ctx)
	if c == a || c.Key() == a.Key() {
		t.Fatal("a new modification time kept the stamp")
	}
	if strings.Contains(a.Key(), fakeToken) || len(a.Key()) > 32 {
		t.Fatalf("key %q", a.Key())
	}

	var mu sync.Mutex
	item := credsJSON(t0)
	kc := func(context.Context, string) ([]byte, error) {
		mu.Lock()
		defer mu.Unlock()
		if item == "" {
			return nil, errors.New("keychain: no item")
		}
		return []byte(item), nil
	}
	k := NewReader(Options{Home: t.TempDir(), UseKeychain: true, Keychain: kc, Clock: clock.NewFake(t0)})
	k1, err := k.Stamp(ctx)
	must(t, err)
	k2, _ := k.Stamp(ctx)
	eq(t, k1 == k2, true)
	mu.Lock()
	item = credsJSON(t0.Add(time.Hour))
	mu.Unlock()
	k3, _ := k.Stamp(ctx)
	if k3 == k1 {
		t.Fatal("a changed keychain item kept the stamp")
	}
	mu.Lock()
	item = ""
	mu.Unlock()
	if _, err := k.Stamp(ctx); err == nil {
		t.Fatal("an unreadable keychain without a file gave a stamp")
	}
	// with the file there, the file's stamp stands in
	kh := t.TempDir()
	writeCreds(t, filepath.Join(kh, ".claude"), t0)
	k = NewReader(Options{Home: kh, UseKeychain: true, Keychain: kc, Clock: clock.NewFake(t0)})
	if _, err := k.Stamp(ctx); err != nil {
		t.Fatal(err)
	}
	_ = os.Remove(p)
}
