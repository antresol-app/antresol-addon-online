package api

import (
	"context"
	"net/http"
	"testing"

	"github.com/antresol-app/antresol-addon-online/internal/online"
)

// The ref x/app/run gives is the one play-ref there is: what a TV's
// family.adopt parses (ParsePlayRef, then Refs.Open of its R) and what another
// profile's x/app/run plays from the position it names.
func TestRunPlayRefIsTheOneFormat(t *testing.T) {
	e := newAppEnv(t)
	ctx := context.Background()
	src := e.step(t, call("movie", 438631, "", ""))
	files := e.step(t, call("movie", 438631, src.Rows[0].Ref, ""))
	quality := e.step(t, call("movie", 438631, files.Rows[0].Ref, ""))
	first, w := e.run(t, call("movie", 438631, quality.Rows[1].Ref, ""), mama) // 720p
	if w.Code != 200 || first.Play == nil || first.Play.Ref == "" {
		t.Fatalf("run: %d %s", w.Code, w.Body)
	}

	// the adopter's hook reads the ref the run gave
	pr, err := online.ParsePlayRef(first.Play.Ref)
	if err != nil || pr.K != online.RefPlay || pr.Q != "720p" {
		t.Fatalf("parse: %+v %v", pr, err)
	}
	_, rc, err := e.api.d.Online.Refs.Open(pr.R)
	if err != nil || rc.Kind != "movie" || rc.TMDBID != 438631 || rc.Source != "alpha" {
		t.Fatalf("open: %+v %v", rc, err)
	}
	if err := e.api.d.Progress.AdoptPlace(ctx, *teen, "movie", 438631, 0, 0, 61_000, rc, pr.Q); err != nil {
		t.Fatal(err)
	}
	got := e.saved(t, teen, "movie", 438631)
	if len(got.Entries) != 1 || got.Entries[0].PositionMs != 61_000 || got.Entries[0].Source != rc.Source ||
		got.Entries[0].Voice != rc.Voice || got.Entries[0].Quality != "720p" {
		t.Fatalf("adopted %+v", got.Entries)
	}

	// and another profile's run plays the same ref from a position of its own
	a, w := e.run(t, call("movie", 438631, first.Play.Ref, `,"startSec":61`), teen)
	if w.Code != 200 || a.Pick || a.Play == nil || a.Play.StartSec != 61 || a.Play.Quality.Current != "720p" {
		t.Fatalf("another profile's run: %d %s", w.Code, w.Body)
	}
}

// A place adopted from another profile goes on with «Сразу» in the voice-over
// it was made in; when the source has no such voice-over any more, the
// profile picks (never another voice-over played unasked), and the position is
// kept.
func TestAdoptThenQuickPicksWhenVoiceGone(t *testing.T) {
	e := newAppEnv(t)
	ctx := context.Background()
	e.step(t, call("series", 1396, "", "")) // the title's sources are known now
	ps := e.api.d.Progress
	own := func(voice string) {
		t.Helper()
		if err := ps.Save(ctx, *mama, online.Entry{Kind: "series", TMDBID: 1396, Season: 1, Episode: 1, PositionMs: 20_000,
			DurationMs: 100_000, Source: "beta", Voice: voice, Quality: "720p", Title: "Бета", Rating: "12+", Year: 2020}); err != nil {
			t.Fatal(err)
		}
	}

	// the voice-over is there: it goes on from the adopted position
	own("Многоголосый")
	if err := ps.AdoptFrom(ctx, *admin, mama.UID, "series", 1396); err != nil {
		t.Fatal(err)
	}
	a, w := e.run(t, call("series", 1396, "", `,"quick":true`), admin)
	if w.Code != 200 || a.Play == nil || a.Play.StartSec != 20 {
		t.Fatalf("adopted: %d %s", w.Code, w.Body)
	}

	// the voice-over is gone from the source: pick, and the place is still there
	own("Озвучка, которой больше нет")
	if err := ps.AdoptFrom(ctx, *admin, mama.UID, "series", 1396); err != nil {
		t.Fatal(err)
	}
	a, w = e.run(t, call("series", 1396, "", `,"quick":true`), admin)
	if w.Code != 200 || !a.Pick || a.Play != nil {
		t.Fatalf("voice gone: %d %s", w.Code, w.Body)
	}
	got := e.saved(t, admin, "series", 1396)
	if len(got.Entries) != 1 || got.Entries[0].PositionMs != 20_000 || got.Entries[0].Voice != "Озвучка, которой больше нет" {
		t.Fatalf("place kept: %+v", got.Entries)
	}
}

// The same for a film: its files are the voice-overs.
func TestAdoptThenQuickPicksWhenFilmVoiceGone(t *testing.T) {
	e := newAppEnv(t)
	ctx := context.Background()
	e.step(t, call("movie", 438631, "", ""))
	ps := e.api.d.Progress
	for voice, wantPlay := range map[string]bool{"Многоголосый": true, "Озвучка, которой больше нет": false} {
		if err := ps.Save(ctx, *mama, online.Entry{Kind: "movie", TMDBID: 438631, PositionMs: 30_000, DurationMs: 100_000,
			Source: "alpha", Voice: voice, Title: "Альфа", Rating: "12+"}); err != nil {
			t.Fatal(err)
		}
		if err := ps.AdoptFrom(ctx, *admin, mama.UID, "movie", 438631); err != nil {
			t.Fatal(err)
		}
		a, w := e.run(t, call("movie", 438631, "", `,"quick":true`), admin)
		if w.Code != 200 || (a.Play != nil) != wantPlay || a.Pick == wantPlay {
			t.Fatalf("%s: %d %s", voice, w.Code, w.Body)
		}
		if wantPlay && a.Play.StartSec != 30 {
			t.Fatalf("%s: start %v", voice, a.Play.StartSec)
		}
	}
}

// A film whose source lists voice-over tabs keeps its «Сразу»: the voice-over
// a film's file is named by (its translate) need not be a name of the tabs, so
// the remembered one is matched among the files, and only when no file has it
// is the person asked.
func TestQuickFilmVoiceNotATabName(t *testing.T) {
	e := newAppEnv(t)
	ctx := context.Background()
	prev := e.f.extra.Load()
	h := func(w http.ResponseWriter, r *http.Request) bool {
		if r.URL.Path == "/lite/alpha" && r.URL.Query().Get("href") == "" {
			w.Write([]byte(`{"type":"movie","voice":[` +
				`{"method":"link","url":"http://lampac.test:9118/lite/alpha?t=1","active":true,"name":"Вкладка A"},` +
				`{"method":"link","url":"http://lampac.test:9118/lite/alpha?t=2","active":false,"name":"Вкладка B"}],"data":[` +
				`{"method":"play","translate":"Дубляж (RU)","url":"http://cdn.example/v720/index.m3u8",` +
				`"quality":{"720p":"http://cdn.example/v720/index.m3u8"},"headers":{"Referer":"https://player.example/"}}]}`))
			return true
		}
		return prev != nil && (*prev)(w, r)
	}
	e.f.extra.Store(&h)
	e.step(t, call("movie", 438631, "", ""))
	ps := e.api.d.Progress
	for voice, wantPlay := range map[string]bool{"Дубляж (RU)": true, "Озвучка, которой больше нет": false} {
		if err := ps.Save(ctx, *mama, online.Entry{Kind: "movie", TMDBID: 438631, PositionMs: 30_000, DurationMs: 100_000,
			Source: "alpha", Voice: voice, Title: "Альфа", Rating: "12+"}); err != nil {
			t.Fatal(err)
		}
		if err := ps.AdoptFrom(ctx, *admin, mama.UID, "movie", 438631); err != nil {
			t.Fatal(err)
		}
		a, w := e.run(t, call("movie", 438631, "", `,"quick":true`), admin)
		if w.Code != 200 || (a.Play != nil) != wantPlay || a.Pick == wantPlay {
			t.Fatalf("%s: %d %s", voice, w.Code, w.Body)
		}
		if wantPlay && a.Play.StartSec != 30 {
			t.Fatalf("%s: start %v", voice, a.Play.StartSec)
		}
	}
}
