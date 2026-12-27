package api

import (
	"context"
	"net/http"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/antresol-app/antresol-addon-online/internal/online"
	"github.com/antresol-app/antresol/addonkit"
)

// fakeVoices is the server's voice memory: habit by its exact name; err
// answers for a server without it.
type fakeVoices struct {
	mu      sync.Mutex
	habit   string
	err     error
	watched []online.VoiceWatched
}

var noVoices = &addonkit.APIError{Status: http.StatusNotFound, Message: "Not Found"}

func (f *fakeVoices) MatchVoice(_ context.Context, _ int64, _ int, names []online.VoiceName) (string, int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return "", -1, f.err
	}
	return f.habit, slices.IndexFunc(names, func(n online.VoiceName) bool { return n.Voice == f.habit }), nil
}

func (f *fakeVoices) VoiceWatched(_ context.Context, w online.VoiceWatched) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.watched = append(f.watched, w)
	return f.err
}

func (f *fakeVoices) set(habit string, err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.habit, f.err = habit, err
}

// The positions a play saves say how long it has gone on in its voice: a
// change of voice starts anew, a seek, a film and a save sent later count
// nothing.
func TestVoice_ProgressCounts(t *testing.T) {
	f := &fakeVoices{}
	svc := fakeOnline(t, false)
	svc.Voices = f
	e := newEnv(t, svc)
	save := func(kind string, pos int, extra string) {
		t.Helper()
		body := `{"kind":"` + kind + `","tmdbId":3,"season":1,"episode":2,"positionMs":` + itoa(pos) + `,"durationMs":3000000,"source":"alpha"` + extra + `}`
		if w := e.do("PUT", "/api/addons/online/x/progress", body, mama); w.Code != 204 {
			t.Fatalf("put: %d %s", w.Code, w.Body)
		}
	}
	dub := `,"voice":"Дубляж","byHand":true,"voices":["Дубляж","LostFilm"]`
	save("series", 10_000, dub)
	save("series", 15_000, dub)
	save("series", 20_000, `,"voice":"Дубляж"`)
	save("series", 900_000, dub) // a seek
	save("series", 905_000, dub)
	if len(f.watched) != 3 {
		t.Fatalf("%+v", f.watched)
	}
	w := f.watched[2]
	if w.UserID != mama.ID || w.Kind != "series" || w.TMDBID != 3 || w.Season != 1 || w.Episode != 2 || w.VoiceName != (online.VoiceName{Voice: "Дубляж", Lang: "ru", Dub: "dub"}) ||
		!w.ByHand || w.PlayedMs != 15_000 || !slices.Equal(w.Options, []string{"Дубляж", "LostFilm"}) {
		t.Fatalf("%+v", w)
	}
	// another voice: from nothing
	save("series", 910_000, `,"voice":"LostFilm"`)
	save("series", 915_000, `,"voice":"LostFilm"`)
	if w := f.watched[len(f.watched)-1]; len(f.watched) != 4 || w.Voice != "LostFilm" || w.PlayedMs != 5_000 || w.ByHand {
		t.Fatalf("%+v", f.watched)
	}
	save("movie", 10_000, dub)
	save("movie", 15_000, dub)
	later := time.Now().Add(-time.Hour).UTC().Format(time.RFC3339)
	save("series", 920_000, `,"voice":"LostFilm","updatedAt":"`+later+`"`)
	if len(f.watched) != 4 {
		t.Fatalf("%+v", f.watched)
	}
	// a server without the memory: the save is as ever
	f.set("", noVoices)
	save("series", 925_000, `,"voice":"LostFilm"`)
}

// An episode not begun starts in the habitual voice, in the offers and in
// «сразу», while that voice has it; a begun one keeps the title's own choice.
func TestVoice_NewEpisodeStartsInTheHabit(t *testing.T) {
	const multi, dub = "Многоголосый", "Дубляж"
	const first = `{"kind":"series","tmdbId":1396,"season":1,"episode":1,"langs":["ru"]}`
	f := &fakeVoices{}
	e := newAppEnv(t)
	e.f.svc.Voices = f
	// the voice the first offer, and what «сразу» for that episode, plays in
	offered := func(body string) string {
		t.Helper()
		got := e.found(t, admin, body)
		if len(got) == 0 {
			t.Fatal("no offers")
		}
		return got[0].Voice
	}
	quick := func(season, episode int) string {
		t.Helper()
		a, w := e.run(t, call("series", 1396, "", `,"quick":true,"season":`+itoa(season)+`,"episode":`+itoa(episode)), admin)
		if w.Code != 200 || a.Play == nil {
			t.Fatalf("quick: %d %s", w.Code, w.Body)
		}
		s, ok := e.api.sessions.get(a.Play.Session, admin.ID)
		if !ok || s.season != season || s.episode != episode {
			t.Fatalf("session %+v", s)
		}
		return s.voice
	}
	remember := func(season, pos int) {
		t.Helper()
		body := `{"kind":"series","tmdbId":1396,"season":` + itoa(season) + `,"episode":1,"positionMs":` + itoa(pos) + `,"durationMs":100000,"source":"beta","voice":"` + dub + `"}`
		if w := e.do("PUT", "/api/addons/online/x/progress", body, admin); w.Code != 204 {
			t.Fatalf("remember: %d %s", w.Code, w.Body)
		}
	}
	remember(2, 99_000) // another episode, watched in the other voice
	f.set(multi, nil)
	if got := offered(first); got != multi {
		t.Fatal(got)
	}
	if got := quick(1, 1); got != multi {
		t.Fatal(got)
	}
	// the habit has no second episode yet: the usual voice
	if got := offered(waysEpisode); got != dub {
		t.Fatal(got)
	}
	if got := quick(1, 2); got != dub {
		t.Fatal(got)
	}
	// begun in the other voice: it stays there
	remember(1, 20_000)
	if got := offered(first); got != dub {
		t.Fatal(got)
	}
	if got := quick(1, 1); got != dub {
		t.Fatal(got)
	}
	// watched to the end, «сразу» goes on with the next: the habit lacks it
	remember(1, 99_000)
	a, w := e.run(t, call("series", 1396, "", `,"quick":true`), admin)
	if s, ok := e.api.sessions.get(a.Play.Session, admin.ID); w.Code != 200 || !ok || s.episode != 2 || s.voice != dub {
		t.Fatalf("next: %d %+v", w.Code, s)
	}
	// a server without the memory: as before
	f.set(multi, noVoices)
	if got := quick(2, 1); got != dub {
		t.Fatal(got)
	}
}

func TestVoice_HabitRoute(t *testing.T) {
	f := &fakeVoices{habit: "LostFilm"}
	svc := fakeOnline(t, false)
	e := newEnv(t, svc)
	get := func(q string, u *addonkit.User) (int, string) {
		w := e.do("GET", "/api/addons/online/x/habit?"+q, "", u)
		return w.Code, w.Body.String()
	}
	const q = "kind=series&tmdbId=3&voice=NewStudio&voice=LostFilm"
	if code, body := get(q, mama); code != 200 || body != "{\"voice\":\"\"}\n" { // no memory
		t.Fatal(code, body)
	}
	svc.Voices = f
	if code, body := get(q, mama); code != 200 || body != "{\"voice\":\"LostFilm\"}\n" {
		t.Fatal(code, body)
	}
	if code, _ := get("kind=movie&tmdbId=3&voice=LostFilm", mama); code != 400 {
		t.Fatal(code)
	}
	if code, _ := get(q, nil); code != 403 {
		t.Fatal(code)
	}
}

// The apps' saves carry the same two fields.
func TestVoice_AppProgressCounts(t *testing.T) {
	e := newAppEnv(t)
	f := &fakeVoices{}
	e.api.d.Online.Voices = f
	first := `{"kind":"series","tmdbId":1396,"season":1,"episode":1,"positionMs":10000,"durationMs":100000,"source":"beta","voice":"Многоголосый","quality":"720p"}`
	if w := e.do("PUT", "/api/addons/online/x/progress", first, admin); w.Code != 204 {
		t.Fatalf("progress: %d %s", w.Code, w.Body)
	}
	a, w := e.run(t, call("series", 1396, "", `,"quick":true`), admin)
	if a.Play == nil {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	for _, pos := range []string{"15000", "20000"} {
		body := `{"way":"watch","session":"` + a.Play.Session + `","positionMs":` + pos + `,"durationMs":100000,"byHand":true,"voices":["Дубляж","LostFilm"]}`
		if w := e.do("PUT", app+"/progress", body, admin); w.Code != 204 {
			t.Fatalf("progress: %d %s", w.Code, w.Body)
		}
	}
	if len(f.watched) != 2 || !f.watched[1].ByHand || !slices.Equal(f.watched[1].Options, []string{"Дубляж", "LostFilm"}) {
		t.Fatalf("%+v", f.watched)
	}
}
