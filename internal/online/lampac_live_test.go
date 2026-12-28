package online

import (
	"context"
	"os"
	"testing"
	"time"
)

// TestLiveLampac asks a real Lampac what the addon asks it, and reads the
// answers with the addon's own code: the list of sources of a film and of a
// series. Only Lampac's own answers count: whether the sites behind it are up
// says nothing about its version. .github/workflows/lampac.yml runs it on a
// fresh container; without LAMPAC_LIVE_URL it is skipped.
func TestLiveLampac(t *testing.T) {
	at := os.Getenv("LAMPAC_LIVE_URL")
	if at == "" {
		t.Skip("LAMPAC_LIVE_URL is not set")
	}
	l, err := NewLampac(at)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	for name, q := range map[string]Q{
		"film":   {TMDBID: 438631, IMDb: "tt1160419", Title: "Дюна", OriginalTitle: "Dune", OriginalLanguage: "en", Year: 2021},
		"series": {TMDBID: 87108, IMDb: "tt7366338", Title: "Чернобыль", OriginalTitle: "Chernobyl", OriginalLanguage: "en", Year: 2019, Serial: true},
	} {
		events, err := l.Events(ctx, q)
		if err != nil {
			t.Fatalf("%s: the sources: %v", name, err)
		}
		usable := 0
		for _, e := range events {
			p, err := l.relative(e.URL, litePath)
			if e.Name == "" || err != nil {
				t.Errorf("%s: source %q, %q: the addon cannot ask it: %v", name, e.Name, e.Balanser, err)
				continue
			}
			if p != "" && !e.Rch {
				usable++
			}
		}
		t.Logf("%s: %d sources, %d of them for the addon", name, len(events), usable)
		if usable < 5 {
			t.Errorf("%s: only %d usable sources of %d", name, usable, len(events))
		}
	}
}
