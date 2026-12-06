package hooks

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/antresol-app/antresol-addon-online/internal/online"
	"github.com/antresol-app/antresol/addonkit"
)

// famRatings are the TMDB ratings the family tests' titles have, by id.
var famRatings = map[int]string{1396: "12+", 438631: "18+", 11: "12+", 12: "18+", 13: "", 14: "12+"}

// famGate is the title gate of the tests (online.Service.Gate over a fake TMDB).
func famGate(_ context.Context, u online.User, _ string, id int) (online.TitleCtx, error) {
	r, ok := famRatings[id]
	if !ok {
		return online.TitleCtx{}, online.ErrUnknownTitle
	}
	return online.TitleCtx{Title: "T", Rating: r}, online.Allowed(u, r)
}

type famEnv struct {
	*hookEnv
	refs *online.Refs
}

func newFamilyHookEnv(t *testing.T, opts ...func(*Deps)) *famEnv {
	t.Helper()
	base, _ := url.Parse("http://lampac.test:9118/?uid=secret")
	refs := online.NewRefs([]byte("0123456789abcdef0123456789abcdef"), base)
	d := Deps{Refs: refs, Gate: famGate}
	for _, o := range opts {
		o(&d)
	}
	return &famEnv{hookEnv: newHookEnv(t, d), refs: refs}
}

// playRef is the ref x/app/run gives for an episode (a movie: 0, 0) of
// source beta in a voice-over: the signed ref wrapped as the one play-ref.
func (e *famEnv) playRef(kind string, id, season, episode int, quality string) string {
	e.t.Helper()
	r := e.refs.Mint("/lite/beta?s=1&t=1", online.RefContext{Kind: kind, TMDBID: id, Season: season, Episode: episode,
		Source: "beta", Voice: "Дубляж", File: 2, ID: "e2"})
	if r == "" {
		e.t.Fatal("ref not minted")
	}
	ref := online.PlayRef{K: online.RefPlay, R: r, Q: quality}
	if episode > 0 {
		ref.NS, ref.NE = season, episode+1
	}
	return ref.Encode()
}

func (e *famEnv) adopt(u *addonkit.User, body string) *httptest.ResponseRecorder {
	e.t.Helper()
	return e.call("family.adopt", u, body)
}

func errText(w *httptest.ResponseRecorder) string {
	var m struct{ Error string }
	json.Unmarshal(w.Body.Bytes(), &m)
	return m.Error
}

func TestFamilyOfHook(t *testing.T) {
	e := newFamilyHookEnv(t)
	e.save(mama, online.Entry{Kind: "series", TMDBID: 1396, Season: 1, Episode: 2, PositionMs: 43_000, DurationMs: 3_000_000, At: t0})
	e.save(teen, online.Entry{Kind: "series", TMDBID: 1396, Season: 1, Episode: 1, PositionMs: 99, DurationMs: 100, NextSeason: 1, NextEpisode: 2, At: t0.Add(time.Minute)})
	e.save(kid, online.Entry{Kind: "movie", TMDBID: 7, PositionMs: 5, DurationMs: 100})

	body := `{"kind":"series","tmdbId":1396,"uids":["uid-mama","uid-teen","uid-kid"]}`
	w := e.call("family.of", nil, body) // the core asks for no profile
	var a addonkit.FamilyOfAnswer
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &a) != nil || len(a.Places) != 2 {
		t.Fatalf("family.of %d %s", w.Code, w.Body)
	}
	byUID := map[string]addonkit.FamilyPlace{}
	for _, p := range a.Places {
		byUID[p.UID] = p
	}
	if m := byUID["uid-mama"]; m.Season != 1 || m.Episode != 2 || m.PositionMs != 43_000 || m.DurationMs != 3_000_000 || m.Finished || m.Next || !m.UpdatedAt.Equal(t0) {
		t.Fatalf("mama %+v", m)
	}
	if p := byUID["uid-teen"]; p.Season != 1 || p.Episode != 2 || p.PositionMs != 0 || !p.Next || p.Finished {
		t.Fatalf("teen %+v", p)
	}

	// a row the Family's watching carried to a profile is not read
	if _, err := e.db.Exec(`UPDATE online_progress SET via_family='uid-family' WHERE user_uid='uid-mama'`); err != nil {
		t.Fatal(err)
	}
	if w := e.call("family.of", nil, body); !strings.Contains(w.Body.String(), `"uid-teen"`) || strings.Contains(w.Body.String(), `"uid-mama"`) {
		t.Fatalf("fanned %s", w.Body)
	}
	// none: {"places":[]}, never null; off: none too
	none := `{"kind":"movie","tmdbId":99,"uids":["uid-mama"]}`
	if w := e.call("family.of", nil, none); w.Code != 200 || strings.TrimSpace(w.Body.String()) != `{"places":[]}` {
		t.Fatalf("none %d %s", w.Code, w.Body)
	}
	off := newFamilyHookEnv(t, func(d *Deps) { d.Available = func() bool { return false } })
	off.save(mama, online.Entry{Kind: "series", TMDBID: 1396, Season: 1, Episode: 2, PositionMs: 43_000, DurationMs: 3_000_000})
	if w := off.call("family.of", nil, body); w.Code != 200 || strings.TrimSpace(w.Body.String()) != `{"places":[]}` {
		t.Fatalf("off %d %s", w.Code, w.Body)
	}
	// a body that is not the hook's is a failure
	for _, bad := range []string{`{"kind":"album","tmdbId":1,"uids":[]}`, `{"kind":"movie","tmdbId":0,"uids":[]}`, `[]`} {
		if w := e.call("family.of", nil, bad); w.Code < 500 {
			t.Fatalf("%s: %d", bad, w.Code)
		}
	}
}

// family.adopt acts for the header's profile: none is a failure (the hook
// mux has no 400), a kid's is refused (409 with the reason).
func TestFamilyAdoptHookNeedsUser(t *testing.T) {
	e := newFamilyHookEnv(t)
	e.save(mama, online.Entry{Kind: "series", TMDBID: 1396, Season: 1, Episode: 2, PositionMs: 43_000, DurationMs: 3_000_000})
	body := `{"kind":"series","tmdbId":1396,"fromUid":"uid-mama","season":1,"episode":2}`
	if w := e.adopt(nil, body); w.Code != 500 {
		t.Fatalf("no header: %d %s", w.Code, w.Body)
	}
	if w := e.adopt(&kid, body); w.Code != 409 || errText(w) != "Недоступно в детском профиле" {
		t.Fatalf("kid: %d %s", w.Code, w.Body)
	}
	en := kid
	en.Lang = "en"
	if w := e.adopt(&en, body); w.Code != 409 || errText(w) != "Not available in a kid profile" {
		t.Fatalf("kid en: %d %s", w.Code, w.Body)
	}
	if e.rows("uid-kid") != 0 {
		t.Fatal("a kid took a place")
	}
	// off: refused with its reason, nothing taken
	off := newFamilyHookEnv(t, func(d *Deps) { d.Available = func() bool { return false } })
	off.save(mama, online.Entry{Kind: "series", TMDBID: 1396, Season: 1, Episode: 2, PositionMs: 43_000, DurationMs: 3_000_000})
	if w := off.adopt(&teen, body); w.Code != 409 || off.rows("uid-teen") != 0 {
		t.Fatalf("off: %d %s", w.Code, w.Body)
	}
	// a body that is not the hook's
	for _, bad := range []string{`{"kind":"album","tmdbId":1}`, `{"kind":"movie","tmdbId":0}`, `{"kind":"movie","tmdbId":1396}`,
		`{"kind":"movie","tmdbId":1396,"positionSec":-1,"ref":"x"}`, `[]`} {
		if w := e.adopt(&teen, bad); w.Code != 500 {
			t.Fatalf("%s: %d %s", bad, w.Code, w.Body)
		}
	}
}

// A place of another profile is the adopter's own record afterwards, in the
// source, voice and quality it was made in.
func TestFamilyAdoptHookFromProfile(t *testing.T) {
	e := newFamilyHookEnv(t)
	e.save(mama, online.Entry{Kind: "series", TMDBID: 1396, Season: 1, Episode: 2, PositionMs: 43_000, DurationMs: 3_000_000,
		Source: "beta", Voice: "Дубляж", Quality: "1080p", Title: "Сериал", Rating: "12+", Year: 2020})
	body := `{"kind":"series","tmdbId":1396,"fromUid":"uid-mama","season":1,"episode":2}`
	if w := e.adopt(&teen, body); w.Code != 204 {
		t.Fatalf("adopt %d %s", w.Code, w.Body)
	}
	got, last, err := (&online.ProgressStore{DB: e.db.DB}).Get(context.Background(), teen, "series", 1396)
	if err != nil || len(got) != 1 || got[0].PositionMs != 43_000 || got[0].Season != 1 || got[0].Episode != 2 ||
		last.Source != "beta" || last.Voice != "Дубляж" || last.Quality != "1080p" {
		t.Fatalf("teen %+v %+v %v", got, last, err)
	}
	// «Продолжить» of the adopter has it
	if cs := e.cards(&teen); len(cs) != 1 || cs[0].Key != "series:1396" || cs[0].ResumeSec != 43 {
		t.Fatalf("cards %+v", cs)
	}
	// a place that moved since the server asked is not the one it named
	e2 := newFamilyHookEnv(t)
	e2.save(mama, online.Entry{Kind: "series", TMDBID: 1396, Season: 1, Episode: 3, PositionMs: 1_000, DurationMs: 3_000_000})
	if w := e2.adopt(&teen, body); w.Code != 409 || e2.rows("uid-teen") != 0 {
		t.Fatalf("moved: %d %s", w.Code, w.Body)
	}
	// nothing to continue from
	if w := e2.adopt(&teen, `{"kind":"series","tmdbId":1396,"fromUid":"uid-nobody","season":1,"episode":3}`); w.Code != 409 || e2.rows("uid-teen") != 0 {
		t.Fatalf("no place: %d %s", w.Code, w.Body)
	}
}

// The title is checked against the adopter's limit: over it (or unrated for a
// limited profile) is refused with the gate's reason, in the profile's language.
func TestFamilyAdoptRatingGate(t *testing.T) {
	e := newFamilyHookEnv(t)
	e.save(mama, online.Entry{Kind: "movie", TMDBID: 438631, PositionMs: 5_000, DurationMs: 6_000_000, Title: "Фильм", Rating: "18+"})
	e.save(mama, online.Entry{Kind: "movie", TMDBID: 13, PositionMs: 5_000, DurationMs: 6_000_000, Title: "Фильм", Rating: ""})
	for _, id := range []string{"438631", "13"} {
		w := e.adopt(&teen, `{"kind":"movie","tmdbId":`+id+`,"fromUid":"uid-mama"}`)
		if w.Code != 409 || errText(w) != "Недоступно для этого профиля" {
			t.Fatalf("%s: %d %s", id, w.Code, w.Body)
		}
	}
	if e.rows("uid-teen") != 0 {
		t.Fatal("taken over the limit")
	}
	// the same through a TV's ref
	ref := e.playRef("movie", 438631, 0, 0, "")
	if w := e.adopt(&teen, `{"kind":"movie","tmdbId":438631,"positionSec":30,"ref":"`+ref+`"}`); w.Code != 409 || e.rows("uid-teen") != 0 {
		t.Fatalf("ref: %d %s", w.Code, w.Body)
	}
	// an adult without a limit may
	if w := e.adopt(&mama, `{"kind":"movie","tmdbId":438631,"positionSec":30,"ref":"`+ref+`"}`); w.Code != 204 {
		t.Fatalf("unlimited: %d %s", w.Code, w.Body)
	}
	// a title the gate does not know
	if w := e.adopt(&teen, `{"kind":"movie","tmdbId":777,"fromUid":"uid-mama"}`); w.Code != 409 {
		t.Fatalf("unknown: %d %s", w.Code, w.Body)
	}
}

// The play-ref x/app/run gave one profile and a position are what another
// takes over: its source and voice, the quality of the ref, the position.
func TestFamilyAdoptHookWithAppRef(t *testing.T) {
	e := newFamilyHookEnv(t)
	ref := e.playRef("series", 1396, 1, 2, "720p")
	body := `{"kind":"series","tmdbId":1396,"season":1,"episode":2,"positionSec":61,"ref":"` + ref + `"}`
	if w := e.adopt(&teen, body); w.Code != 204 {
		t.Fatalf("adopt %d %s", w.Code, w.Body)
	}
	got, last, err := (&online.ProgressStore{DB: e.db.DB}).Get(context.Background(), teen, "series", 1396)
	if err != nil || len(got) != 1 {
		t.Fatalf("%+v %v", got, err)
	}
	g := got[0]
	if g.Season != 1 || g.Episode != 2 || g.PositionMs != 61_000 || g.Source != "beta" || g.Voice != "Дубляж" || g.Quality != "720p" || g.Finished {
		t.Fatalf("entry %+v", g)
	}
	if last.Source != "beta" || last.Voice != "Дубляж" || last.Quality != "720p" {
		t.Fatalf("last %+v", last)
	}
	// fractions of a second are kept to the millisecond
	e.adopt(&teen, `{"kind":"series","tmdbId":1396,"season":1,"episode":2,"positionSec":61.5,"ref":"`+ref+`"}`)
	if got, _, _ := (&online.ProgressStore{DB: e.db.DB}).Get(context.Background(), teen, "series", 1396); got[0].PositionMs != 61_500 {
		t.Fatalf("fraction %+v", got)
	}
	// nobody else's rows were written
	if e.rows("uid-mama") != 0 {
		t.Fatal("the sender's row appeared")
	}
}

// A ref that is not a play-ref of this title is refused with «Неверная
// ссылка»: not base64, a level's ref, a forged signed ref, a ref of another
// title, and the bare signed ref (the one format is the play-ref).
func TestFamilyAdoptHookBadRef(t *testing.T) {
	e := newFamilyHookEnv(t)
	signed := e.refs.Mint("/lite/beta?s=1&t=1", online.RefContext{Kind: "series", TMDBID: 1396, Season: 1, Episode: 2, Source: "beta", File: 1, ID: "x"})
	other := e.refs.Mint("/lite/beta?s=1&t=1", online.RefContext{Kind: "series", TMDBID: 14, Season: 1, Episode: 2, Source: "beta", File: 1, ID: "x"})
	for name, ref := range map[string]string{
		"not base64":    "!!",
		"a level":       online.PlayRef{K: online.RefBrowse, R: signed}.Encode(),
		"a file level":  online.PlayRef{K: online.RefFile, R: signed, Qs: []string{"720p", "1080p"}}.Encode(),
		"forged":        online.PlayRef{K: online.RefPlay, R: "forged.ref"}.Encode(),
		"another title": online.PlayRef{K: online.RefPlay, R: other}.Encode(),
		"bare signed":   signed,
	} {
		body, _ := json.Marshal(map[string]any{"kind": "series", "tmdbId": 1396, "season": 1, "episode": 2, "positionSec": 5, "ref": ref})
		if w := e.adopt(&teen, string(body)); w.Code != 409 || errText(w) != "Неверная ссылка" {
			t.Errorf("%s: %d %s", name, w.Code, w.Body)
		}
	}
	if e.rows("uid-teen") != 0 {
		t.Fatal("a bad ref took a place")
	}
}

func TestFamilyRecentHookFiltersRating(t *testing.T) {
	e := newFamilyHookEnv(t)
	snap := func(id int, kind, rating string, season, episode int, at time.Time) online.Entry {
		return online.Entry{Kind: kind, TMDBID: id, Season: season, Episode: episode, PositionMs: 600_500, DurationMs: 2_400_000,
			Title: "Тайтл", Rating: rating, Year: 2020, At: at}
	}
	e.save(mama, snap(11, "movie", "12+", 0, 0, t0.Add(4*time.Minute)))
	e.save(mama, snap(12, "movie", "18+", 0, 0, t0.Add(3*time.Minute)))
	e.save(mama, snap(13, "movie", "", 0, 0, t0.Add(2*time.Minute)))
	e.save(mama, snap(14, "series", "12+", 1, 2, t0.Add(time.Minute)))
	e.save(mama, online.Entry{Kind: "movie", TMDBID: 15, PositionMs: 1000, DurationMs: 6_000_000, At: t0}) // no snapshot
	e.save(mama, snap(16, "movie", "12+", 0, 0, t0.Add(-48*time.Hour)))                                    // before since
	e.save(kid, snap(17, "movie", "6+", 0, 0, t0))                                                         // not asked
	body := `{"uids":["uid-mama"],"since":"` + t0.Add(-time.Hour).Format(time.RFC3339) + `"}`
	keys := func(u *addonkit.User) []string {
		t.Helper()
		w := e.call("family.recent", u, body)
		var a addonkit.ContinueAnswer
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &a) != nil || a.Cards == nil {
			t.Fatalf("family.recent %d %s", w.Code, w.Body)
		}
		var out []string
		for _, c := range a.Cards {
			if c.UID != "uid-mama" {
				t.Fatalf("card %+v", c)
			}
			out = append(out, c.Key)
		}
		return out
	}
	// the limited viewer: its limit applies (unrated is left out too)
	if got := strings.Join(keys(&teen), " "); got != "movie:11 series:14" {
		t.Fatalf("teen: %s", got)
	}
	// an unlimited viewer (the Family, an adult): all with a snapshot, newest first
	if got := strings.Join(keys(&mama), " "); got != "movie:11 movie:12 movie:13 series:14" {
		t.Fatalf("mama: %s", got)
	}
	if got := keys(&kid); len(got) != 0 {
		t.Fatalf("kid: %v", got)
	}
	if got := keys(nil); len(got) != 0 {
		t.Fatalf("no viewer: %v", got)
	}
	// a card as home.continue draws it, for the profile it is for
	w := e.call("family.recent", &mama, body)
	var a addonkit.ContinueAnswer
	json.Unmarshal(w.Body.Bytes(), &a)
	var s addonkit.ContinueCard
	for _, c := range a.Cards {
		if c.Key == "series:14" {
			s = c
		}
	}
	if s.Kind != "series" || s.TMDBID != 14 || s.Title != "Тайтл" || s.Subtitle != "Сезон 1, серия 2" || s.Season != 1 || s.Episode != 2 ||
		s.ResumeSec != 600.5 || s.Rating != "12+" || s.UID != "uid-mama" || !s.UpdatedAt.Equal(t0.Add(time.Minute)) ||
		s.Href != "/addons/online/play/series/14?s=1&e=2&t=600" {
		t.Fatalf("card %+v", s)
	}
	// rows the Family's watching carried to the profile are not cards
	if _, err := e.db.Exec(`UPDATE online_progress SET via_family='uid-family' WHERE user_uid='uid-mama' AND tmdb_id=11`); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(keys(&mama), " "); got != "movie:12 movie:13 series:14" {
		t.Fatalf("fanned: %s", got)
	}
	// off: none
	off := newFamilyHookEnv(t, func(d *Deps) { d.Available = func() bool { return false } })
	off.save(mama, snap(11, "movie", "12+", 0, 0, t0))
	if w := off.call("family.recent", &mama, body); w.Code != 200 || strings.TrimSpace(w.Body.String()) != `{"cards":[]}` {
		t.Fatalf("off %d %s", w.Code, w.Body)
	}
}

// The three hooks are answered (the manifest declares them: the root
// package's TestManifestHooksAreServed).
func TestFamilyHooksAreRegistered(t *testing.T) {
	e := newFamilyHookEnv(t)
	for _, n := range []string{"family.of", "family.adopt", "family.recent"} {
		found := false
		for _, h := range Names {
			found = found || h == n
		}
		if !found {
			t.Errorf("%s is not in Names", n)
		}
		if w := e.call(n, nil, `{}`); w.Code == 404 {
			t.Errorf("%s: not served", n)
		}
	}
}
