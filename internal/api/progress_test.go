package api

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/antresol-app/antresol-addon-online/internal/coretest"
	"github.com/antresol-app/antresol-addon-online/internal/online"
	"github.com/antresol-app/antresol/addonkit"
)

// withCore mirrors the progress into core (the library and its progress,
// as *addonkit.Client would).
func withCore(core *coretest.Core) envOpt {
	return func(d *Deps) {
		d.Progress.Lib, d.Progress.Progress, d.Progress.Users = core, core, core
	}
}

// A save of a title the library has goes to the library's progress too
// (PUT /progress of the core, a played save), as the profile's own;
// an item the core refuses the profile (over its limit) is saved online
// only, and the answer is still 204.
func TestProgress_MirrorsLibraryItem(t *testing.T) {
	core := &coretest.Core{Profiles: []addonkit.User{*admin, *teen, *mama}}
	movie := core.AddMovie(3)
	ep := core.AddEpisode(438631, 1, 2)
	e := newEnv(t, fakeOnline(t, false), withCore(core))
	at := time.Now().Add(-time.Minute).UTC().Truncate(time.Second)
	body := `{"kind":"movie","tmdbId":3,"positionMs":60000,"durationMs":100000,"source":"alpha","updatedAt":"` + at.Format(time.RFC3339) + `"}`
	if w := e.do("PUT", "/api/addons/online/x/progress", body, mama); w.Code != 204 {
		t.Fatalf("put: %d %s", w.Code, w.Body)
	}
	if len(core.Saves) != 1 {
		t.Fatalf("saves: %+v", core.Saves)
	}
	s := core.Saves[0]
	if s.UserID != mama.ID || s.ItemID != movie || s.PositionMs != 60000 || s.DurationMs != 100000 || !s.Played || !s.At.Equal(at) {
		t.Fatalf("mirrored %+v", s)
	}
	if p, ok := core.Get(mama.ID, movie); !ok || p.PositionMs != 60000 {
		t.Fatalf("library progress %+v %v", p, ok)
	}
	// an episode: by season and number
	body = `{"kind":"series","tmdbId":438631,"season":1,"episode":2,"positionMs":5000,"durationMs":100000}`
	if w := e.do("PUT", "/api/addons/online/x/progress", body, mama); w.Code != 204 {
		t.Fatalf("episode put: %d %s", w.Code, w.Body)
	}
	if len(core.Saves) != 2 || core.Saves[1].ItemID != ep || core.Saves[1].UserID != mama.ID {
		t.Fatalf("episode mirror: %+v", core.Saves)
	}
	// the core refuses the item to the profile: saved online only
	core.Hidden = map[int64]bool{movie: true}
	body = `{"kind":"movie","tmdbId":3,"positionMs":70000,"durationMs":100000}`
	if w := e.do("PUT", "/api/addons/online/x/progress", body, teen); w.Code != 204 {
		t.Fatalf("refused mirror: %d %s", w.Code, w.Body)
	}
	if len(core.Saves) != 2 {
		t.Fatalf("a refused item was mirrored: %+v", core.Saves)
	}
	if w := e.do("GET", "/api/addons/online/x/progress?kind=movie&tmdbId=3", "", teen); w.Code != 200 || !strings.Contains(w.Body.String(), `"positionMs":70000`) {
		t.Fatalf("online entry: %d %s", w.Code, w.Body)
	}
	// each profile's own entries: the keying is the profile's uid
	if w := e.do("GET", "/api/addons/online/x/progress?kind=movie&tmdbId=3", "", mama); !strings.Contains(w.Body.String(), `"positionMs":60000`) {
		t.Fatalf("mama's entry: %s", w.Body)
	}
	var uids []string
	rows, err := e.db.Query(`SELECT DISTINCT user_uid FROM online_progress ORDER BY user_uid`)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var u string
		rows.Scan(&u)
		uids = append(uids, u)
	}
	rows.Close()
	if strings.Join(uids, ",") != "uid-mama,uid-teen" {
		t.Fatalf("uids %v", uids)
	}
}

// The poster of a saved title goes into the core's image cache (POST
// /images) in the background, and its cache name onto the title's
// entries; a failed fetch is not asked again at once.
func TestProgress_PosterThroughCoreImages(t *testing.T) {
	var mu sync.Mutex
	var asked []string
	fail := true
	e := newEnv(t, fakeOnline(t, false), func(d *Deps) {
		d.CacheImage = func(_ context.Context, url string) (string, error) {
			mu.Lock()
			defer mu.Unlock()
			asked = append(asked, url)
			if fail {
				return "", errors.New("down")
			}
			return "0123456789abcdef0123456789abcdef01234567.jpg", nil
		}
	})
	body := `{"kind":"movie","tmdbId":3,"positionMs":10000,"durationMs":100000}`
	if w := e.do("PUT", "/api/addons/online/x/progress", body, mama); w.Code != 204 {
		t.Fatalf("put: %d %s", w.Code, w.Body)
	}
	e.api.Wait()
	if w := e.do("PUT", "/api/addons/online/x/progress", body, mama); w.Code != 204 {
		t.Fatalf("put: %d %s", w.Code, w.Body)
	}
	e.api.Wait()
	mu.Lock()
	if len(asked) != 1 || asked[0] != "https://image.example/t/p/w342/movie.jpg" {
		t.Fatalf("asked %v", asked)
	}
	mu.Unlock()
	// past the retry pause: fetched, recorded on the entry
	mu.Lock()
	fail = false
	mu.Unlock()
	e.api.posters.now = func() time.Time { return time.Now().Add(posterRetry + time.Minute) }
	if w := e.do("PUT", "/api/addons/online/x/progress", body, mama); w.Code != 204 {
		t.Fatalf("put: %d %s", w.Code, w.Body)
	}
	e.api.Wait()
	var poster string
	if err := e.db.QueryRow(`SELECT poster FROM online_progress WHERE kind='movie' AND tmdb_id=3`).Scan(&poster); err != nil ||
		poster != "0123456789abcdef0123456789abcdef01234567.jpg" {
		t.Fatalf("poster %q %v", poster, err)
	}
}

func TestOnlineProgressRoutes(t *testing.T) {
	e := newEnv(t, fakeOnline(t, false))
	body := `{"kind":"series","tmdbId":3,"season":1,"episode":2,"positionMs":60000,"durationMs":100000,"source":"alpha","voice":"Дубляж","quality":"1080p"}`
	if w := e.do("PUT", "/api/addons/online/x/progress", body, admin); w.Code != 204 || w.Body.Len() != 0 {
		t.Fatalf("put: %d %s", w.Code, w.Body)
	}
	w := e.do("GET", "/api/addons/online/x/progress?kind=series&tmdbId=3", "", admin)
	var out struct {
		Entries []struct {
			Kind                   string
			TmdbID                 int `json:"tmdbId"`
			Season, Episode        int
			PositionMs             int64 `json:"positionMs"`
			Finished               bool
			Source, Voice, Quality string
		}
		Last *struct {
			Source, Voice, Quality string
			Season, Episode        int
		}
	}
	if err := json.Unmarshal(w.Body.Bytes(), &out); w.Code != 200 || err != nil || len(out.Entries) != 1 || out.Last == nil {
		t.Fatalf("get: %d %s", w.Code, w.Body)
	}
	if en := out.Entries[0]; en.TmdbID != 3 || en.Season != 1 || en.Episode != 2 || en.PositionMs != 60000 || en.Finished || en.Voice != "Дубляж" {
		t.Fatalf("%+v", en)
	}
	if l := out.Last; l.Source != "alpha" || l.Quality != "1080p" || l.Season != 1 || l.Episode != 2 {
		t.Fatalf("last %+v", l)
	}
	// a queued save from before the stored one (updatedAt) is ignored
	stale := `{"kind":"series","tmdbId":3,"season":1,"episode":2,"positionMs":5000,"durationMs":100000,"source":"beta","updatedAt":"2020-01-01T00:00:00Z"}`
	if w := e.do("PUT", "/api/addons/online/x/progress", stale, admin); w.Code != 204 {
		t.Fatalf("stale put: %d %s", w.Code, w.Body)
	}
	if w := e.do("GET", "/api/addons/online/x/progress?kind=series&tmdbId=3", "", admin); !strings.Contains(w.Body.String(), `"positionMs":60000`) {
		t.Fatalf("stale save overwrote: %s", w.Body)
	}
	w = e.do("GET", "/api/addons/online/x/progress?kind=movie&tmdbId=3", "", admin)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"entries":[]`) || !strings.Contains(w.Body.String(), `"last":null`) {
		t.Fatalf("empty: %d %s", w.Code, w.Body)
	}
	for _, bad := range []string{"kind=game&tmdbId=3", "kind=movie&tmdbId=0", "kind=movie&tmdbId=999"} {
		if w := e.do("GET", "/api/addons/online/x/progress?"+bad, "", admin); w.Code != 400 {
			t.Fatalf("%s: %d %s", bad, w.Code, w.Body)
		}
	}
	for _, bad := range []string{`{"kind":"game","tmdbId":3}`, `{"kind":`} {
		if w := e.do("PUT", "/api/addons/online/x/progress", bad, admin); w.Code != 400 {
			t.Fatalf("bad put %s: %d %s", bad, w.Code, w.Body)
		}
	}
	if w := e.do("GET", "/api/addons/online/x/progress?kind=series&tmdbId=3", "", nil); w.Code != 403 {
		t.Fatalf("no profile: %d", w.Code)
	}
	// a header without a uid names no profile: refused at the gate, before
	// the store (whose ErrNoProfile stays for the scanner's identities)
	if w := e.do("PUT", "/api/addons/online/x/progress", body, &addonkit.User{ID: 9}); w.Code != 403 {
		t.Fatalf("no uid: %d %s", w.Code, w.Body)
	}
}

func TestOnlineProgressGate(t *testing.T) {
	e := newEnv(t, fakeOnline(t, false))
	body := `{"kind":"movie","tmdbId":3,"positionMs":1,"durationMs":10}`
	if w := e.do("PUT", "/api/addons/online/x/progress", body, kid); w.Code != 403 || errOf(w) != "Недоступно в детском профиле" {
		t.Fatalf("kid put: %d %s", w.Code, w.Body)
	}
	if w := e.do("GET", "/api/addons/online/x/progress?kind=movie&tmdbId=3", "", kid); w.Code != 403 || errOf(w) != "Недоступно в детском профиле" {
		t.Fatalf("kid get: %d %s", w.Code, w.Body)
	}
	for _, id := range []string{"1", "2"} { // 18+, unrated
		if w := e.do("PUT", "/api/addons/online/x/progress", `{"kind":"movie","tmdbId":`+id+`,"positionMs":1,"durationMs":10}`, teen); w.Code != 403 ||
			errOf(w) != "Недоступно для этого профиля" {
			t.Fatalf("teen put %s: %d %s", id, w.Code, w.Body)
		}
		if w := e.do("GET", "/api/addons/online/x/progress?kind=movie&tmdbId="+id, "", teen); w.Code != 403 {
			t.Fatalf("teen get %s: %d %s", id, w.Code, w.Body)
		}
	}
	if w := e.do("PUT", "/api/addons/online/x/progress", body, teen); w.Code != 204 {
		t.Fatalf("teen 12+: %d %s", w.Code, w.Body)
	}
}

// The web's progress answer carries the own mark and the Family that wrote the
// current place; going back to the mark is POST progress/own, which answers
// with the place it went back to.
func TestProgressOwnRoutes(t *testing.T) {
	core := &coretest.Core{}
	e := newEnv(t, fakeOnline(t, false), familyOpts(core)...)
	ps := e.api.d.Progress
	ctx := context.Background()
	save := func(u *addonkit.User, season, episode int, pos int64) {
		t.Helper()
		if err := ps.Save(ctx, *u, online.Entry{Kind: "series", TMDBID: 3, Season: season, Episode: episode, PositionMs: pos, DurationMs: 100_000,
			Source: "alpha", Voice: "Дубляж", Quality: "1080p", Title: "Альфа", Rating: "12+"}); err != nil {
			t.Fatal(err)
		}
	}
	type view struct {
		Entries []struct {
			Season, Episode int
			PositionMs      int64
			ViaFamily       string
		}
		Own *struct {
			Season, Episode int
			PositionMs      int64
			DurationMs      int64
			Played          bool
		}
		ViaFamily *string
	}
	get := func(u *addonkit.User) (view, string) {
		t.Helper()
		w := e.do("GET", "/api/addons/online/x/progress?kind=series&tmdbId=3", "", u)
		var v view
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &v) != nil {
			t.Fatalf("get: %d %s", w.Code, w.Body)
		}
		return v, w.Body.String()
	}

	// nothing watched: the keys are there, null
	if _, raw := get(mama); !strings.Contains(raw, `"own":null`) || !strings.Contains(raw, `"viaFamily":null`) {
		t.Fatalf("empty: %s", raw)
	}

	save(mama, 1, 1, 43_000)
	save(family, 1, 2, 65_000)
	v, raw := get(mama)
	if v.Own == nil || v.Own.Season != 1 || v.Own.Episode != 1 || v.Own.PositionMs != 43_000 || v.Own.DurationMs != 100_000 || v.Own.Played ||
		v.ViaFamily == nil || *v.ViaFamily != "Семья" || len(v.Entries) != 2 || v.Entries[0].Episode != 2 || v.Entries[0].ViaFamily != "Семья" {
		t.Fatalf("under the Family: %s", raw)
	}
	// a profile of its own watching only has neither
	save(admin, 1, 1, 10_000)
	if v, raw := get(admin); v.Own != nil || v.ViaFamily != nil {
		t.Fatalf("admin: %s", raw)
	}

	w := e.do("POST", "/api/addons/online/x/progress/own", `{"kind":"series","tmdbId":3}`, mama)
	var got struct {
		Kind                   string
		TmdbID                 int `json:"tmdbId"`
		Season, Episode        int
		PositionMs, DurationMs int64
		Finished               bool
		Source, Voice, Quality string
		ViaFamily              string
	}
	if err := json.Unmarshal(w.Body.Bytes(), &got); w.Code != 200 || err != nil || got.Kind != "series" || got.TmdbID != 3 || got.Season != 1 ||
		got.Episode != 1 || got.PositionMs != 43_000 || got.Finished || got.Source != "alpha" || got.Quality != "1080p" || got.ViaFamily != "" {
		t.Fatalf("restore: %d %s", w.Code, w.Body)
	}
	if v, raw := get(mama); v.Own != nil || v.ViaFamily != nil || len(v.Entries) != 1 || v.Entries[0].Episode != 1 {
		t.Fatalf("after: %s", raw)
	}
	if w := e.do("POST", "/api/addons/online/x/progress/own", `{"kind":"series","tmdbId":3}`, mama); w.Code != 409 || errOf(w) != "Своего места здесь нет" {
		t.Fatalf("again: %d %s", w.Code, w.Body)
	}

	// who may ask, and what
	for name, c := range map[string]struct {
		u    *addonkit.User
		body string
		code int
	}{
		"kid":        {kid, `{"kind":"series","tmdbId":3}`, 403},
		"no profile": {nil, `{"kind":"series","tmdbId":3}`, 403},
		"over limit": {teen, `{"kind":"movie","tmdbId":1}`, 403},
		"bad kind":   {mama, `{"kind":"game","tmdbId":3}`, 400},
		"no id":      {mama, `{"kind":"series"}`, 400},
		"not JSON":   {mama, `{`, 400},
	} {
		if w := e.do("POST", "/api/addons/online/x/progress/own", c.body, c.u); w.Code != c.code {
			t.Errorf("%s: %d %s", name, w.Code, w.Body)
		}
	}
	e.enabled.Store(false)
	if w := e.do("POST", "/api/addons/online/x/progress/own", `{"kind":"series","tmdbId":3}`, mama); w.Code != 404 {
		t.Errorf("off: %d %s", w.Code, w.Body)
	}
}

// A stream that broke off at its start leaves no place; one already there
// moves back.
func TestProgress_BrokenStartIsNoPlace(t *testing.T) {
	e := newAppEnv(t)
	save := func(ms string) {
		t.Helper()
		w := e.do("PUT", "/api/addons/online/x/progress", `{"kind":"movie","tmdbId":3,"positionMs":`+ms+`,"durationMs":100000,"source":"alpha"}`, admin)
		if w.Code != 204 {
			t.Fatal(w.Code, w.Body)
		}
	}
	save("588")
	if n := len(e.saved(t, admin, "movie", 3).Entries); n != 0 {
		t.Fatalf("%d entries after a broken start", n)
	}
	save("6000")
	save("0")
	if en := e.saved(t, admin, "movie", 3).Entries; len(en) != 1 || en[0].PositionMs != 0 {
		t.Fatalf("back to the start: %+v", en)
	}
}
