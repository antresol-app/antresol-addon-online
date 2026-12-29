package online

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// refusedService has the sources good and bad for every title; bad's CDN
// answers playlists and gives no media while refuse is set.
func refusedService(t *testing.T, status *atomic.Int32) (*Service, string) {
	t.Helper()
	cdn := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/master.m3u8"):
			w.Write([]byte("#EXTM3U\n#EXT-X-STREAM-INF:BANDWIDTH=1\nv.m3u8\n"))
		case strings.HasSuffix(r.URL.Path, "/v.m3u8"):
			w.Write([]byte("#EXTM3U\n#EXT-X-TARGETDURATION:4\n#EXTINF:4,\nseg1.ts\n#EXTINF:4,\nseg2.ts\n#EXT-X-ENDLIST\n"))
		case strings.HasSuffix(r.URL.Path, "/late.m3u8"): // its sixth segment is refused
			w.Write([]byte("#EXTM3U\n#EXT-X-TARGETDURATION:4\n" + strings.Repeat("#EXTINF:4,\n/good/s.ts\n", 5) + "#EXTINF:4,\n/bad/s.ts\n"))
		case strings.HasPrefix(r.URL.Path, "/bad/") && status.Load() != 0:
			w.WriteHeader(int(status.Load()))
		default:
			w.Write([]byte("G-segment"))
		}
	}))
	t.Cleanup(cdn.Close)
	base := "http://cdn.example:" + portOf(cdn)
	s := fakeService(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/externalids":
			w.Write([]byte(`{}`))
		case r.URL.Path == "/lite/events":
			w.Write([]byte(`[{"name":"bad","url":"http://lampac.test:9118/lite/bad","show":true,"balanser":"bad"},
				{"name":"good","url":"http://lampac.test:9118/lite/good","show":true,"balanser":"good"}]`))
		case strings.HasPrefix(r.URL.Path, "/lite/"):
			fmt.Fprintf(w, `{"type":"movie","data":[{"method":"play","translate":"Дубляж","url":"%s/%s/master.m3u8"}]}`,
				base, strings.TrimPrefix(r.URL.Path, "/lite/"))
		default:
			http.NotFound(w, r)
		}
	}), dune)
	s.Upstream = testNet(t, "lampac.test:9", []string{"cdn.example"}, cdn.Listener.Addr().String())
	s.Proxy = &Proxy{Key: proxyKey, HTTP: s.Upstream}
	return s, base
}

func offered(t *testing.T, s *Service, id int) string {
	t.Helper()
	offers, more := s.WayOffers(context.Background(), adult(), WayQuery{Kind: "movie", TMDBID: id}, 5*time.Second)
	if more {
		t.Fatal("still looking")
	}
	var names []string
	for _, o := range offers {
		names = append(names, o.Note)
	}
	return strings.Join(names, " ")
}

func streamOf(base, source string, id int) Resolved {
	return Resolved{Kind: "hls", URL: base + "/" + source + "/master.m3u8", Ctx: RefContext{Kind: "movie", TMDBID: id, Source: source}}
}

func TestCheckMedia_RefusedSourceIsNotOffered(t *testing.T) {
	var status atomic.Int32
	s, base := refusedService(t, &status)
	ctx := context.Background()
	if got := offered(t, s, 1); got != "bad good" {
		t.Fatalf("before: %q", got)
	}
	if err := s.CheckMedia(ctx, streamOf(base, "bad", 1)); err != nil {
		t.Fatalf("media given: %v", err)
	}
	// a source that fails otherwise is the player's to judge
	status.Store(503)
	if err := s.CheckMedia(ctx, streamOf(base, "bad", 1)); err != nil || offered(t, s, 1) != "bad good" {
		t.Fatalf("503: %v", err)
	}
	status.Store(403)
	if err := s.CheckMedia(ctx, streamOf(base, "bad", 1)); !errors.Is(err, ErrSourceFailed) {
		t.Fatalf("403: %v", err)
	}
	if got := offered(t, s, 1); got != "good" { // the kept lookup too
		t.Fatalf("after: %q", got)
	}
	// one title may only have lost its file; two say it is the source
	if got := offered(t, s, 2); got != "bad good" {
		t.Fatalf("another title: %q", got)
	}
	if err := s.CheckMedia(ctx, streamOf(base, "bad", 5)); err == nil {
		t.Fatal("403: no error")
	}
	for _, id := range []int{2, 3} {
		if got := offered(t, s, id); got != "good" {
			t.Fatalf("title %d after two refusals: %q", id, got)
		}
	}
	// it ends by itself
	s.fmu.Lock()
	for k, m := range s.refused {
		m.Until = time.Now().Add(-time.Second)
		s.refused[k] = m
	}
	s.fmu.Unlock()
	if got := offered(t, s, 2); got != "bad good" {
		t.Fatalf("when it ended: %q", got)
	}
	s.WaitOffers()
}

// The first segments may pass and the next be refused: the player's session
// tells, while it is new.
func TestProxyRefusalIsNoted(t *testing.T) {
	var status atomic.Int32
	status.Store(403)
	s, base := refusedService(t, &status)
	s.init()
	now := time.Now()
	s.Proxy.Now = func() time.Time { return now }
	for _, c := range []struct {
		id   int
		path string
		age  time.Duration
		want bool
	}{{1, "/bad/seg2.ts", time.Second, true}, {2, "/good/seg2.ts", time.Second, false}, {3, "/bad/seg2.ts", 11 * time.Minute, false}} {
		s.fmu.Lock()
		s.refused = nil
		s.fmu.Unlock()
		sid, err := s.Proxy.Open(1, streamOf(base, "bad", c.id), "")
		if err != nil {
			t.Fatal(err)
		}
		path := s.Proxy.URL(sid, base+c.path, "")
		for at := now.Add(c.age); now.Before(at); { // kept in use, as a player does
			now = now.Add(min(20*time.Second, at.Sub(now)))
			s.Proxy.alive(s.Proxy.sessions[sid])
		}
		get(s.Proxy, 1, path)
		if got := s.isRefused(offerKey{"movie", c.id, "bad"}); got != c.want {
			t.Errorf("%+v: %v", c, got)
		}
	}
}

// A source that opens no stream at all is not offered either; a caller that
// went away says nothing of it.
func TestResolveFailureIsNoted(t *testing.T) {
	var status atomic.Int32
	s, _ := refusedService(t, &status)
	s.init()
	ref := func(source string) string {
		srcs, err := s.Sources(context.Background(), adult(), "movie", 1)
		if err != nil {
			t.Fatal(err)
		}
		for _, x := range srcs {
			if x.ID == source {
				lv, err := s.Browse(context.Background(), adult(), x.Ref)
				if err != nil || len(lv.Files) == 0 {
					t.Fatal(lv, err)
				}
				return lv.Files[0].Ref
			}
		}
		t.Fatal("no source")
		return ""
	}
	bad, good := ref("bad"), ref("good")
	if _, err := s.Resolve(context.Background(), adult(), good, "", false); err != nil {
		t.Fatal(err)
	}
	s.up.http = &http.Client{Transport: failing{}}
	gone, cancel := context.WithCancel(context.Background())
	cancel()
	s.Resolve(gone, adult(), bad, "", false)
	if s.isRefused(offerKey{"movie", 1, "bad"}) {
		t.Fatal("noted for a caller that went away")
	}
	// Lampac refusing the account says nothing about the source
	lampac := s.L.HTTP
	for _, answer := range []refusing{{403, ""}, {200, `{"accsdb":true,"msg":"no access"}`}} {
		s.L.HTTP = &http.Client{Transport: answer}
		if _, err := s.Resolve(context.Background(), adult(), bad, "", true); !errors.Is(err, ErrAuth) {
			t.Fatalf("%+v: %v", answer, err)
		}
		if s.isRefused(offerKey{"movie", 1, "bad"}) {
			t.Fatalf("noted for a refused account: %+v", answer)
		}
	}
	s.L.HTTP = lampac
	if _, err := s.Resolve(context.Background(), adult(), bad, "", false); !errors.Is(err, ErrSourceFailed) {
		t.Fatal(err)
	}
	if got := offered(t, s, 1); got != "good" {
		t.Fatalf("offered: %q", got)
	}
	s.WaitOffers()
}

// refusing answers every request with its code and body.
type refusing struct {
	code int
	body string
}

func (f refusing) RoundTrip(r *http.Request) (*http.Response, error) {
	return &http.Response{StatusCode: f.code, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(f.body)), Request: r}, nil
}

type failing struct{}

func (failing) RoundTrip(*http.Request) (*http.Response, error) { return nil, errors.New("no answer") }

// A CDN may give the first segments and refuse the next.
func TestCheckMedia_RefusedAfterTheFirstSegments(t *testing.T) {
	var status atomic.Int32
	status.Store(403)
	s, base := refusedService(t, &status)
	late := streamOf(base, "bad", 1)
	late.URL = base + "/x/late.m3u8"
	if err := s.CheckMedia(context.Background(), late); !errors.Is(err, ErrSourceFailed) || !s.isRefused(offerKey{"movie", 1, "bad"}) {
		t.Fatal(err)
	}
	if err := s.CheckMedia(context.Background(), streamOf(base, "good", 1)); err != nil {
		t.Fatal(err)
	}
}

// refusedClock is a service whose marks are read at *now and saved to *saved.
func refusedClock(now *time.Time, saved chan []RefusedMark, load []RefusedMark) *Service {
	return &Service{Now: func() time.Time { return *now },
		LoadRefused: func(context.Context) ([]RefusedMark, error) { return load, nil },
		SaveRefused: func(_ context.Context, m []RefusedMark) error { saved <- m; return nil }}
}

// Each refusal in a row counts longer, media given once ends it, and refusals
// days apart are not in a row.
func TestRefusedLongerEachTime(t *testing.T) {
	now := time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)
	s := refusedClock(&now, make(chan []RefusedMark, 100), nil)
	rc := RefContext{Kind: "movie", TMDBID: 1, Source: "bad"}
	k := offerKey{"movie", 1, "bad"}
	lasts := func(want time.Duration) {
		t.Helper()
		if got := s.refused[k].Until.Sub(now); got != want {
			t.Fatalf("lasts %v, want %v", got, want)
		}
	}
	for _, want := range []time.Duration{30 * time.Minute, 2 * time.Hour, 8 * time.Hour, 24 * time.Hour, 24 * time.Hour} {
		s.noteRefused(rc)
		lasts(want)
		s.noteRefused(rc) // the same press: no step
		lasts(want)
		now = now.Add(want)
		if s.isRefused(k) {
			t.Fatal("did not end")
		}
	}
	s.noteGiven(rc)
	s.noteRefused(rc)
	lasts(30 * time.Minute)
	now = now.Add(30*time.Minute + refusedMemory)
	s.noteRefused(rc)
	lasts(30 * time.Minute)
	s.noteGiven(rc)
	for _, want := range []time.Duration{10 * time.Minute, 40 * time.Minute, 2 * time.Hour, 2 * time.Hour} {
		s.noteFailed(context.Background(), rc, ErrSourceFailed)
		lasts(want)
		now = now.Add(want)
	}
}

// A source refused for two titles is offered for none; when that ended, one
// more refusal is enough, and media given on any title ends it.
func TestRefusedSourceAsAWhole(t *testing.T) {
	now := time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)
	s := refusedClock(&now, make(chan []RefusedMark, 100), nil)
	rc := func(id int) RefContext { return RefContext{Kind: "movie", TMDBID: id, Source: "bad"} }
	other := offerKey{"tv", 9, "bad"}
	s.noteRefused(rc(1))
	if s.isRefused(other) {
		t.Fatal("one title is not the source")
	}
	s.noteRefused(rc(2))
	if !s.isRefused(other) || s.isRefused(offerKey{"tv", 9, "good"}) {
		t.Fatal("two titles are the source, and only it")
	}
	now = now.Add(31 * time.Minute)
	if s.isRefused(other) {
		t.Fatal("did not end")
	}
	s.noteRefused(rc(3))
	now = now.Add(119 * time.Minute)
	if !s.isRefused(other) {
		t.Fatal("refused again: not held for two hours")
	}
	s.noteGiven(rc(4))
	if s.isRefused(other) {
		t.Fatal("held though it gives media")
	}
}

// The marks are there after a restart; what makes no sense is left out.
func TestRefusedKeptAcrossRestarts(t *testing.T) {
	now := time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)
	saved := make(chan []RefusedMark, 1)
	s := refusedClock(&now, saved, nil)
	s.noteRefused(RefContext{Kind: "movie", TMDBID: 1, Source: "bad"})
	b, err := json.Marshal(<-saved)
	if err != nil {
		t.Fatal(err)
	}
	var load []RefusedMark
	if err := json.Unmarshal(b, &load); err != nil {
		t.Fatal(err)
	}
	load = append(load, RefusedMark{Source: "a b", Until: now.Add(time.Hour), Times: 1},
		RefusedMark{Source: "far", Until: now.Add(48 * time.Hour), Times: 1},
		RefusedMark{Source: "old", Until: now.Add(-refusedMemory), Times: 3})
	s = refusedClock(&now, saved, load)
	s.loadRefused()
	if len(s.refused) != 1 || !s.isRefused(offerKey{"movie", 1, "bad"}) {
		t.Fatalf("after a restart: %v", s.refused)
	}
	now = now.Add(time.Hour)
	s.noteRefused(RefContext{Kind: "movie", TMDBID: 1, Source: "bad"})
	if got := s.refused[offerKey{"movie", 1, "bad"}]; got.Times != 2 {
		t.Fatalf("the row is lost: %+v", got)
	}
}

// A play whose segments are given clears the marks; one that says nothing
// (503) does not.
func TestCheckMedia_GivenMediaClearsTheMarks(t *testing.T) {
	var status atomic.Int32
	status.Store(403)
	s, base := refusedService(t, &status)
	for _, id := range []int{1, 2} {
		if err := s.CheckMedia(context.Background(), streamOf(base, "bad", id)); err == nil {
			t.Fatal("403: no error")
		}
	}
	status.Store(503)
	if err := s.CheckMedia(context.Background(), streamOf(base, "bad", 3)); err != nil || !s.isRefused(offerKey{"movie", 3, "bad"}) {
		t.Fatalf("503 says nothing of the source: %v", err)
	}
	status.Store(0)
	if err := s.CheckMedia(context.Background(), streamOf(base, "bad", 3)); err != nil || s.isRefused(offerKey{"movie", 3, "bad"}) {
		t.Fatalf("media given: %v", err)
	}
}
