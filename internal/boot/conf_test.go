package boot

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/antresol-app/antresol-addon-online/internal/lampacconf"
	"github.com/antresol-app/antresol-addon-online/internal/online"
)

// A change of init.conf reaches the lists of titles opened before it: they are
// asked anew, after each of the three kinds of change.
func TestConfChangeAsksTheSourcesAgain(t *testing.T) {
	var asked atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/lite/events" {
			w.Write([]byte(`{}`))
			return
		}
		if r.URL.Query().Get("id") == "1" {
			asked.Add(1)
		}
		w.Write([]byte(`[{"name":"Alpha","url":"/lite/alpha","balanser":"alpha","show":true}]`))
	}))
	defer srv.Close()
	path := filepath.Join(t.TempDir(), "init.conf")
	if err := os.WriteFile(path, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	b, err := run(t, Config{DataDir: t.TempDir(), LampacURL: srv.URL + "/", LampacConf: path,
		Titles: func(context.Context, string, int) (online.TitleCtx, error) { return online.TitleCtx{Title: "T"}, nil }})
	if err != nil {
		t.Fatal(err)
	}
	b.confApplied = time.Millisecond
	ctx := context.Background()
	if err := b.SetEnabled(ctx, true); err != nil {
		t.Fatal(err)
	}
	list := func() {
		t.Helper()
		if _, err := b.Service().Sources(ctx, online.User{ID: 1}, "movie", 1); err != nil {
			t.Fatal(err)
		}
	}
	list()
	list()
	if n := asked.Load(); n != 1 {
		t.Fatalf("asked %d times before a change", n)
	}
	secret := "x"
	for i, change := range []func() error{
		func() error {
			return b.SaveConfSource(ctx, lampacconf.SourceSave{Name: "Alpha", Kind: lampacconf.KindToken, Secret: &secret})
		},
		func() error { return b.SaveConfProxy(lampacconf.ProxySave{URL: "socks5://192.0.2.1:1080"}) },
		func() error { return b.RemoveConfSource("Alpha") },
	} {
		if err := change(); err != nil {
			t.Fatal(err)
		}
		for end := time.Now().Add(3 * time.Second); asked.Load() != int32(i+2); time.Sleep(5 * time.Millisecond) {
			if time.Now().After(end) {
				t.Fatalf("change %d: the list is still the old one", i)
			}
			list()
		}
	}
	// a refused change changes nothing
	if err := b.SaveConfProxy(lampacconf.ProxySave{URL: "nonsense"}); err == nil {
		t.Fatal("taken")
	}
	time.Sleep(20 * time.Millisecond)
	if list(); asked.Load() != 4 {
		t.Fatalf("asked %d times", asked.Load())
	}
}
