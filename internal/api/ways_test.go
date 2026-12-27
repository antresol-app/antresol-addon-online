package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/antresol-app/antresol-addon-online/internal/hooks"
	"github.com/antresol-app/antresol/addonkit"
)

// ways.offers over the app's own service and progress, so that the refs it
// gives are run by x/app/run.

// offers calls the hook as the server does; false: 204.
func (e *appEnv) offers(t *testing.T, u *addonkit.User, body string) (addonkit.OffersAnswer, bool) {
	t.Helper()
	m := &addonkit.HookMux{}
	hooks.Register(m, hooks.Deps{Progress: e.api.d.Progress, Ways: e.f.svc, Available: e.enabled.Load, OfferWait: 200 * time.Millisecond})
	r := httptest.NewRequest("POST", "/hooks/ways.offers", strings.NewReader(body))
	head, err := json.Marshal(u)
	if err != nil {
		t.Fatal(err)
	}
	r.Header.Set(addonkit.UserHeader, asciiJSON(head))
	rec := httptest.NewRecorder()
	m.ServeHTTP(rec, r)
	var a addonkit.OffersAnswer
	switch rec.Code {
	case http.StatusNoContent:
		return a, false
	case http.StatusOK:
		if out := rec.Body.String(); strings.Contains(out, "secret") || strings.Contains(out, "cdn.example") || strings.Contains(out, "lampac.test") {
			t.Errorf("the offers hold an address: %s", out)
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &a); err != nil {
			t.Fatal(err)
		}
		return a, true
	}
	t.Fatalf("ways.offers: %d %s", rec.Code, rec.Body)
	return a, false
}

// asciiJSON is b with non-ASCII escaped, as a header carries it.
func asciiJSON(b []byte) string {
	q := strconv.QuoteToASCII(string(b))
	return strings.ReplaceAll(q[1:len(q)-1], `\"`, `"`)
}

// found asks until the lookup has ended.
func (e *appEnv) found(t *testing.T, u *addonkit.User, body string) []addonkit.Offer {
	t.Helper()
	e.offers(t, u, body)
	e.f.svc.WaitOffers()
	a, _ := e.offers(t, u, body)
	if a.More {
		t.Fatal("still looking")
	}
	return a.Offers
}

// brief is an offer in a line: height, voice, language, kind, note.
func brief(offers []addonkit.Offer) string {
	var out []string
	for _, o := range offers {
		out = append(out, strings.Join([]string{strconv.Itoa(o.Height), o.Voice, o.VoiceLang, o.Dub, o.Note}, " "))
	}
	return strings.Join(out, "; ")
}

const (
	waysFilm    = `{"kind":"movie","tmdbId":438631,"caps":{},"langs":["ru","en"]}`
	waysEpisode = `{"kind":"series","tmdbId":1396,"season":1,"episode":2,"langs":["ru"]}`
	waysSeries  = `{"kind":"series","tmdbId":1396,"langs":["ru"]}`
)

// run plays offer o of a title and gives the answer.
func (e *appEnv) runOffer(t *testing.T, kind string, id int, o addonkit.Offer) runAnswer {
	t.Helper()
	if o.Way != wayWatch || o.Start != addonkit.OfferNow {
		t.Fatalf("offer %+v", o)
	}
	a, w := e.run(t, call(kind, id, o.Ref, ""), admin)
	if w.Code != 200 || a.Play == nil {
		t.Fatalf("run %+v: %d %s", o, w.Code, w.Body)
	}
	return a
}

func TestWays_Film(t *testing.T) {
	e := newAppEnv(t)
	got := e.found(t, admin, waysFilm)
	if want := "1080 Дубляж ru dub alpha; 720 Дубляж ru dub alpha; 0 Многоголосый ru multi alpha"; brief(got) != want {
		t.Fatalf("%s", brief(got))
	}
	for _, o := range got {
		if o.Codec != "" || o.HDR || o.TS || o.Server || o.Original {
			t.Errorf("guessed: %+v", o)
		}
	}
	// asking changes nothing: no stream is asked for, no call resolved, no row
	// written
	var rows int
	if err := e.db.DB.QueryRow(`SELECT COUNT(*) FROM online_progress`).Scan(&rows); err != nil || rows != 0 {
		t.Fatal(rows, err)
	}
	if e.f.cdn.Load() != 0 || e.f.calls.Load() != 0 {
		t.Fatalf("asked the streams: cdn %d, calls %d", e.f.cdn.Load(), e.f.calls.Load())
	}
	// each ref runs, in the quality it names
	for i, want := range []string{"1080p", "720p", ""} {
		if a := e.runOffer(t, "movie", 438631, got[i]); a.Play.Quality.Current != want {
			t.Errorf("offer %d plays %q, want %q", i, a.Play.Quality.Current, want)
		}
	}
	// «Качество вне дома»: nothing taller
	away := *admin
	away.MaxHeight = 720
	if got := e.found(t, &away, waysFilm); brief(got) != "720 Дубляж ru dub alpha; 0 Многоголосый ru multi alpha" {
		t.Fatalf("away: %s", brief(got))
	}
}

func TestWays_Series(t *testing.T) {
	e := newAppEnv(t)
	got := e.found(t, admin, waysEpisode)
	// the source that fails gives nothing; the quality of a source's name is
	// not needed where the file names its own
	if want := "720 Дубляж ru dub beta"; brief(got) != want {
		t.Fatalf("%s", brief(got))
	}
	if a := e.runOffer(t, "series", 1396, got[0]); a.Play.Quality.Current != "720p" {
		t.Fatal(a.Play.Quality)
	}
	// no episode named: the first of a series not watched
	first := e.found(t, mama, waysSeries)
	if want := "1080 Дубляж ru dub beta; 720 Дубляж ru dub beta"; brief(first) != want {
		t.Fatalf("%s", brief(first))
	}
	// watched to the end: the next one
	a, w := e.run(t, call("series", 1396, first[0].Ref, ""), mama)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body)
	}
	e.putApp(t, mama, a.Play.Session, `"positionMs":100000,"durationMs":100000`)
	if got := e.found(t, mama, waysSeries); brief(got) != "720 Дубляж ru dub beta" {
		t.Fatalf("next: %s", brief(got))
	}
}

// The voice-over and source last used for the title come first.
func TestWays_Remembered(t *testing.T) {
	e := newAppEnv(t)
	save := func(body string) {
		t.Helper()
		w := e.do("PUT", "/api/addons/online/x/progress", body, admin)
		if w.Code != 204 {
			t.Fatal(w.Code, w.Body)
		}
	}
	save(`{"kind":"series","tmdbId":1396,"season":1,"episode":1,"positionMs":10000,"durationMs":1000000,"source":"beta","voice":"Многоголосый"}`)
	got := e.found(t, admin, waysSeries)
	if want := "720 Многоголосый ru multi beta"; brief(got) != want {
		t.Fatalf("%s", brief(got))
	}
	a := e.runOffer(t, "series", 1396, got[0])
	if a.Play.StartSec == 0 {
		t.Error("the place was not taken up")
	}
	save(`{"kind":"movie","tmdbId":438631,"positionMs":10000,"durationMs":1000000,"source":"alpha","voice":"Многоголосый"}`)
	if got := e.found(t, admin, waysFilm); !strings.HasPrefix(brief(got), "0 Многоголосый ru multi alpha; 1080 Дубляж") {
		t.Fatalf("film: %s", brief(got))
	}
}

func TestWays_Nothing(t *testing.T) {
	e := newAppEnv(t)
	for _, body := range []string{
		`{"kind":"series","tmdbId":1396,"season":1,"episode":9}`,
		`{"kind":"series","tmdbId":1396,"season":7,"episode":1}`,
		`{"kind":"movie","tmdbId":999}`, // no such title
		`{"kind":"music","tmdbId":1}`,
	} {
		if got := e.found(t, admin, body); len(got) != 0 {
			t.Errorf("%s: %s", body, brief(got))
		}
		if _, ok := e.offers(t, admin, body); ok {
			t.Errorf("%s: want 204", body)
		}
	}
	if _, ok := e.offers(t, kid, waysFilm); ok {
		t.Error("a kid's offers")
	}
	// over the profile's limit (title 1 is 18+)
	if got := e.found(t, teen, `{"kind":"movie","tmdbId":1}`); len(got) != 0 {
		t.Error("18+: ", brief(got))
	}
	e.enabled.Store(false)
	if _, ok := e.offers(t, admin, waysFilm); ok {
		t.Error("offers while off")
	}
}

// A slow source: the answer comes with what there is and «more», the lookup
// goes on after the call, questions asked meanwhile join it, and the next one
// is answered from what it kept.
func TestWays_Slow(t *testing.T) {
	e, o := newOffersEnv(t)
	o.slow.Store(int64(700 * time.Millisecond))
	start := time.Now()
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			a, ok := e.offers(t, admin, waysFilm)
			if !ok || !a.More || len(a.Offers) != 2 {
				t.Errorf("first: %v %+v", ok, a)
			}
		})
	}
	wg.Wait()
	if took := time.Since(start); took > 600*time.Millisecond {
		t.Errorf("took %v", took)
	}
	e.f.svc.WaitOffers()
	start = time.Now()
	a, _ := e.offers(t, admin, waysFilm)
	if took := time.Since(start); took > 150*time.Millisecond {
		t.Errorf("the kept answer took %v", took)
	}
	want := "720 Дубляж ru dub plain; 720 Озвучка 1 ru  many; 720 Оригинал   slow"
	if a.More || brief(a.Offers) != want {
		t.Fatalf("kept: %+v %s", a.More, brief(a.Offers))
	}
	for _, path := range []string{"/lite/plain", "/lite/many", "/lite/slow"} {
		if n := o.count(path); n != 1 {
			t.Errorf("%s asked %d times", path, n)
		}
	}
}

// At most five offers, one of every class there is.
func TestWays_Classes(t *testing.T) {
	e := newAppEnv(t)
	h := func(w http.ResponseWriter, r *http.Request) bool {
		switch {
		case r.URL.Path == "/lite/events" && r.URL.Query().Get("id") == "438631":
			var evs []string
			for _, id := range []string{"a", "b", "c", "d", "e", "f", "g"} {
				evs = append(evs, `{"name":"`+id+`","url":"http://lampac.test:9118/lite/w`+id+`","show":true,"balanser":"`+id+`"}`)
			}
			w.Write([]byte("[" + strings.Join(evs, ",") + "]"))
		case strings.HasPrefix(r.URL.Path, "/lite/w"):
			q := `"1080p":"http://cdn.example/v/master.m3u8"`
			if r.URL.Path == "/lite/we" {
				q = `"2160p HDR":"http://cdn.example/v/master.m3u8","480p":"http://cdn.example/v720/index.m3u8"`
			}
			w.Write([]byte(`{"type":"movie","data":[{"method":"play","translate":"Дубляж","url":"http://cdn.example/v/master.m3u8","quality":{` + q + `}}]}`))
		default:
			return false
		}
		return true
	}
	e.f.extra.Store(&h)
	got := e.found(t, admin, waysFilm)
	want := "2160 Дубляж ru dub e; 1080 Дубляж ru dub a; 1080 Дубляж ru dub b; 1080 Дубляж ru dub c; 480 Дубляж ru dub e"
	if brief(got) != want {
		t.Fatalf("%s", brief(got))
	}
	if !got[0].HDR || slices.IndexFunc(got[1:], func(o addonkit.Offer) bool { return o.HDR }) >= 0 {
		t.Errorf("hdr: %+v", got)
	}
}
