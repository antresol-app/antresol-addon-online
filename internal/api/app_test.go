package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/antresol-app/antresol-addon-online/internal/corecopy/metadata/tmdb"
	"github.com/antresol-app/antresol-addon-online/internal/coretest"
	"github.com/antresol-app/antresol-addon-online/internal/online"
	"github.com/antresol-app/antresol/addonkit"
)

// --- the fakes ---

const app = "/api/addons/online/x/app"

// episode is a Lampac episode of beta: qualities by name ("" url: none).
func episode(s, e int, name string, qualities map[string]string, extra string) string {
	q, _ := json.Marshal(qualities)
	return `{"method":"play","url":"http://cdn.example/v720/index.m3u8","quality":` + string(q) +
		`,"headers":{"Referer":"https://player.example/"},"s":` + itoa(s) + `,"e":` + itoa(e) + `,"name":"` + name + `"` + extra + `}`
}

func itoa(n int) string { b, _ := json.Marshal(n); return string(b) }

var (
	q1080and720 = map[string]string{"1080p": "http://cdn.example/v/master.m3u8", "720p": "http://cdn.example/v720/index.m3u8"}
	q720        = map[string]string{"720p": "http://cdn.example/v720/index.m3u8"}
)

const betaVoices = `[{"method":"link","url":"http://lampac.test:9118/lite/beta?rjson=True%s&t=1","active":%a,"name":"Дубляж"},` +
	`{"method":"link","url":"http://lampac.test:9118/lite/beta?rjson=True%s&t=2","active":%b,"name":"Многоголосый"}]`

// seriesLampac makes the play fake's Lampac serve a series: source beta
// (seasons with two voice-overs, season 1 with three episodes, the third
// DASH only) and source delta, which fails.
func seriesLampac(f *playFake, hideFirst *atomic.Bool) {
	h := func(w http.ResponseWriter, r *http.Request) bool {
		q := r.URL.Query()
		// a level's voice links keep its season
		voices := func(t string) string {
			a, b := "true", "false"
			if t == "2" {
				a, b = "false", "true"
			}
			season := ""
			if s := q.Get("s"); s != "" {
				season = "&s=" + s
			}
			return strings.NewReplacer("%a", a, "%b", b, "%s", season).Replace(betaVoices)
		}
		switch r.URL.Path {
		case "/lite/events":
			if q.Get("id") == "2" { // the film whose source offers titles to pick from
				w.Write([]byte(`[{"name":"gamma","url":"http://lampac.test:9118/lite/gamma","show":true,"balanser":"gamma"}]`))
				return true
			}
			if q.Get("serial") != "1" {
				return false
			}
			w.Write([]byte(`[{"name":"beta - 720p","url":"http://lampac.test:9118/lite/beta","show":true,"balanser":"beta"},` +
				`{"name":"delta","url":"http://lampac.test:9118/lite/delta","show":true,"balanser":"delta"}]`))
		case "/lite/gamma":
			if h := q.Get("href"); h != "" {
				w.Write([]byte(`{"type":"movie","data":[{"method":"play","translate":"Дубляж","url":"http://cdn.example/v720/index.m3u8",` +
					`"quality":{"720p":"http://cdn.example/v720/index.m3u8"},"headers":{"Referer":"https://player.example/"}}]}`))
				return true
			}
			w.Write([]byte(`{"type":"similar","data":[` +
				`{"method":"link","url":"http://lampac.test:9118/lite/gamma?href=a","title":"Фильм A","year":2021,"details":"драма"},` +
				`{"method":"link","url":"http://lampac.test:9118/lite/gamma?href=b","title":"Фильм B","year":2020}]}`))
		case "/lite/delta":
			w.WriteHeader(503)
		case "/lite/beta":
			t := q.Get("t")
			switch q.Get("s") {
			case "":
				w.Write([]byte(`{"type":"season","voice":` + voices(t) + `,"data":[` +
					`{"method":"link","id":1,"url":"http://lampac.test:9118/lite/beta?rjson=False&s=1&t=` + t + `","name":"1 сезон"},` +
					`{"method":"link","id":2,"url":"http://lampac.test:9118/lite/beta?rjson=False&s=2&t=` + t + `","name":"2 сезон"}]}`))
			case "1":
				sub := `,"subtitles":[{"label":"Русские","url":"http://cdn.example/ru.srt"},{"label":"English","url":"http://cdn.example/en.srt"}]`
				eps := episode(1, 1, "Серия 1", q1080and720, sub) + "," + episode(1, 2, "Пилот", q720, "") + "," +
					`{"method":"play","url":"http://cdn.example/v.mpd","quality":{"1080p":"http://cdn.example/v.mpd"},"s":1,"e":3,"name":"Серия 3"}`
				if t == "2" {
					eps = episode(1, 1, "Серия 1", q720, "")
				}
				if hideFirst.Load() { // a source that dropped the first episode
					eps = episode(1, 2, "Пилот", q720, "")
				}
				w.Write([]byte(`{"type":"episode","voice":` + voices(t) + `,"data":[` + eps + `]}`))
			case "2":
				w.Write([]byte(`{"type":"episode","voice":` + voices(t) + `,"data":[` + episode(2, 1, "Серия 1", q720, "") + `]}`))
			default:
				w.WriteHeader(404)
			}
		default:
			return false
		}
		return true
	}
	f.extra.Store(&h)
	f.svc.Titles = func(ctx context.Context, kind string, id int) (online.TitleCtx, error) {
		if id == 1396 {
			return online.TitleCtx{Title: "Бета", Rating: "12+", Year: 2020, Serial: kind == "series"}, nil
		}
		return fakeTitles(ctx, kind, id)
	}
}

// appEnv is the app routes over the play fake (a film with three files
// under source alpha; the series 1396 under beta).
type appEnv struct {
	*env
	f *playFake
	// hideFirst makes beta drop the first episode of season 1
	hideFirst atomic.Bool
}

func newAppEnv(t *testing.T, opts ...envOpt) *appEnv {
	t.Helper()
	f := newPlayFake(t)
	e := &appEnv{f: f}
	seriesLampac(f, &e.hideFirst)
	e.env = newEnv(t, f.svc, opts...)
	return e
}

type appStepAnswer struct {
	Title string
	Rows  []struct {
		Ref, Label, Detail string
		Badges             []string
		Current, Final     bool
	}
	Note, Empty string
}

func (e *appEnv) get(path string, u *addonkit.User) *httptest.ResponseRecorder {
	return e.do("GET", app+path, "", u)
}

func (e *appEnv) post(path, body string, u *addonkit.User) *httptest.ResponseRecorder {
	return e.do("POST", app+path, body, u)
}

// step posts a step and decodes it.
func (e *appEnv) step(t *testing.T, body string) appStepAnswer {
	t.Helper()
	w := e.post("/step", body, admin)
	var s appStepAnswer
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &s) != nil {
		t.Fatalf("step %s: %d %s", body, w.Code, w.Body)
	}
	return s
}

func call(kind string, id int, ref, extra string) string {
	b, _ := json.Marshal(ref)
	r := `"ref":` + string(b)
	if ref == "" {
		r = `"ref":""`
	}
	return `{"way":"watch","kind":"` + kind + `","tmdbId":` + itoa(id) + `,` + r + extra + `}`
}

func labels(s appStepAnswer) string {
	var out []string
	for _, r := range s.Rows {
		out = append(out, r.Label)
	}
	return strings.Join(out, "|")
}

type runAnswer struct {
	Pick bool
	Play *struct {
		Mode, Kind, URL, Session string
		Ref                      string
		StartSec                 float64
		Quality                  struct {
			Options []string
			Current string
		}
		Progress struct {
			Path  string
			Every int
		}
		Subtitles []struct{ URL string }
	}
}

func (e *appEnv) run(t *testing.T, body string, u *addonkit.User) (runAnswer, *httptest.ResponseRecorder) {
	t.Helper()
	w := e.post("/run", body, u)
	var a runAnswer
	if w.Code == 200 {
		if err := json.Unmarshal(w.Body.Bytes(), &a); err != nil {
			t.Fatal(err)
		}
	}
	return a, w
}

// --- the description and who may ask ---

func TestApp_Info(t *testing.T) {
	e := newAppEnv(t, func(d *Deps) { d.Search = &fakeSearch{} })
	w := e.get("", mama)
	const want = `{"v":1,"ways":[{"id":"watch","label":"Онлайн","icon":"globe","role":"watch","kinds":["movie","series"],"scope":"any","episodes":true}],` +
		`"search":{"label":"Найти и смотреть"}}`
	if w.Code != 200 || strings.TrimSpace(w.Body.String()) != want {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	en := e.get("", &addonkit.User{ID: 3, UID: "uid-mama", Name: "Mama", Lang: "en"})
	if !strings.Contains(en.Body.String(), `"label":"Online"`) || !strings.Contains(en.Body.String(), `"label":"Find and Watch"`) {
		t.Fatalf("en: %s", en.Body)
	}
	// without a TMDB the way has no search
	if w := newAppEnv(t).get("", mama); w.Code != 200 || strings.Contains(w.Body.String(), "search") {
		t.Fatalf("no search: %d %s", w.Code, w.Body)
	}
}

// While «Смотреть онлайн» is off or has no Lampac every app route is 404:
// the app shows nothing.
func TestApp_NotOffered(t *testing.T) {
	routes := [][3]string{
		{"GET", app, ""},
		{"GET", app + "/search?q=x", ""},
		{"POST", app + "/step", call("movie", 438631, "", "")},
		{"POST", app + "/run", call("movie", 438631, "", `,"quick":true`)},
		{"PUT", app + "/progress", `{"way":"watch","session":"x","kind":"movie","tmdbId":438631,"positionMs":1,"durationMs":10}`},
		{"DELETE", app + "/play/x", ""},
		{"GET", app + "/state", ""},
		{"GET", app + "/own?kind=movie&tmdbId=438631", ""},
		{"POST", app + "/own", `{"kind":"movie","tmdbId":438631}`},
	}
	f := newPlayFake(t)
	e := newEnv(t, f.svc, func(d *Deps) { d.Search = &fakeSearch{} })
	for _, rt := range routes {
		// a session that is not there is a 404 with its own words, not the missing route's
		if w := e.do(rt[0], rt[1], rt[2], mama); w.Code == 404 && errOf(w) != "Сеанс не найден" {
			t.Fatalf("on: %s %s is 404: %s", rt[0], rt[1], w.Body)
		}
	}
	e.enabled.Store(false)
	for _, rt := range routes {
		if w := e.do(rt[0], rt[1], rt[2], mama); w.Code != 404 {
			t.Errorf("off: %s %s: %d %s", rt[0], rt[1], w.Code, w.Body)
		}
	}
	none := newEnv(t, nil, func(d *Deps) { d.Search = &fakeSearch{} })
	for _, rt := range routes {
		if w := none.do(rt[0], rt[1], rt[2], mama); w.Code != 404 {
			t.Errorf("no Lampac: %s %s: %d %s", rt[0], rt[1], w.Code, w.Body)
		}
	}
	if f.cdn.Load() != 0 {
		t.Fatal("an off addon reached the source")
	}
}

func TestApp_KidRefused(t *testing.T) {
	e := newAppEnv(t, func(d *Deps) { d.Search = &fakeSearch{} })
	for _, rt := range [][3]string{
		{"GET", app, ""},
		{"GET", app + "/search?q=x", ""},
		{"POST", app + "/step", call("movie", 438631, "", "")},
		{"POST", app + "/run", call("movie", 438631, "", `,"quick":true`)},
		{"PUT", app + "/progress", `{"way":"watch","session":"x","kind":"movie","tmdbId":438631,"positionMs":1,"durationMs":10}`},
		{"DELETE", app + "/play/x", ""},
		{"GET", app + "/state", ""},
		{"GET", app + "/own?kind=movie&tmdbId=438631", ""},
		{"POST", app + "/own", `{"kind":"movie","tmdbId":438631}`},
	} {
		for name, u := range map[string]*addonkit.User{"kid": kid, "no header": nil} {
			w := e.do(rt[0], rt[1], rt[2], u)
			if w.Code != 403 || errOf(w) != "Недоступно в детском профиле" {
				t.Errorf("%s %s %s: %d %s", name, rt[0], rt[1], w.Code, w.Body)
			}
		}
	}
	if e.f.cdn.Load() != 0 {
		t.Fatal("a kid reached the source")
	}
}

// --- the search ---

type fakeSearch struct {
	err    error
	movies []tmdb.Result
	shows  []tmdb.Result
	langs  []string
}

func (s *fakeSearch) SearchMovie(ctx context.Context, q string, _ int) ([]tmdb.Result, error) {
	s.langs = append(s.langs, tmdb.ContextLanguage(ctx))
	if s.err != nil {
		return nil, s.err
	}
	if s.movies != nil {
		return s.movies, nil
	}
	return []tmdb.Result{
		{ID: 603, Title: "Матрица", Year: 1999, Overview: "Хакер", Poster: "/m.jpg"},
		{ID: 666, Title: "Для взрослых", Adult: true},
	}, nil
}

func (s *fakeSearch) SearchTV(_ context.Context, q string, _ int) ([]tmdb.Result, error) {
	if s.err != nil {
		return nil, s.err
	}
	if s.shows != nil {
		return s.shows, nil
	}
	return []tmdb.Result{{ID: 1396, Title: "Бета"}}, nil
}

func (s *fakeSearch) ImageURL(size, p string) string { return "https://img.example/" + size + p }

// lib answers the library lookup of the search: tmdb id 603 is item 77.
// asked are its questions, by kind.
type lib struct {
	online.LibraryLookup
	asked *[]string
}

func (l lib) ItemIDsByTMDB(_ context.Context, kind string, ids []int64) (map[int64]int64, error) {
	*l.asked = append(*l.asked, kind)
	if kind == "movie" && slices.Contains(ids, 603) {
		return map[int64]int64{603: 77}, nil
	}
	return nil, errors.New("core away")
}

// A profile with a rating limit does not find a title above it, or one whose
// rating is not known; the others find them all.
func TestApp_SearchHonoursRating(t *testing.T) {
	fs := &fakeSearch{movies: []tmdb.Result{{ID: 1, Title: "18+"}, {ID: 2, Title: "Без рейтинга"}, {ID: 438631, Title: "12+"}, {ID: 555, Title: "Нет в TMDB"}},
		shows: []tmdb.Result{{ID: 1396, Title: "Бета"}, {ID: 1, Title: "Сериал 18+"}}}
	var asked []string
	e := newAppEnv(t, func(d *Deps) {
		d.Search = fs
		d.Progress.Lib = lib{asked: &asked}
	})
	found := func(u *addonkit.User) string {
		w := e.get("/search?q=x", u)
		var a struct {
			Titles []struct {
				Kind   string
				TMDBID int
			}
		}
		if err := json.Unmarshal(w.Body.Bytes(), &a); err != nil || w.Code != 200 {
			t.Fatalf("%d %s", w.Code, w.Body)
		}
		var out []string
		for _, x := range a.Titles {
			out = append(out, x.Kind+itoa(x.TMDBID))
		}
		return strings.Join(out, " ")
	}
	if got := found(teen); got != "series1396 movie438631" {
		t.Errorf("limited: %s", got)
	}
	if got := found(mama); got != "movie1 series1396 movie2 series1 movie438631 movie555" {
		t.Errorf("no limit: %s", got)
	}
	// the library: one question per kind and search, however many titles
	if slices.Sort(asked); !slices.Equal(asked, []string{"movie", "movie", "series", "series"}) {
		t.Errorf("library asked %v", asked)
	}
}

func TestApp_Search(t *testing.T) {
	fs := &fakeSearch{}
	var asked []string
	e := newAppEnv(t, func(d *Deps) {
		d.Search = fs
		d.Progress.Lib = lib{asked: &asked}
	})
	w := e.get("/search?q=matrix", &addonkit.User{ID: 3, UID: "uid-mama", Name: "Mama", Lang: "en"})
	const want = `{"titles":[` +
		`{"kind":"movie","tmdbId":603,"title":"Матрица","year":1999,"poster":"https://img.example/w342/m.jpg","overview":"Хакер","inLibrary":true,"libraryItemId":77},` +
		`{"kind":"series","tmdbId":1396,"title":"Бета","inLibrary":false}]}`
	if w.Code != 200 || strings.TrimSpace(w.Body.String()) != want {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if len(fs.langs) != 1 || fs.langs[0] != "en-US" {
		t.Fatalf("TMDB asked in %v", fs.langs)
	}
	// nothing typed: nothing asked, an empty list
	n := len(fs.langs)
	if w := e.get("/search?q=%20", mama); w.Code != 200 || strings.TrimSpace(w.Body.String()) != `{"titles":[]}` || len(fs.langs) != n {
		t.Fatalf("empty: %d %s", w.Code, w.Body)
	}
	// one list failing still gives the other; both failing is an error
	fs.err = nil
	fs.shows = []tmdb.Result{}
	if w := e.get("/search?q=matrix", mama); w.Code != 200 || strings.Contains(w.Body.String(), `"series"`) {
		t.Fatalf("movies only: %d %s", w.Code, w.Body)
	}
	fs.err = errors.New("tmdb down")
	if w := e.get("/search?q=matrix", mama); w.Code != 500 || errOf(w) != "Внутренняя ошибка сервера" {
		t.Fatalf("both failed: %d %s", w.Code, w.Body)
	}
	// without a TMDB there is no search
	if w := newAppEnv(t).get("/search?q=matrix", mama); w.Code != 404 {
		t.Fatalf("no search: %d", w.Code)
	}
}

// --- a film ---

// The film: source → voice-over (a file each) → quality → play.
func TestApp_Step_Film(t *testing.T) {
	e := newAppEnv(t)
	src := e.step(t, call("movie", 438631, "", ""))
	if src.Title != "Источник" || len(src.Rows) != 1 || src.Rows[0].Label != "alpha" || src.Rows[0].Final || src.Rows[0].Current || src.Empty == "" {
		t.Fatalf("sources: %+v", src)
	}
	// the row says what the source offers: its voice-overs (the DASH-only file
	// is not one), its best quality and its subtitles
	if r := src.Rows[0]; r.Detail != "Дубляж, Многоголосый" || strings.Join(r.Badges, "|") != "1080p|Субтитры: RU" {
		t.Fatalf("the source's offer: %+v", r)
	}
	files := e.step(t, call("movie", 438631, src.Rows[0].Ref, ""))
	// the DASH-only file is not offered; the call entry has no qualities named
	if files.Title != "Озвучка" || labels(files) != "Дубляж|Многоголосый" {
		t.Fatalf("files: %+v", files)
	}
	dub, multi := files.Rows[0], files.Rows[1]
	if dub.Detail != "1080p · 720p" || dub.Final || len(dub.Badges) != 1 || !strings.HasPrefix(dub.Badges[0], "Субтитры") || !multi.Final || multi.Detail != "" {
		t.Fatalf("rows: %+v %+v", dub, multi)
	}
	quality := e.step(t, call("movie", 438631, dub.Ref, ""))
	if quality.Title != "Качество" || labels(quality) != "1080p|720p" || !quality.Rows[0].Final || !quality.Rows[1].Final {
		t.Fatalf("qualities: %+v", quality)
	}
	// a quality is played; the answer is the play of the web with the app's extras
	a, w := e.run(t, call("movie", 438631, quality.Rows[1].Ref, `,"startSec":12`), admin)
	if w.Code != 200 || a.Play == nil || a.Play.Mode != "online" || a.Play.Kind != "hls" || a.Play.Quality.Current != "720p" ||
		strings.Join(a.Play.Quality.Options, ",") != "1080p,720p" || a.Play.StartSec != 12 || a.Play.Session == "" ||
		!strings.HasPrefix(a.Play.URL, StreamBase+a.Play.Session+"/") || a.Play.Progress.Path != "x/app/progress" || a.Play.Progress.Every != 10 {
		t.Fatalf("run: %d %s", w.Code, w.Body)
	}
	pl := e.do("GET", a.Play.URL, "", admin)
	if pl.Code != 200 || !strings.Contains(pl.Body.String(), "#EXTINF") {
		t.Fatalf("playlist: %d %s", pl.Code, pl.Body)
	}
	// a file with one quality plays from its own row
	b, w := e.run(t, call("movie", 438631, multi.Ref, ""), admin)
	if w.Code != 200 || b.Play == nil || b.Play.Kind != "mp4" || b.Play.StartSec != 0 {
		t.Fatalf("single quality: %d %s", w.Code, w.Body)
	}
}

// The last choices of the title mark the rows (and the voice-over the
// preselected one).
func TestApp_Step_MarksLastChoices(t *testing.T) {
	e := newAppEnv(t)
	src := e.step(t, call("movie", 438631, "", ""))
	a, w := e.run(t, call("movie", 438631, e.step(t, call("movie", 438631, e.step(t, call("movie", 438631, src.Rows[0].Ref, "")).Rows[0].Ref, "")).Rows[0].Ref, ""), admin)
	if w.Code != 200 {
		t.Fatalf("run: %d %s", w.Code, w.Body)
	}
	e.putApp(t, admin, a.Play.Session, `"positionMs":10000,"durationMs":100000`)
	src = e.step(t, call("movie", 438631, "", ""))
	if !src.Rows[0].Current {
		t.Fatalf("source not marked: %+v", src)
	}
	files := e.step(t, call("movie", 438631, src.Rows[0].Ref, ""))
	if !files.Rows[0].Current || files.Rows[1].Current {
		t.Fatalf("voice not marked: %+v", files)
	}
	quality := e.step(t, call("movie", 438631, files.Rows[0].Ref, ""))
	if !quality.Rows[0].Current || quality.Rows[1].Current { // the default, 1080p, was played
		t.Fatalf("quality not marked: %+v", quality)
	}
}

// putApp sends a position of session as u.
func (e *appEnv) putApp(t *testing.T, u *addonkit.User, session, fields string) *httptest.ResponseRecorder {
	t.Helper()
	body := `{"way":"watch","session":"` + session + `","kind":"movie","tmdbId":438631,` + fields + `}`
	w := e.do("PUT", app+"/progress", body, u)
	if w.Code != 204 {
		t.Fatalf("progress: %d %s", w.Code, w.Body)
	}
	return w
}

func (e *appEnv) saved(t *testing.T, u *addonkit.User, kind string, id int) struct {
	Entries []online.Entry
	Last    *online.Last
} {
	t.Helper()
	w := e.do("GET", "/api/addons/online/x/progress?kind="+kind+"&tmdbId="+itoa(id), "", u)
	var out struct {
		Entries []online.Entry
		Last    *online.Last
	}
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &out) != nil {
		t.Fatalf("progress read: %d %s", w.Code, w.Body)
	}
	return out
}

// --- a series ---

// The series: source → voice-over → season → episode → quality.
func TestApp_Step_Series(t *testing.T) {
	e := newAppEnv(t)
	src := e.step(t, call("series", 1396, "", ""))
	// beta says what it offers; delta fails (its row stays as it was)
	if labels(src) != "beta|delta" || src.Rows[0].Detail != "Дубляж, Многоголосый" ||
		strings.Join(src.Rows[0].Badges, "|") != "720p|Субтитры: RU, EN" || src.Rows[1].Detail != "" || src.Rows[1].Badges != nil {
		t.Fatalf("sources: %+v", src)
	}
	voices := e.step(t, call("series", 1396, src.Rows[0].Ref, ""))
	if voices.Title != "Озвучка" || labels(voices) != "Дубляж|Многоголосый" || !voices.Rows[0].Current || voices.Rows[1].Current || voices.Rows[0].Final {
		t.Fatalf("voices: %+v", voices)
	}
	// the voice-over picked, the seasons follow (no second voice step)
	seasons := e.step(t, call("series", 1396, voices.Rows[1].Ref, ""))
	if seasons.Title != "Сезон" || labels(seasons) != "Сезон 1|Сезон 2" || seasons.Rows[0].Final {
		t.Fatalf("seasons: %+v", seasons)
	}
	eps := e.step(t, call("series", 1396, seasons.Rows[0].Ref, ""))
	// Многоголосый has the first episode only
	if eps.Title != "Серия" || labels(eps) != "Серия 1" || !eps.Rows[0].Final {
		t.Fatalf("episodes in the second voice: %+v", eps)
	}
	// the first voice-over: three episodes, the DASH one left out
	seasons = e.step(t, call("series", 1396, voices.Rows[0].Ref, ""))
	eps = e.step(t, call("series", 1396, seasons.Rows[0].Ref, ""))
	if labels(eps) != "Серия 1|Пилот" || eps.Rows[0].Final || !eps.Rows[1].Final || eps.Rows[0].Detail != "1080p · 720p" ||
		len(eps.Rows[0].Badges) != 1 || eps.Rows[0].Badges[0] != "Субтитры: RU, EN" || eps.Rows[1].Badges != nil {
		t.Fatalf("episodes: %+v", eps)
	}
	quality := e.step(t, call("series", 1396, eps.Rows[0].Ref, ""))
	if labels(quality) != "1080p|720p" {
		t.Fatalf("qualities: %+v", quality)
	}
	a, w := e.run(t, call("series", 1396, quality.Rows[0].Ref, ""), admin)
	if w.Code != 200 || a.Play == nil || a.Play.Quality.Current != "1080p" || a.Play.Session == "" {
		t.Fatalf("run: %d %s", w.Code, w.Body)
	}
}

// A call that names the season and episode (an episode's menu) skips the
// season and episode steps: after the voice-over, only that episode.
func TestApp_Step_SeriesGivenEpisode(t *testing.T) {
	e := newAppEnv(t)
	src := e.step(t, call("series", 1396, "", `,"season":1,"episode":2`))
	voices := e.step(t, call("series", 1396, src.Rows[0].Ref, `,"season":1,"episode":2`))
	if voices.Title != "Озвучка" {
		t.Fatalf("voices: %+v", voices)
	}
	one := e.step(t, call("series", 1396, voices.Rows[0].Ref, `,"season":1,"episode":2`))
	if one.Title != "Серия" || labels(one) != "Пилот" || !one.Rows[0].Final {
		t.Fatalf("the episode: %+v", one)
	}
	if a, w := e.run(t, call("series", 1396, one.Rows[0].Ref, ""), admin); w.Code != 200 || a.Play == nil {
		t.Fatalf("run: %d %s", w.Code, w.Body)
	}
	// an episode the season lacks is an empty step, not an error
	none := e.step(t, call("series", 1396, voices.Rows[0].Ref, `,"season":1,"episode":9`))
	if len(none.Rows) != 0 || none.Empty == "" {
		t.Fatalf("missing episode: %+v", none)
	}
	// a season the source lacks, likewise
	none = e.step(t, call("series", 1396, voices.Rows[0].Ref, `,"season":7,"episode":1`))
	if len(none.Rows) != 0 || none.Empty != "Ничего не нашлось в этом источнике" {
		t.Fatalf("missing season: %+v", none)
	}
}

// --- the run: quick ---

// «Сразу» without a ref needs the last choices of the title; without them
// the app is told to pick.
func TestApp_Run_Quick(t *testing.T) {
	e := newAppEnv(t)
	if a, w := e.run(t, call("movie", 438631, "", `,"quick":true`), admin); w.Code != 200 || !a.Pick || a.Play != nil || strings.TrimSpace(w.Body.String()) != `{"pick":true}` {
		t.Fatalf("no memory: %d %s", w.Code, w.Body)
	}
	// play the film once: 720p of the first voice-over
	src := e.step(t, call("movie", 438631, "", ""))
	files := e.step(t, call("movie", 438631, src.Rows[0].Ref, ""))
	quality := e.step(t, call("movie", 438631, files.Rows[0].Ref, ""))
	first, w := e.run(t, call("movie", 438631, quality.Rows[1].Ref, ""), admin)
	if w.Code != 200 {
		t.Fatalf("first play: %d %s", w.Code, w.Body)
	}
	e.putApp(t, admin, first.Play.Session, `"positionMs":30000,"durationMs":100000`)
	a, w := e.run(t, call("movie", 438631, "", `,"quick":true`), admin)
	if w.Code != 200 || a.Play == nil || a.Play.Quality.Current != "720p" || a.Play.StartSec != 30 || a.Play.Session == first.Play.Session {
		t.Fatalf("quick: %d %s", w.Code, w.Body)
	}
	// the start the app names wins over the saved position
	if a, _ := e.run(t, call("movie", 438631, "", `,"quick":true,"startSec":0`), admin); a.Play == nil || a.Play.StartSec != 0 {
		t.Fatalf("named start: %+v", a.Play)
	}
	// another profile has no memory of it
	if a, _ := e.run(t, call("movie", 438631, "", `,"quick":true`), mama); !a.Pick {
		t.Fatalf("another profile: %+v", a)
	}
	// the cap of «Авто» reaches the resolve (the remembered quality still wins)
	if a, w := e.run(t, call("movie", 438631, "", `,"quick":true,"maxHeight":720`), admin); w.Code != 200 || a.Play == nil {
		t.Fatalf("capped: %d %s", w.Code, w.Body)
	}
}

// The play answer carries a ref that plays the same stream again: the file, the
// quality it plays in and the episode listed after it. With `quality` the run plays
// that one of the answer's options instead, which is how a player switches the quality;
// without it the ref's own quality plays. A quick run's answer has one too (the
// call that had no ref to send again).
func TestApp_Run_AnswerRef(t *testing.T) {
	e := newAppEnv(t)
	src := e.step(t, call("movie", 438631, "", ""))
	files := e.step(t, call("movie", 438631, src.Rows[0].Ref, ""))
	quality := e.step(t, call("movie", 438631, files.Rows[0].Ref, ""))
	asked, _ := parseRef(quality.Rows[1].Ref) // 720p
	first, w := e.run(t, call("movie", 438631, quality.Rows[1].Ref, ""), admin)
	if w.Code != 200 || first.Play == nil || first.Play.Ref == "" {
		t.Fatalf("play: %d %s", w.Code, w.Body)
	}
	again, ok := parseRef(first.Play.Ref)
	if !ok || again == nil || again.K != online.RefPlay || again.R != asked.R || again.Q != "720p" {
		t.Fatalf("the answer's ref: %+v %v", again, ok)
	}
	// the ref alone plays the same stream (a new session; the link went stale)
	same, w := e.run(t, call("movie", 438631, first.Play.Ref, `,"refresh":true`), admin)
	if w.Code != 200 || same.Play == nil || same.Play.Quality.Current != "720p" || same.Play.Session == first.Play.Session {
		t.Fatalf("same again: %d %s", w.Code, w.Body)
	}
	// another of the answer's options, from the ref the answer gave
	other, w := e.run(t, call("movie", 438631, first.Play.Ref, `,"quality":"1080p","startSec":42`), admin)
	if w.Code != 200 || other.Play == nil || other.Play.Quality.Current != "1080p" || other.Play.StartSec != 42 {
		t.Fatalf("another quality: %d %s", w.Code, w.Body)
	}
	if got, _ := parseRef(other.Play.Ref); got == nil || got.R != asked.R || got.Q != "1080p" {
		t.Fatalf("the new ref: %+v", got)
	}
	// a quality the file does not have falls back to what the server would pick, and the ref says what plays
	odd, w := e.run(t, call("movie", 438631, first.Play.Ref, `,"quality":"8K"`), admin)
	if w.Code != 200 || odd.Play == nil || odd.Play.Quality.Current == "8K" {
		t.Fatalf("an unknown quality: %d %s", w.Code, w.Body)
	}
	if got, _ := parseRef(odd.Play.Ref); got == nil || got.Q != odd.Play.Quality.Current {
		t.Fatalf("its ref: %+v vs %q", got, odd.Play.Quality.Current)
	}
	// a name of a sane length only
	if w := e.post("/run", call("movie", 438631, first.Play.Ref, `,"quality":"`+strings.Repeat("q", online.MaxQualityName+1)+`"`), admin); w.Code != 400 {
		t.Fatalf("a long quality: %d %s", w.Code, w.Body)
	}
	// a quick run's answer: its ref plays on without «quick»
	e.putApp(t, admin, first.Play.Session, `"positionMs":30000,"durationMs":100000`)
	quick, w := e.run(t, call("movie", 438631, "", `,"quick":true`), admin)
	if w.Code != 200 || quick.Play == nil || quick.Play.Ref == "" {
		t.Fatalf("quick: %d %s", w.Code, w.Body)
	}
	if a, w := e.run(t, call("movie", 438631, quick.Play.Ref, `,"refresh":true`), admin); w.Code != 200 || a.Play == nil || a.Play.Quality.Current != quick.Play.Quality.Current {
		t.Fatalf("a quick run again from its ref: %d %s", w.Code, w.Body)
	}
}

// The ref of an episode's answer keeps the episode listed after it, so the
// position of the restarted stream is recorded with its «next» as before.
func TestApp_Run_AnswerRefKeepsTheNextEpisode(t *testing.T) {
	e := newAppEnv(t)
	src := e.step(t, call("series", 1396, "", ""))
	voices := e.step(t, call("series", 1396, src.Rows[0].Ref, ""))
	seasons := e.step(t, call("series", 1396, voices.Rows[0].Ref, ""))
	eps := e.step(t, call("series", 1396, seasons.Rows[0].Ref, ""))
	ref := eps.Rows[0].Ref
	if !eps.Rows[0].Final {
		ref = e.step(t, call("series", 1396, ref, "")).Rows[1].Ref
	}
	listed, _ := parseRef(ref)
	if listed == nil || (listed.NS == 0 && listed.NE == 0) {
		t.Fatalf("the row's ref names no next episode: %+v", listed)
	}
	a, w := e.run(t, call("series", 1396, ref, ""), admin)
	if w.Code != 200 || a.Play == nil {
		t.Fatalf("play: %d %s", w.Code, w.Body)
	}
	got, _ := parseRef(a.Play.Ref)
	if got == nil || got.NS != listed.NS || got.NE != listed.NE || got.L != listed.L {
		t.Fatalf("answer's ref %+v, row's %+v", got, listed)
	}
}

// A series goes on at the remembered episode, or the next one when that was
// watched to the end; a call naming the episode plays that one; a source
// that no longer lists the remembered episode is a pick.
func TestApp_Run_QuickSeries(t *testing.T) {
	e := newAppEnv(t)
	playEp := func(n int) runAnswer {
		t.Helper()
		src := e.step(t, call("series", 1396, "", ""))
		voices := e.step(t, call("series", 1396, src.Rows[0].Ref, ""))
		seasons := e.step(t, call("series", 1396, voices.Rows[0].Ref, ""))
		eps := e.step(t, call("series", 1396, seasons.Rows[0].Ref, ""))
		ref := eps.Rows[n].Ref
		if !eps.Rows[n].Final {
			ref = e.step(t, call("series", 1396, ref, "")).Rows[1].Ref // 720p
		}
		a, w := e.run(t, call("series", 1396, ref, ""), admin)
		if w.Code != 200 {
			t.Fatalf("play %d: %d %s", n, w.Code, w.Body)
		}
		return a
	}
	save := func(session string, season, episode int, pos, dur int) {
		body := `{"way":"watch","session":"` + session + `","kind":"series","tmdbId":1396,"season":` + itoa(season) + `,"episode":` + itoa(episode) +
			`,"positionMs":` + itoa(pos) + `,"durationMs":` + itoa(dur) + `}`
		if w := e.do("PUT", app+"/progress", body, admin); w.Code != 204 {
			t.Fatalf("save: %d %s", w.Code, w.Body)
		}
	}
	first := playEp(0)
	save(first.Play.Session, 1, 1, 20000, 100000)
	// the title as of the last play: season 1, episode 1, 720p, at 20 s
	a, w := e.run(t, call("series", 1396, "", `,"quick":true`), admin)
	if w.Code != 200 || a.Play == nil || a.Play.StartSec != 20 || a.Play.Quality.Current != "720p" {
		t.Fatalf("resume: %d %s", w.Code, w.Body)
	}
	out := e.saved(t, admin, "series", 1396)
	if out.Last == nil || out.Last.Source != "beta" || out.Last.Voice != "Дубляж" || out.Last.Season != 1 || out.Last.Episode != 1 {
		t.Fatalf("last choices: %+v", out.Last)
	}
	// watched to the end: the next episode, from its start
	save(a.Play.Session, 1, 1, 99000, 100000)
	next, w := e.run(t, call("series", 1396, "", `,"quick":true`), admin)
	if w.Code != 200 || next.Play == nil || next.Play.StartSec != 0 {
		t.Fatalf("next: %d %s", w.Code, w.Body)
	}
	if got := e.saved(t, admin, "series", 1396); len(got.Entries) != 1 {
		t.Fatalf("entries %+v", got.Entries)
	}
	save(next.Play.Session, 1, 2, 5000, 100000)
	if got := e.saved(t, admin, "series", 1396); got.Last.Episode != 2 || len(got.Entries) != 2 {
		t.Fatalf("after the next: %+v %+v", got.Last, got.Entries)
	}
	// the episode of the call, whatever was remembered
	exact, w := e.run(t, call("series", 1396, "", `,"quick":true,"season":1,"episode":1`), admin)
	if w.Code != 200 || exact.Play == nil || exact.Play.StartSec != 0 {
		t.Fatalf("exact (finished, not skipped): %d %s", w.Code, w.Body)
	}
	// season 2 has the single-quality episode
	if a, w := e.run(t, call("series", 1396, "", `,"quick":true,"season":2,"episode":1`), admin); w.Code != 200 || a.Play == nil {
		t.Fatalf("season 2: %d %s", w.Code, w.Body)
	}
	// an episode the source lacks: pick
	if a, _ := e.run(t, call("series", 1396, "", `,"quick":true,"season":1,"episode":9`), admin); !a.Pick {
		t.Fatalf("missing episode: %+v", a)
	}
	if a, _ := e.run(t, call("series", 1396, "", `,"quick":true,"season":8,"episode":1`), admin); !a.Pick {
		t.Fatalf("missing season: %+v", a)
	}
	// the DASH-only episode cannot play: pick
	if a, _ := e.run(t, call("series", 1396, "", `,"quick":true,"season":1,"episode":3`), admin); !a.Pick {
		t.Fatalf("unsupported: %+v", a)
	}
}

// A source that offers several titles asks which one is meant (a «pick» level);
// «сразу» cannot choose for the person.
func TestApp_Step_PickLevel(t *testing.T) {
	e := newAppEnv(t)
	src := e.step(t, call("movie", 2, "", ""))
	if len(src.Rows) != 1 || src.Rows[0].Label != "gamma" {
		t.Fatalf("sources: %+v", src)
	}
	pick := e.step(t, call("movie", 2, src.Rows[0].Ref, ""))
	if pick.Title != "Вариант" || labels(pick) != "Фильм A (2021)|Фильм B (2020)" || pick.Rows[0].Detail != "драма" || pick.Rows[0].Final ||
		pick.Note != "Выберите подходящий вариант" {
		t.Fatalf("candidates: %+v", pick)
	}
	files := e.step(t, call("movie", 2, pick.Rows[0].Ref, ""))
	if files.Title != "Озвучка" || labels(files) != "Дубляж" || !files.Rows[0].Final {
		t.Fatalf("files: %+v", files)
	}
	a, w := e.run(t, call("movie", 2, files.Rows[0].Ref, ""), admin)
	if w.Code != 200 || a.Play == nil {
		t.Fatalf("run: %d %s", w.Code, w.Body)
	}
	body := `{"way":"watch","session":"` + a.Play.Session + `","kind":"movie","tmdbId":2,"positionMs":10000,"durationMs":100000}`
	if w := e.do("PUT", app+"/progress", body, admin); w.Code != 204 {
		t.Fatalf("save: %d %s", w.Code, w.Body)
	}
	if a, w := e.run(t, call("movie", 2, "", `,"quick":true`), admin); w.Code != 200 || !a.Pick {
		t.Fatalf("quick over a pick level: %d %s", w.Code, w.Body)
	}
}

// A remembered source that fails, or is gone, is a reason to pick again
// (not an error); one that does not answer at all is the service's error.
func TestApp_Run_QuickRememberedSourceGone(t *testing.T) {
	e := newAppEnv(t)
	e.step(t, call("series", 1396, "", "")) // the title's sources are known now
	remember := func(source string) {
		t.Helper()
		body := `{"kind":"series","tmdbId":1396,"season":1,"episode":1,"positionMs":10000,"durationMs":100000,"source":"` + source + `","voice":"Дубляж"}`
		if w := e.do("PUT", "/api/addons/online/x/progress", body, admin); w.Code != 204 {
			t.Fatalf("remember: %d %s", w.Code, w.Body)
		}
	}
	for _, source := range []string{"delta", "zeta"} { // fails (503), not offered for the title
		remember(source)
		if a, w := e.run(t, call("series", 1396, "", `,"quick":true`), admin); w.Code != 200 || !a.Pick {
			t.Fatalf("%s: %d %s", source, w.Code, w.Body)
		}
	}
}

// «Сразу» goes on in the remembered voice-over, switching to it where the
// source's default is another.
func TestApp_Run_QuickKeepsVoice(t *testing.T) {
	e := newAppEnv(t)
	e.step(t, call("series", 1396, "", ""))
	body := `{"kind":"series","tmdbId":1396,"season":1,"episode":1,"positionMs":10000,"durationMs":100000,"source":"beta","voice":"Многоголосый","quality":"720p"}`
	if w := e.do("PUT", "/api/addons/online/x/progress", body, admin); w.Code != 204 {
		t.Fatalf("remember: %d %s", w.Code, w.Body)
	}
	a, w := e.run(t, call("series", 1396, "", `,"quick":true`), admin)
	if w.Code != 200 || a.Play == nil || a.Play.StartSec != 10 {
		t.Fatalf("quick: %d %s", w.Code, w.Body)
	}
	put := `{"way":"watch","session":"` + a.Play.Session + `","kind":"series","tmdbId":1396,"positionMs":20000,"durationMs":100000}`
	if w := e.do("PUT", app+"/progress", put, admin); w.Code != 204 {
		t.Fatalf("save: %d %s", w.Code, w.Body)
	}
	if got := e.saved(t, admin, "series", 1396); got.Last == nil || got.Last.Voice != "Многоголосый" || got.Last.Quality != "720p" {
		t.Fatalf("voice not kept: %+v", got.Last)
	}
}

// A file the source dropped since the sheet was drawn: the run says so (422:
// a 404 would tell the app the way is gone), and the app can ask again.
func TestApp_Run_FileGone(t *testing.T) {
	e := newAppEnv(t)
	src := e.step(t, call("series", 1396, "", ""))
	voices := e.step(t, call("series", 1396, src.Rows[0].Ref, ""))
	seasons := e.step(t, call("series", 1396, voices.Rows[0].Ref, ""))
	eps := e.step(t, call("series", 1396, seasons.Rows[0].Ref, ""))
	ref := e.step(t, call("series", 1396, eps.Rows[0].Ref, "")).Rows[1].Ref
	e.hideFirst.Store(true)
	// the re-play after a stale link reads the level fresh
	w := e.post("/run", call("series", 1396, ref, `,"refresh":true`), admin)
	if w.Code != 422 || errOf(w) != "Ничего не нашлось в этом источнике" {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	e.hideFirst.Store(false)
	if a, w := e.run(t, call("series", 1396, ref, `,"refresh":true`), admin); w.Code != 200 || a.Play == nil {
		t.Fatalf("back again: %d %s", w.Code, w.Body)
	}
}

func TestParseRef(t *testing.T) {
	good := online.PlayRef{K: online.RefFile, R: "x.y", Qs: []string{"1080p", "720p"}, NS: 1, NE: 2, L: true}
	if got, ok := parseRef(good.Encode()); !ok || got == nil || got.R != "x.y" || len(got.Qs) != 2 || got.NS != 1 || !got.L {
		t.Fatalf("round trip: %+v %v", got, ok)
	}
	if got, ok := parseRef(""); !ok || got != nil {
		t.Fatalf("none: %+v %v", got, ok)
	}
	for name, ref := range map[string]string{
		"not base64":     "!!",
		"not JSON":       "bm9wZQ",
		"no ref":         online.PlayRef{K: online.RefPlay}.Encode(),
		"unknown kind":   online.PlayRef{K: "x", R: "r"}.Encode(),
		"long quality":   online.PlayRef{K: online.RefPlay, R: "r", Q: strings.Repeat("q", 101)}.Encode(),
		"many qualities": online.PlayRef{K: online.RefFile, R: "r", Qs: make([]string, 21)}.Encode(),
		"long one":       online.PlayRef{K: online.RefFile, R: "r", Qs: []string{strings.Repeat("q", 101)}}.Encode(),
		"negative":       online.PlayRef{K: online.RefPlay, R: "r", NS: -1}.Encode(),
		"huge":           strings.Repeat("A", online.MaxPlayRef+1),
	} {
		if got, ok := parseRef(ref); ok {
			t.Errorf("%s accepted: %+v", name, got)
		}
	}
}

// --- the run: errors ---

func TestApp_Run_Errors(t *testing.T) {
	e := newAppEnv(t)
	src := e.step(t, call("movie", 438631, "", ""))
	files := e.step(t, call("movie", 438631, src.Rows[0].Ref, ""))
	for name, c := range map[string]struct {
		body string
		code int
	}{
		"nothing asked":     {call("movie", 438631, "", ""), 400},
		"way gone":          {`{"way":"old","kind":"movie","tmdbId":438631,"quick":true}`, 404},
		"bad kind":          {`{"way":"watch","kind":"music","tmdbId":1,"quick":true}`, 400},
		"no id":             {`{"way":"watch","kind":"movie","quick":true}`, 400},
		"not JSON":          {`nope`, 400},
		"bad ref":           {`{"way":"watch","kind":"movie","tmdbId":438631,"ref":"!!"}`, 400},
		"a step is no play": {call("movie", 438631, src.Rows[0].Ref, ""), 400},
		"quality row":       {call("movie", 438631, files.Rows[0].Ref, ""), 400},
		"forged online ref": {call("movie", 438631, (online.PlayRef{K: online.RefPlay, R: "x.y"}).Encode(), ""), 400},
	} {
		if w := e.post("/run", c.body, admin); w.Code != c.code || errOf(w) == "" {
			t.Errorf("%s: %d %s", name, w.Code, w.Body)
		}
	}
	// the profile's rating limit is the title's gate, as for the web routes
	if w := e.post("/step", call("movie", 1, "", ""), teen); w.Code != 403 || errOf(w) != "Недоступно для этого профиля" {
		t.Fatalf("step over the limit: %d %s", w.Code, w.Body)
	}
	// a ref got by a profile that may see the title (18+) does not carry the limit of its holder:
	// the gate of the title runs on every use
	adminSrc := e.step(t, call("movie", 1, "", ""))
	adminFiles := e.step(t, call("movie", 1, adminSrc.Rows[0].Ref, ""))
	if w := e.post("/step", call("movie", 1, adminSrc.Rows[0].Ref, ""), teen); w.Code != 403 {
		t.Fatalf("browse over the limit: %d %s", w.Code, w.Body)
	}
	if w := e.post("/run", call("movie", 1, adminFiles.Rows[1].Ref, ""), teen); w.Code != 403 || errOf(w) != "Недоступно для этого профиля" {
		t.Fatalf("play over the limit: %d %s", w.Code, w.Body)
	}
	// «сразу» of a title the profile never watched is a pick (the step then refuses it)
	if a, w := e.run(t, call("movie", 1, "", `,"quick":true`), teen); w.Code != 200 || !a.Pick {
		t.Fatalf("quick over the limit: %d %s", w.Code, w.Body)
	}
}

// A source that fails is the web's «Источник не ответил» (502); a source
// with nothing in it is an empty step, never a 404 (that would mean the way
// is gone).
func TestApp_Step_SourceErrors(t *testing.T) {
	e := newAppEnv(t)
	src := e.step(t, call("series", 1396, "", ""))
	if w := e.post("/step", call("series", 1396, src.Rows[1].Ref, ""), admin); w.Code != 502 || errOf(w) != "Источник не ответил" {
		t.Fatalf("failing source: %d %s", w.Code, w.Body)
	}
	if w := e.post("/step", call("series", 1396, "bad.ref", ""), admin); w.Code != 400 {
		t.Fatalf("bad ref: %d %s", w.Code, w.Body)
	}
	if w := e.post("/step", call("series", 1396, (online.PlayRef{K: online.RefBrowse, R: "forged.ref"}).Encode(), ""), admin); w.Code != 400 || errOf(w) != "Неверная ссылка" {
		t.Fatalf("forged online ref: %d %s", w.Code, w.Body)
	}
	if w := e.post("/step", call("series", 1396, (online.PlayRef{K: online.RefPlay, R: src.Rows[0].Ref}).Encode(), ""), admin); w.Code != 400 {
		t.Fatalf("play ref as step: %d %s", w.Code, w.Body)
	}
}

// --- the position and the close ---

func TestApp_Progress(t *testing.T) {
	e := newAppEnv(t)
	src := e.step(t, call("series", 1396, "", ""))
	voices := e.step(t, call("series", 1396, src.Rows[0].Ref, ""))
	seasons := e.step(t, call("series", 1396, voices.Rows[1].Ref, "")) // Многоголосый
	eps := e.step(t, call("series", 1396, seasons.Rows[0].Ref, ""))
	a, w := e.run(t, call("series", 1396, eps.Rows[0].Ref, ""), admin)
	if w.Code != 200 {
		t.Fatalf("run: %d %s", w.Code, w.Body)
	}
	put := func(u *addonkit.User, body string) *httptest.ResponseRecorder {
		return e.do("PUT", app+"/progress", body, u)
	}
	// the app names the session (and a title it may get wrong): the session decides
	body := `{"way":"watch","session":"` + a.Play.Session + `","kind":"movie","tmdbId":438631,"season":9,"episode":9,"positionMs":40000,"durationMs":100000}`
	if w := put(admin, body); w.Code != 204 || w.Body.Len() != 0 {
		t.Fatalf("progress: %d %s", w.Code, w.Body)
	}
	got := e.saved(t, admin, "series", 1396)
	if len(got.Entries) != 1 {
		t.Fatalf("entries: %+v", got.Entries)
	}
	en := got.Entries[0]
	if en.Season != 1 || en.Episode != 1 || en.PositionMs != 40000 || en.DurationMs != 100000 || en.Finished || en.Source != "beta" ||
		en.Voice != "Многоголосый" || en.Quality != "720p" {
		t.Fatalf("entry: %+v", en)
	}
	if m := e.saved(t, admin, "movie", 438631); len(m.Entries) != 0 {
		t.Fatalf("the body's title was recorded: %+v", m.Entries)
	}
	// the end: «finished» makes the position the duration (finished from 92%)
	finish := `{"way":"watch","session":"` + a.Play.Session + `","kind":"series","tmdbId":1396,"positionMs":50000,"durationMs":100000,"finished":true}`
	if w := put(admin, finish); w.Code != 204 {
		t.Fatalf("finish: %d %s", w.Code, w.Body)
	}
	if en := e.saved(t, admin, "series", 1396).Entries[0]; !en.Finished || en.PositionMs != 100000 {
		t.Fatalf("finished: %+v", en)
	}
	// the episode after it, as the source lists it: none after the only episode of this voice
	// (the last episode of the list is «last»: Continue does not offer a next one)
	// another profile's use of the session does not record under it: it falls back to the body
	other := `{"way":"watch","session":"` + a.Play.Session + `","kind":"series","tmdbId":1396,"season":2,"episode":1,"positionMs":10000,"durationMs":100000}`
	if w := put(mama, other); w.Code != 204 {
		t.Fatalf("other profile: %d %s", w.Code, w.Body)
	}
	if got := e.saved(t, mama, "series", 1396); len(got.Entries) != 1 || got.Entries[0].Season != 2 || got.Entries[0].Source != "" {
		t.Fatalf("other profile's entry: %+v", got.Entries)
	}
	if got := e.saved(t, admin, "series", 1396); len(got.Entries) != 1 {
		t.Fatalf("the admin's entries changed: %+v", got.Entries)
	}
	// a session the addon does not know keeps the entry's own choices
	unknown := `{"way":"watch","session":"gone","kind":"series","tmdbId":1396,"season":1,"episode":1,"positionMs":10000,"durationMs":100000}`
	if w := put(admin, unknown); w.Code != 204 {
		t.Fatalf("unknown session: %d %s", w.Code, w.Body)
	}
	if en := e.saved(t, admin, "series", 1396).Entries[0]; en.Source != "beta" || en.Voice != "Многоголосый" || en.Quality != "720p" || en.PositionMs != 10000 {
		t.Fatalf("choices lost: %+v", en)
	}
	// a title that is none, a way that is gone, a rating over the limit
	for name, c := range map[string]struct {
		u    *addonkit.User
		body string
		code int
	}{
		"bad kind":   {admin, `{"way":"watch","session":"gone","kind":"music","tmdbId":1,"positionMs":1,"durationMs":2}`, 400},
		"no id":      {admin, `{"way":"watch","session":"gone","kind":"movie","positionMs":1,"durationMs":2}`, 400},
		"way gone":   {admin, `{"way":"old","session":"gone","kind":"movie","tmdbId":438631,"positionMs":1,"durationMs":2}`, 404},
		"not JSON":   {admin, `nope`, 400},
		"over limit": {teen, `{"way":"watch","session":"gone","kind":"movie","tmdbId":1,"positionMs":1,"durationMs":2}`, 403},
	} {
		if w := put(c.u, c.body); w.Code != c.code {
			t.Errorf("%s: %d %s", name, w.Code, w.Body)
		}
	}
}

// What the source lists after the episode goes with the entry (the web
// player's nextSeason/nextEpisode/lastListed), so «Продолжить» goes on.
func TestApp_Progress_NextEpisode(t *testing.T) {
	e := newAppEnv(t)
	src := e.step(t, call("series", 1396, "", ""))
	voices := e.step(t, call("series", 1396, src.Rows[0].Ref, ""))
	seasons := e.step(t, call("series", 1396, voices.Rows[0].Ref, ""))
	eps := e.step(t, call("series", 1396, seasons.Rows[0].Ref, ""))
	first, w := e.run(t, call("series", 1396, e.step(t, call("series", 1396, eps.Rows[0].Ref, "")).Rows[1].Ref, ""), admin)
	if w.Code != 200 {
		t.Fatalf("run: %d %s", w.Code, w.Body)
	}
	// the stored next episode and whether the source lists none after it, of the newest entry
	stored := func(session string, season, episode int) (ns, ne int, last bool) {
		t.Helper()
		body := `{"way":"watch","session":"` + session + `","kind":"series","tmdbId":1396,"season":` + itoa(season) + `,"episode":` + itoa(episode) +
			`,"positionMs":10000,"durationMs":100000}`
		if w := e.do("PUT", app+"/progress", body, admin); w.Code != 204 {
			t.Fatalf("save: %d %s", w.Code, w.Body)
		}
		var l int
		err := e.db.DB.QueryRow(`SELECT next_season, next_episode, last_listed FROM online_progress WHERE season=? AND episode=?`, season, episode).Scan(&ns, &ne, &l)
		if err != nil {
			t.Fatal(err)
		}
		return ns, ne, l != 0
	}
	// episode 1: the source lists episode 2 after it (the DASH one after that is listed too)
	if ns, ne, last := stored(first.Play.Session, 1, 1); ns != 1 || ne != 2 || last {
		t.Fatalf("after the first: %d %d %v", ns, ne, last)
	}
	// «Пилот» (episode 2) is followed by the listed third
	second, w := e.run(t, call("series", 1396, "", `,"quick":true,"season":1,"episode":2`), admin)
	if w.Code != 200 {
		t.Fatalf("second: %d %s", w.Code, w.Body)
	}
	if ns, ne, last := stored(second.Play.Session, 1, 2); ns != 1 || ne != 3 || last {
		t.Fatalf("after the second: %d %d %v", ns, ne, last)
	}
	// season 2 lists a single episode: none after it
	third, w := e.run(t, call("series", 1396, "", `,"quick":true,"season":2,"episode":1`), admin)
	if w.Code != 200 {
		t.Fatalf("third: %d %s", w.Code, w.Body)
	}
	if ns, ne, last := stored(third.Play.Session, 2, 1); ns != 0 || ne != 0 || !last {
		t.Fatalf("after the last: %d %d %v", ns, ne, last)
	}
}

func TestApp_Close(t *testing.T) {
	e := newAppEnv(t)
	src := e.step(t, call("movie", 438631, "", ""))
	files := e.step(t, call("movie", 438631, src.Rows[0].Ref, ""))
	a, w := e.run(t, call("movie", 438631, files.Rows[1].Ref, ""), admin)
	if w.Code != 200 {
		t.Fatalf("run: %d %s", w.Code, w.Body)
	}
	del := func(u *addonkit.User) *httptest.ResponseRecorder {
		return e.do("DELETE", app+"/play/"+a.Play.Session, "", u)
	}
	// not another profile's
	if w := del(mama); w.Code != 404 {
		t.Fatalf("other profile: %d %s", w.Code, w.Body)
	}
	if g := e.do("GET", a.Play.URL, "", admin); g.Code != 200 {
		t.Fatalf("the session died of another's close: %d", g.Code)
	}
	if w := del(admin); w.Code != 204 || w.Body.Len() != 0 {
		t.Fatalf("close: %d %s", w.Code, w.Body)
	}
	if g := e.do("GET", a.Play.URL, "", admin); g.Code != 404 {
		t.Fatalf("after the close: %d", g.Code)
	}
	if w := del(admin); w.Code != 404 || errOf(w) != "Сеанс не найден" {
		t.Fatalf("closed twice: %d %s", w.Code, w.Body)
	}
	// the session's memory went with it: a late position keeps the entry's choices (none: empty)
	late := `{"way":"watch","session":"` + a.Play.Session + `","kind":"movie","tmdbId":438631,"positionMs":10000,"durationMs":100000}`
	if w := e.do("PUT", app+"/progress", late, admin); w.Code != 204 {
		t.Fatalf("late position: %d %s", w.Code, w.Body)
	}
	if en := e.saved(t, admin, "movie", 438631).Entries[0]; en.Source != "" {
		t.Fatalf("the closed session still decided: %+v", en)
	}
}

func TestApp_State(t *testing.T) {
	e := newAppEnv(t)
	if w := e.get("/state?kind=movie&tmdbId=1", mama); w.Code != 200 || strings.TrimSpace(w.Body.String()) != `{"ways":{}}` {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
}

// --- the memory of the plays ---

func TestAppSessions(t *testing.T) {
	s := &appSessions{}
	var at int64
	s.now = func() time.Time { return time.Unix(at, 0) }
	s.put("a", appSession{user: 1, kind: "movie"})
	if _, ok := s.get("a", 1); !ok {
		t.Fatal("not kept")
	}
	if _, ok := s.get("a", 2); ok {
		t.Fatal("another profile's session")
	}
	s.drop("a", 2)
	if _, ok := s.get("a", 1); !ok {
		t.Fatal("dropped by another profile")
	}
	at = int64(appSessionLife/time.Second) + 1
	if _, ok := s.get("a", 1); ok {
		t.Fatal("kept past its life")
	}
	at = 0
	for i := 0; i < maxAppSessions+10; i++ {
		at++
		s.put(strconv.Itoa(i), appSession{user: 1})
	}
	if len(s.m) > maxAppSessions {
		t.Fatalf("%d kept", len(s.m))
	}
	if _, ok := s.get(strconv.Itoa(maxAppSessions+9), 1); !ok {
		t.Fatal("the newest is gone")
	}
	if _, ok := s.get("a", 1); ok {
		t.Fatal("the oldest stayed")
	}
	s.drop("5", 1)
	if _, ok := s.get("5", 1); ok {
		t.Fatal("not dropped")
	}
}

// --- the own mark and another profile's ref ---

// family is the shared profile of the own-mark tests; mama and teen are its
// members.
var family = &addonkit.User{ID: 20, UID: "uid-family", Name: "Семья", Lang: "ru"}

// familyOpts makes core's profile family a Family of mama and teen, and the
// store's clock move a second at each look (every save is newer than the last).
func familyOpts(core *coretest.Core) []envOpt {
	core.Profiles = append(core.Profiles, *admin, *teen, *mama, *family)
	core.SetFamily(family.ID, *mama, *teen)
	var tick atomic.Int64
	base := time.Date(2026, 12, 6, 10, 0, 0, 0, time.UTC)
	return []envOpt{withCore(core), func(d *Deps) {
		d.Progress.Targets = core
		d.Progress.Now = func() time.Time { return base.Add(time.Duration(tick.Add(1)) * time.Second) }
	}}
}

// watch records a position of series 1396 (source beta, voice Дубляж, 720p)
// as u watching it.
func (e *appEnv) watch(t *testing.T, u *addonkit.User, season, episode int, posMs int64) {
	t.Helper()
	if err := e.api.d.Progress.Save(context.Background(), *u, online.Entry{Kind: "series", TMDBID: 1396, Season: season, Episode: episode,
		PositionMs: posMs, DurationMs: 100_000, Source: "beta", Voice: "Дубляж", Quality: "720p", Title: "Бета", Rating: "12+", Year: 2020}); err != nil {
		t.Fatal(err)
	}
}

// own reads GET x/app/own of the series 1396 as u (the body as it is).
func (e *appEnv) own(t *testing.T, u *addonkit.User) string {
	t.Helper()
	w := e.get("/own?kind=series&tmdbId=1396", u)
	if w.Code != 200 {
		t.Fatalf("own: %d %s", w.Code, w.Body)
	}
	return strings.TrimSpace(w.Body.String())
}

// A member who stopped at an episode of its own and then went on under the
// Family: the own mark is that episode, the current place the Family's.
func TestAppOwnShowsSeriesMark(t *testing.T) {
	e := newAppEnv(t, familyOpts(&coretest.Core{})...)
	e.watch(t, mama, 1, 2, 43_000)
	e.watch(t, family, 1, 3, 65_000)

	const want = `{"own":{"season":1,"episode":2,"positionMs":43000},"viaFamily":"Семья","current":{"season":1,"episode":3,"positionMs":65000}}`
	if got := e.own(t, mama); got != want {
		t.Fatalf("mama:\n got %s\nwant %s", got, want)
	}
	// a member that never watched it: no mark of its own, the Family's place is its current
	const teenWant = `{"own":null,"viaFamily":"Семья","current":{"season":1,"episode":3,"positionMs":65000}}`
	if got := e.own(t, teen); got != teenWant {
		t.Fatalf("teen:\n got %s\nwant %s", got, teenWant)
	}
	// not a member: nothing
	if got := e.own(t, admin); got != `{"own":null,"viaFamily":null,"current":null}` {
		t.Fatalf("admin: %s", got)
	}
	// the Family itself has no mark of a place it watched
	if got := e.own(t, family); got != `{"own":null,"viaFamily":null,"current":{"season":1,"episode":3,"positionMs":65000}}` {
		t.Fatalf("family: %s", got)
	}

	for name, q := range map[string]string{"bad kind": "kind=game&tmdbId=1396", "no id": "kind=series", "zero id": "kind=series&tmdbId=0"} {
		if w := e.get("/own?"+q, mama); w.Code != 400 {
			t.Errorf("%s: %d %s", name, w.Code, w.Body)
		}
	}
	if w := e.get("/own?kind=movie&tmdbId=1", teen); w.Code != 403 { // 18+ over the limit
		t.Errorf("over the limit: %d %s", w.Code, w.Body)
	}
}

// A movie: the mark is the place, with no episode.
func TestAppOwnShowsMovieMark(t *testing.T) {
	e := newAppEnv(t, familyOpts(&coretest.Core{})...)
	ctx := context.Background()
	ps := e.api.d.Progress
	if err := ps.Save(ctx, *mama, online.Entry{Kind: "movie", TMDBID: 438631, PositionMs: 30_000, DurationMs: 100_000, Source: "alpha", Title: "Альфа", Rating: "12+"}); err != nil {
		t.Fatal(err)
	}
	if err := ps.Save(ctx, *family, online.Entry{Kind: "movie", TMDBID: 438631, PositionMs: 80_000, DurationMs: 100_000, Source: "alpha", Title: "Альфа", Rating: "12+"}); err != nil {
		t.Fatal(err)
	}
	w := e.get("/own?kind=movie&tmdbId=438631", mama)
	const want = `{"own":{"season":0,"episode":0,"positionMs":30000},"viaFamily":"Семья","current":{"season":0,"episode":0,"positionMs":80000}}`
	if w.Code != 200 || strings.TrimSpace(w.Body.String()) != want {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
}

// Going back to the own mark: the Family's rows of the title go, the own
// episode is the place, and «Сразу» goes on from it.
func TestAppOwnRestoreThenQuickResumesOwn(t *testing.T) {
	e := newAppEnv(t, familyOpts(&coretest.Core{})...)
	e.watch(t, mama, 1, 1, 43_000)
	e.watch(t, family, 1, 2, 65_000)
	quick := func() (runAnswer, int) {
		t.Helper()
		a, w := e.run(t, call("series", 1396, "", `,"quick":true`), mama)
		if w.Code != 200 || a.Play == nil {
			t.Fatalf("quick: %d %s", w.Code, w.Body)
		}
		pr, err := online.ParsePlayRef(a.Play.Ref)
		if err != nil {
			t.Fatal(err)
		}
		_, rc, err := e.api.d.Online.Refs.Open(pr.R)
		if err != nil {
			t.Fatal(err)
		}
		return a, rc.Episode
	}

	// under the Family: its episode, from its position
	if a, ep := quick(); ep != 2 || a.Play.StartSec != 65 {
		t.Fatalf("before: episode %d from %v", ep, a.Play.StartSec)
	}

	// another profile's restore, while mama's mark is still there: nothing for
	// it to go back to (409), and mama's mark and the other's own place stay
	const markOfMama = `{"own":{"season":1,"episode":1,"positionMs":43000},"viaFamily":"Семья","current":{"season":1,"episode":2,"positionMs":65000}}`
	if got := e.own(t, mama); got != markOfMama {
		t.Fatalf("mama's mark before: %s", got)
	}
	for _, u := range []*addonkit.User{teen, admin} {
		if w := e.post("/own", `{"kind":"series","tmdbId":1396}`, u); w.Code != 409 || errOf(w) != "Своего места здесь нет" {
			t.Fatalf("%s: %d %s", u.Name, w.Code, w.Body)
		}
	}
	if got := e.own(t, mama); got != markOfMama {
		t.Fatalf("mama's mark after the others' attempts: %s", got)
	}
	// teen's own place, carried by the Family, was not touched either
	if got := e.own(t, teen); got != `{"own":null,"viaFamily":"Семья","current":{"season":1,"episode":2,"positionMs":65000}}` {
		t.Fatalf("teen after its attempt: %s", got)
	}

	// and mama's own restore still works
	w := e.post("/own", `{"kind":"series","tmdbId":1396}`, mama)
	if w.Code != 204 || w.Body.Len() != 0 {
		t.Fatalf("restore: %d %s", w.Code, w.Body)
	}
	if got := e.own(t, mama); got != `{"own":null,"viaFamily":null,"current":{"season":1,"episode":1,"positionMs":43000}}` {
		t.Fatalf("after: %s", got)
	}
	// the own mark is the place: its episode, from its position
	if a, ep := quick(); ep != 1 || a.Play.StartSec != 43 {
		t.Fatalf("after: episode %d from %v", ep, a.Play.StartSec)
	}
	// nothing left to go back to
	if w := e.post("/own", `{"kind":"series","tmdbId":1396}`, mama); w.Code != 409 || errOf(w) != "Своего места здесь нет" {
		t.Fatalf("again: %d %s", w.Code, w.Body)
	}
	// the Family's report that was already late does not come back
	if got := e.own(t, mama); !strings.Contains(got, `"viaFamily":null`) {
		t.Fatalf("still the Family's: %s", got)
	}
	for name, c := range map[string]struct {
		u    *addonkit.User
		body string
		code int
	}{
		"bad kind":   {mama, `{"kind":"game","tmdbId":1396}`, 400},
		"no id":      {mama, `{"kind":"series"}`, 400},
		"not JSON":   {mama, `nope`, 400},
		"over limit": {teen, `{"kind":"movie","tmdbId":1}`, 403},
	} {
		if w := e.post("/own", c.body, c.u); w.Code != c.code {
			t.Errorf("%s: %d %s", name, w.Code, w.Body)
		}
	}
}

// A ref another profile made plays under any profile, from the position of
// the call (not the profile's own memory), in the ref's quality, behind that
// profile's own limits, and its progress is the profile's.
func TestRunWithForeignRefAndStartSec(t *testing.T) {
	e := newAppEnv(t)
	src := e.step(t, call("movie", 438631, "", ""))
	files := e.step(t, call("movie", 438631, src.Rows[0].Ref, ""))
	quality := e.step(t, call("movie", 438631, files.Rows[0].Ref, ""))
	made, w := e.run(t, call("movie", 438631, quality.Rows[1].Ref, ""), mama) // 720p
	if w.Code != 200 || made.Play == nil {
		t.Fatalf("run: %d %s", w.Code, w.Body)
	}
	// teen remembers its own place, in another quality
	if err := e.api.d.Progress.Save(context.Background(), *teen, online.Entry{Kind: "movie", TMDBID: 438631, PositionMs: 20_000, DurationMs: 100_000,
		Source: "alpha", Voice: "Многоголосый", Quality: "1080p", Title: "Альфа", Rating: "12+"}); err != nil {
		t.Fatal(err)
	}

	a, w := e.run(t, call("movie", 438631, made.Play.Ref, `,"startSec":61`), teen)
	if w.Code != 200 || a.Pick || a.Play == nil || a.Play.StartSec != 61 || a.Play.Quality.Current != "720p" {
		t.Fatalf("startSec 61: %d %s", w.Code, w.Body)
	}
	// an explicit zero is the start, not the profile's memory
	if a, w := e.run(t, call("movie", 438631, made.Play.Ref, `,"startSec":0`), teen); w.Code != 200 || a.Play == nil || a.Play.StartSec != 0 {
		t.Fatalf("startSec 0: %d %s", w.Code, w.Body)
	}
	// no startSec: the profile's own place, as for any play
	if a, w := e.run(t, call("movie", 438631, made.Play.Ref, ""), teen); w.Code != 200 || a.Play == nil || a.Play.StartSec != 20 {
		t.Fatalf("no startSec: %d %s", w.Code, w.Body)
	}

	// the position the player then sends is teen's, with the ref's source and voice
	e.putApp(t, teen, a.Play.Session, `"positionMs":70000,"durationMs":100000`)
	got := e.saved(t, teen, "movie", 438631)
	if len(got.Entries) != 1 || got.Entries[0].PositionMs != 70_000 || got.Entries[0].Source != "alpha" || got.Entries[0].Quality != "720p" {
		t.Fatalf("teen's entry: %+v", got.Entries)
	}
	if m := e.saved(t, mama, "movie", 438631); len(m.Entries) != 0 {
		t.Fatalf("the maker's history changed: %+v", m.Entries)
	}

	// a ref of a title over the profile's limit stays refused
	refs, _ := fileRefs(t, e.env, admin, "1") // 18+
	over := online.PlayRef{K: online.RefPlay, R: refs[0]}.Encode()
	if w := e.post("/run", call("movie", 1, over, `,"startSec":5`), teen); w.Code != 403 {
		t.Fatalf("over the limit: %d %s", w.Code, w.Body)
	}
}

// The ref of the web player's answer is the one it sends to a TV: the TV's
// profile runs it from the position it was sent, with no choice.
func TestWebSendToRefRunsInApp(t *testing.T) {
	e := newAppEnv(t)
	refs, _ := fileRefs(t, e.env, mama, "438631")
	played, w := e.play(t, mama, playBody(refs[0], `,"quality":"720p"`))
	if w.Code != 200 {
		t.Fatalf("play: %d %s", w.Code, w.Body)
	}
	var body struct{ SendRef string }
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil || body.SendRef == "" {
		t.Fatalf("no sendRef: %s", w.Body)
	}
	pr, err := online.ParsePlayRef(body.SendRef)
	if err != nil || pr.K != online.RefPlay || pr.R != refs[0] || pr.Q != played.Quality.Current || pr.Q != "720p" {
		t.Fatalf("sendRef %+v %v (the play's quality %q)", pr, err, played.Quality.Current)
	}

	a, w := e.run(t, call("movie", 438631, body.SendRef, `,"startSec":61`), teen)
	if w.Code != 200 || a.Pick || a.Play == nil || a.Play.StartSec != 61 || a.Play.Quality.Current != "720p" {
		t.Fatalf("run on the TV: %d %s", w.Code, w.Body)
	}
	if strings.Contains(w.Body.String(), "sendRef") {
		t.Fatalf("the app's answer carries the web's sendRef: %s", w.Body)
	}
	// a quality the web did not ask: the one it played in is sent
	again, w := e.play(t, mama, playBody(refs[0], ""))
	var plain struct{ SendRef string }
	json.Unmarshal(w.Body.Bytes(), &plain)
	if pr, err := online.ParsePlayRef(plain.SendRef); err != nil || pr.Q == "" || pr.Q != again.Quality.Current {
		t.Fatalf("default quality: %+v %v (played in %q)", pr, err, again.Quality.Current)
	}
}

// A remembered source that refused is not tried again by itself: the quick run
// after the one that failed asks to pick.
func TestApp_Run_QuickAfterARefusal(t *testing.T) {
	e := newAppEnv(t)
	src := e.step(t, call("movie", 438631, "", ""))
	files := e.step(t, call("movie", 438631, src.Rows[0].Ref, ""))
	quality := e.step(t, call("movie", 438631, files.Rows[0].Ref, ""))
	first, w := e.run(t, call("movie", 438631, quality.Rows[1].Ref, ""), admin)
	if w.Code != 200 {
		t.Fatalf("first play: %d %s", w.Code, w.Body)
	}
	e.putApp(t, admin, first.Play.Session, `"positionMs":30000,"durationMs":100000`)
	e.f.gone.Store(true)
	if _, w := e.run(t, call("movie", 438631, "", `,"quick":true`), admin); w.Code != 502 {
		t.Fatalf("refused: %d %s", w.Code, w.Body)
	}
	if a, w := e.run(t, call("movie", 438631, "", `,"quick":true`), admin); w.Code != 200 || !a.Pick {
		t.Fatalf("again: %d %s", w.Code, w.Body)
	}
}
