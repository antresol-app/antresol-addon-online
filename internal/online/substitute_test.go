package online

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// fileSize is the size of every file of subFake: they differ only past the
// bytes a probe reads, as MP4 files with the same first boxes do.
const fileSize = 100 << 10

// video is an MP4 that is told from the others by name.
func video(name string) []byte {
	b := bytes.Repeat([]byte{'m'}, fileSize)
	copy(b, "\x00\x00\x00\x18ftypmp42")
	copy(b[2000:], name)
	return b
}

// subFake is a source of series and films whose files are MP4. While sub is
// set, its CDN gives one and the same file for every address. Set the fields
// before the first play.
type subFake struct {
	t    *testing.T
	s    *Service
	base string
	sub  atomic.Bool

	// name is which file an address («/one/A/720p/s1e2.mp4») gives (nil:
	// one of its own per source, voice, quality and video).
	name func(path string) string
	// serve answers an address itself (true: it did).
	serve     func(w http.ResponseWriter, r *http.Request) bool
	calls     bool     // episodes are behind a call
	qualities []string // qualities of every entry (nil: none named)
	episodes  int      // of a season (0: 6)

	mu   sync.Mutex
	hits map[string]int // CDN requests by address
}

func newSubFake(t *testing.T) *subFake {
	t.Helper()
	f := &subFake{t: t, hits: map[string]int{}}
	cdn := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.hits[r.URL.Path]++
		f.mu.Unlock()
		if f.serve != nil && f.serve(w, r) {
			return
		}
		name := r.URL.Path
		if f.name != nil {
			name = f.name(name)
		}
		if f.sub.Load() {
			name = "substitute"
		}
		http.ServeContent(w, r, "v.mp4", time.Time{}, bytes.NewReader(video(name)))
	}))
	t.Cleanup(cdn.Close)
	f.base = "http://cdn.example:" + portOf(cdn)
	f.s = fakeService(t, http.HandlerFunc(f.lampac), dune)
	f.s.Upstream = testNet(t, "lampac.test:9", []string{"cdn.example"}, cdn.Listener.Addr().String())
	return f
}

func (f *subFake) lampac(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	path := strings.TrimPrefix(r.URL.Path, "/lite/")
	source, call := strings.CutSuffix(path, "/video")
	season, _ := strconv.Atoi(q.Get("s"))
	entry := func(episode int) map[string]any {
		file := fmt.Sprintf("s%de%d", season, episode)
		if season == 0 {
			file = "film" + q.Get("id")
		}
		m := map[string]any{"method": "play", "translate": q.Get("t"), "s": season, "e": episode}
		url := func(quality string) string {
			return fmt.Sprintf("%s/%s/%s/%s/%s.mp4", f.base, source, q.Get("t"), quality, file)
		}
		if len(f.qualities) == 0 {
			m["url"] = url("-")
			return m
		}
		qs := map[string]string{}
		for _, name := range f.qualities {
			qs[name] = url(name)
		}
		m["url"], m["quality"] = url(f.qualities[0]), qs
		return m
	}
	episode, _ := strconv.Atoi(q.Get("e"))
	if call {
		json.NewEncoder(w).Encode(entry(episode))
		return
	}
	var data []map[string]any
	kind := "movie"
	if season == 0 {
		data = []map[string]any{entry(0)}
	} else {
		kind = "episode"
		n := f.episodes
		if n == 0 {
			n = 6
		}
		for e := 1; e <= n; e++ {
			m := entry(e)
			if f.calls {
				m = map[string]any{"method": "call", "s": season, "e": e,
					"url": fmt.Sprintf("http://lampac.test:9118/lite/%s/video?s=%d&e=%d&t=%s", source, season, e, q.Get("t"))}
			}
			data = append(data, m)
		}
	}
	json.NewEncoder(w).Encode(map[string]any{"type": kind, "data": data})
}

// at is one video of a source: a film (season 0) or an episode.
type at struct {
	id, season, episode int
	voice, source       string
}

func ep(n int) at    { return at{id: 1, season: 1, episode: n, voice: "A", source: "one"} }
func film(id int) at { return at{id: id, voice: "A", source: "one"} }
func (a at) kind() string {
	if a.season == 0 {
		return "movie"
	}
	return "series"
}

// resolve is what the ref of a resolves to, as a press does.
func (f *subFake) resolve(a at, quality string) Resolved {
	f.t.Helper()
	ctx := context.Background()
	f.s.init()
	level := f.s.Refs.Mint(fmt.Sprintf("/lite/%s?id=%d&s=%d&t=%s", a.source, a.id, a.season, a.voice),
		RefContext{Kind: a.kind(), TMDBID: a.id, Season: a.season, Source: a.source, Voice: a.voice})
	lv, err := f.s.Browse(ctx, adult(), level)
	if err != nil {
		f.t.Fatal(err)
	}
	var ref string
	if a.season == 0 {
		ref = lv.Files[0].Ref
	} else {
		ref = lv.Episodes[a.episode-1].Ref
	}
	r, err := f.s.Resolve(ctx, adult(), ref, quality, false)
	if err != nil {
		f.t.Fatal(err)
	}
	if r.Kind != "mp4" {
		f.t.Fatalf("kind %q", r.Kind)
	}
	return r
}

// play is a press on a: the resolve and the check of its media.
func (f *subFake) play(a at) error {
	f.t.Helper()
	return f.s.CheckMedia(context.Background(), f.resolve(a, ""))
}

func (f *subFake) plays(a at) {
	f.t.Helper()
	if err := f.play(a); err != nil {
		f.t.Fatalf("%+v: %v", a, err)
	}
}

func (f *subFake) fails(a at) {
	f.t.Helper()
	if err := f.play(a); !errors.Is(err, ErrSourceFailed) {
		f.t.Fatalf("%+v: a substitute played: %v", a, err)
	}
}

func (f *subFake) refused(a at) bool { return f.s.isRefused(offerKey{a.kind(), a.id, a.source}) }

// asked is how many requests the CDN got for the addresses ending in suffix.
func (f *subFake) asked(suffix string) (n int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for p, c := range f.hits {
		if strings.HasSuffix(p, suffix) {
			n += c
		}
	}
	return n
}

// clock is a clock a test moves; set it before the first play.
func (f *subFake) clock() *time.Time {
	now := time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)
	f.s.Now = func() time.Time { return now }
	return &now
}

func TestSubstitute_TwoFarEpisodes(t *testing.T) {
	f := newSubFake(t)
	f.sub.Store(true)
	f.fails(ep(1))
	if !f.refused(ep(1)) {
		t.Fatal("the source is not marked")
	}
	if f.asked("/s1e3.mp4") == 0 {
		t.Fatal("not compared with the episode two away")
	}
	// and it is not taken for good on the next press
	f.fails(ep(2))
}

func TestSubstitute_GoodSourcePlays(t *testing.T) {
	f := newSubFake(t)
	for n := 1; n <= 6; n++ {
		f.plays(ep(n))
	}
	f.plays(film(7))
	f.plays(film(8))
	if f.refused(ep(1)) {
		t.Fatal("marked")
	}
}

// The clock moves past provenTTL between the plays, so each one is compared.
func TestSubstitute_DoubleEpisodeAndOtherVoicesAreNot(t *testing.T) {
	f := newSubFake(t)
	now := f.clock()
	f.name = func(p string) string {
		p = strings.Replace(p, "s1e2.", "s1e1.", 1) // a double episode
		return strings.Replace(p, "/B/", "/A/", 1)  // voices that are one file
	}
	other := func(n int) at { a := ep(n); a.voice = "B"; return a }
	for _, a := range []at{ep(1), ep(2), other(1), other(2), ep(1)} {
		f.plays(a)
		*now = now.Add(time.Hour)
	}
	// a season of two episodes has nothing to compare with
	f.episodes, f.name = 2, func(string) string { return "both" }
	two := func(n int) at { a := ep(n); a.id = 2; a.source = "two"; return a }
	f.plays(two(1))
	f.plays(two(2))
	if f.refused(ep(1)) || f.refused(two(1)) {
		t.Fatal("marked")
	}
}

// Another season is another video, with nothing but what was remembered.
func TestSubstitute_RememberedAcrossSeasons(t *testing.T) {
	f := newSubFake(t)
	f.episodes = 2
	f.name = func(string) string { return "one for all" }
	f.plays(ep(1))
	next := ep(1)
	next.season = 2
	f.fails(next)
	f.fails(ep(1)) // the file is known now
	other := film(9)
	f.fails(other)
	// another source's same bytes are its own affair
	there := film(9)
	there.source = "two"
	f.plays(there)
}

// Two titles may share a file honestly; the third tells a substitute.
func TestSubstitute_SharedByTitles(t *testing.T) {
	f := newSubFake(t)
	f.name = func(string) string { return "shared" }
	f.plays(film(1))
	f.plays(film(2))
	f.plays(film(1))
	f.plays(film(2))
	if f.refused(film(1)) || f.refused(film(2)) {
		t.Fatal("two titles: marked")
	}
	f.fails(film(3))
	f.fails(film(1)) // the file is known now
}

// A film and an episode of one TMDB id are two titles; an episode proven good
// does not vouch for another title that shares its file.
func TestSubstitute_SharedByEpisodesOfTwoTitles(t *testing.T) {
	f := newSubFake(t)
	now := f.clock()
	// episode 1 of both series and film 1 are one file; the other episodes
	// are their own
	f.name = func(p string) string {
		if strings.HasSuffix(p, "/s1e1.mp4") || strings.HasSuffix(p, "/film1.mp4") {
			return "shared"
		}
		return p
	}
	second := ep(1)
	second.id = 2
	f.plays(ep(1))
	*now = now.Add(time.Hour)
	before := f.asked("/s1e3.mp4")
	f.plays(second)
	if f.asked("/s1e3.mp4") != before+1 {
		t.Fatal("taken for good on the other title's proof")
	}
	*now = now.Add(time.Hour)
	f.plays(ep(1))
	f.fails(film(1)) // the third title
}

// The two titles of a file are there after a restart.
func TestSubstitute_SharedTitlesKeptAcrossRestarts(t *testing.T) {
	var load []PrintMark
	saved := make(chan []PrintMark, 100)
	f := newSubFake(t)
	f.s.SavePrints = func(_ context.Context, m []PrintMark) error { saved <- m; return nil }
	f.name = func(string) string { return "shared" }
	f.plays(film(1))
	f.plays(film(2))
	for deadline := time.After(5 * time.Second); len(load) != 1 || len(load[0].Videos) != 2; {
		select {
		case load = <-saved:
		case <-deadline:
			t.Fatalf("saved %+v", load)
		}
	}
	g := newSubFake(t)
	g.s.LoadPrints = func(context.Context) ([]PrintMark, error) { return load, nil }
	g.name = f.name
	g.fails(film(3))
}

func TestSubstitute_FilmCaughtByRememberedOne(t *testing.T) {
	f := newSubFake(t)
	f.sub.Store(true)
	f.fails(ep(1))
	f.fails(film(7))
	if !f.refused(film(7)) {
		t.Fatal("not marked for the film")
	}
	if f.refused(at{id: 7, voice: "A", source: "two"}) {
		t.Fatal("another source is marked")
	}
}

func TestSubstitute_MarkIsShort(t *testing.T) {
	f := newSubFake(t)
	now := f.clock()
	f.sub.Store(true)
	k := offerKey{"series", 1, "one"}
	for _, want := range []time.Duration{30 * time.Minute, 2 * time.Hour, 2 * time.Hour, 2 * time.Hour} {
		f.fails(ep(1))
		if got := f.s.refused[k].Until.Sub(*now); got != want {
			t.Fatalf("lasts %v, want %v", got, want)
		}
		*now = now.Add(want)
		if f.refused(ep(1)) {
			t.Fatal("did not end")
		}
	}
}

// A good answer is believed for a while: no other episode is asked about.
func TestSubstitute_ProvenLatelyIsNotCompared(t *testing.T) {
	f := newSubFake(t)
	now := f.clock()
	f.plays(ep(1))
	if f.asked("/s1e3.mp4") != 1 {
		t.Fatalf("compared %d times", f.asked("/s1e3.mp4"))
	}
	*now = now.Add(29 * time.Minute)
	f.plays(ep(5))
	if f.asked("/s1e3.mp4") != 1 {
		t.Fatal("compared again though proven lately")
	}
	*now = now.Add(2 * time.Minute)
	f.plays(ep(6))
	if f.asked("/s1e4.mp4") != 1 {
		t.Fatal("not compared after the proof grew old")
	}
	// a file proven good is not asked about again
	*now = now.Add(time.Hour)
	f.plays(ep(1))
	if f.asked("/s1e3.mp4") != 1 {
		t.Fatal("a known good file was compared")
	}
	// the source turns: an episode not proven is caught
	*now = now.Add(time.Hour)
	f.sub.Store(true)
	f.fails(ep(2))
	// and the proof of a minute ago counts no more
	f.fails(ep(3))
}

// A film cannot be compared: it must not lift the mark a substitute left.
func TestSubstitute_UnprovenPlayKeepsTheMark(t *testing.T) {
	f := newSubFake(t)
	f.sub.Store(true)
	f.fails(ep(1))
	f.sub.Store(false)
	f.plays(film(1)) // another title, never seen
	if !f.refused(ep(1)) {
		t.Fatal("series mark gone")
	}
	f.plays(ep(1)) // proven good against another episode
	if f.refused(ep(1)) {
		t.Fatal("a proven play left the mark")
	}
}

func TestSubstitute_KeptAcrossRestarts(t *testing.T) {
	f := newSubFake(t)
	saved := make(chan []PrintMark, 100)
	f.s.SavePrints = func(_ context.Context, m []PrintMark) error { saved <- m; return nil }
	f.sub.Store(true)
	f.fails(ep(1))
	var b []byte
	deadline := time.After(5 * time.Second)
	for !bytes.Contains(b, []byte(`"substitute":true`)) {
		select {
		case m := <-saved:
			var err error
			if b, err = json.Marshal(m); err != nil {
				t.Fatal(err)
			}
		case <-deadline:
			t.Fatalf("not saved: %s", b)
		}
	}
	var load []PrintMark
	if err := json.Unmarshal(b, &load); err != nil {
		t.Fatal(err)
	}
	load = append(load, PrintMark{Source: "a b", Print: "1-x", At: time.Now()},
		PrintMark{Source: "old", Print: "1-x", Substitute: true, At: time.Now().Add(-printMemory)})

	g := newSubFake(t)
	g.s.LoadPrints = func(context.Context) ([]PrintMark, error) { return load, nil }
	g.sub.Store(true)
	g.fails(film(7))
	for k := range g.s.prints {
		if k.source != "one" {
			t.Fatalf("loaded %+v", k)
		}
	}
}

func TestSubstitute_MarksAreBounded(t *testing.T) {
	s := &Service{}
	for i := range maxPrints + 50 {
		s.seePrint("one", fmt.Sprintf("%d-x", i), Video{Kind: "movie", TMDBID: i + 1})
	}
	if len(s.prints) != maxPrints {
		t.Fatalf("%d kept", len(s.prints))
	}
}

// The other episode that does not come does not hold the play: it goes on as
// if it was not asked.
func TestSubstitute_SlowOtherEpisode(t *testing.T) {
	for _, slow := range []string{"cdn", "call"} {
		t.Run(slow, func(t *testing.T) {
			f := newSubFake(t)
			release := make(chan struct{})
			if slow == "cdn" {
				f.serve = func(w http.ResponseWriter, r *http.Request) bool {
					if strings.HasSuffix(r.URL.Path, "/s1e3.mp4") {
						<-release
					}
					return false
				}
			} else {
				f.calls = true
				f.s.L.HTTP = &http.Client{Transport: slowCall{f.s.L.HTTP.Transport, "e=3&", release}}
			}
			t.Cleanup(func() { close(release) })
			f.sub.Store(true)
			r := f.resolve(ep(1), "")
			began := time.Now()
			if err := f.s.CheckMedia(context.Background(), r); err != nil {
				t.Fatal(err)
			}
			if took := time.Since(began); took > mediaCheckTime+time.Second {
				t.Fatalf("held for %v", took)
			}
		})
	}
}

// slowCall holds the Lampac requests whose query has part.
type slowCall struct {
	next    http.RoundTripper
	part    string
	release chan struct{}
}

func (s slowCall) RoundTrip(r *http.Request) (*http.Response, error) {
	if strings.Contains(r.URL.RawQuery+"&", s.part) {
		select {
		case <-s.release:
		case <-r.Context().Done():
			return nil, r.Context().Err()
		}
	}
	return s.next.RoundTrip(r)
}

// Episodes behind a call, and a server that answers a range with the whole
// file and its length.
func TestSubstitute_CallsAndWholeFiles(t *testing.T) {
	f := newSubFake(t)
	f.calls = true
	f.serve = func(w http.ResponseWriter, r *http.Request) bool {
		name := r.URL.Path
		if f.sub.Load() {
			name = "substitute"
		}
		w.Header().Set("Content-Length", strconv.Itoa(fileSize))
		w.Write(video(name))
		return true
	}
	f.sub.Store(true)
	f.fails(ep(4))
	f.sub.Store(false)
	f.plays(ep(4))
}

// A server that says no size leaves no fingerprint: the play is as before.
func TestSubstitute_NoSize(t *testing.T) {
	f := newSubFake(t)
	f.serve = func(w http.ResponseWriter, r *http.Request) bool {
		w.Header().Set("Content-Type", "video/mp4")
		w.Write(video("same")[:4096])
		w.(http.Flusher).Flush() // chunked
		w.Write(video("same")[4096:])
		return true
	}
	for _, a := range []at{ep(1), ep(3), film(1), film(2)} {
		f.plays(a)
	}
	if len(f.s.prints) != 0 || f.refused(ep(1)) {
		t.Fatalf("remembered %v", f.s.prints)
	}
	if f.asked("/s1e5.mp4") != 0 {
		t.Fatal("compared with nothing to compare")
	}
}

// The other episode is read in the quality that plays: another quality is
// another file whatever the source does.
func TestSubstitute_SameQuality(t *testing.T) {
	f := newSubFake(t)
	f.qualities = []string{"1080p", "720p"}
	f.name = func(p string) string { // one file per quality for every episode
		return p[:strings.LastIndexByte(p, '/')]
	}
	if err := f.s.CheckMedia(context.Background(), f.resolve(ep(1), "720p")); !errors.Is(err, ErrSourceFailed) {
		t.Fatal(err)
	}
	if f.asked("/720p/s1e3.mp4") != 1 || f.asked("/1080p/s1e3.mp4") != 0 {
		t.Fatalf("asked %v", f.hits)
	}
}
