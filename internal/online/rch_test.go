package online

import (
	"context"
	"errors"
	"maps"
	"net/http"
	"slices"
	"sync"
	"testing"
	"time"
)

// rchLampac lists alpha and delta, both shown and not flagged rch; alpha
// plays, delta answers that it needs a Lampa client (as some sources do
// though /lite/events does not flag them).
func rchLampac(t *testing.T) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/externalids":
			w.Write([]byte(`{"imdb_id":"tt1160419","kinopoisk_id":123}`))
		case "/lite/events":
			w.Write([]byte(`[{"name":"alpha","url":"http://lampac.test:9118/lite/alpha","show":true,"balanser":"alpha","rch":false},` +
				`{"name":"delta","url":"http://lampac.test:9118/lite/delta","show":true,"balanser":"delta","rch":false}]`))
		case "/lite/alpha":
			w.Write(fixture(t, "movie-alpha.json"))
		case "/lite/delta":
			w.Write(fixture(t, "rch.json"))
		default:
			t.Errorf("unexpected %s", r.URL)
		}
	})
}

// fakeRchStore keeps the marks a service saves.
type fakeRchStore struct {
	mu    sync.Mutex
	marks map[string]time.Time
	saved chan struct{}
}

func (f *fakeRchStore) attach(s *Service) {
	s.LoadRch = func(context.Context) (map[string]time.Time, error) {
		f.mu.Lock()
		defer f.mu.Unlock()
		return maps.Clone(f.marks), nil
	}
	s.SaveRch = func(_ context.Context, m map[string]time.Time) error {
		f.mu.Lock()
		f.marks = maps.Clone(m)
		f.mu.Unlock()
		f.saved <- struct{}{}
		return nil
	}
}

func ids(srcs []Source) []string {
	out := []string{}
	for _, s := range srcs {
		out = append(out, s.ID)
	}
	return out
}

// A source that answers {"rch": true} is hidden from the lists, the quick
// resume and the settings' list of this Lampac for a day, the mark is
// saved, and after the day the source is offered again.
func TestSourceNeedingLampaClientIsHidden(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 16, 20, 0, 0, 0, time.UTC)
	store := &fakeRchStore{saved: make(chan struct{}, 4)}
	s := fakeService(t, rchLampac(t), dune)
	s.Now = func() time.Time { return now }
	store.attach(s)

	got, err := s.Sources(ctx, adult(), "movie", 438631)
	if err != nil || !slices.Equal(ids(got), []string{"alpha", "delta"}) {
		t.Fatalf("first list %v %v", ids(got), err)
	}
	var delta Source
	for _, x := range got {
		if x.ID == "delta" {
			delta = x
		}
	}
	if _, err := s.Browse(ctx, adult(), delta.Ref); !errors.Is(err, ErrSourceFailed) || !errors.Is(err, errNeedsClient) {
		t.Fatalf("browse delta: %v", err)
	}
	select {
	case <-store.saved:
	case <-time.After(3 * time.Second):
		t.Fatal("the mark was not saved")
	}
	if at, ok := store.marks["delta"]; !ok || !at.Equal(now) || len(store.marks) != 1 {
		t.Fatalf("saved %v", store.marks)
	}

	// the cached list, the quick resume and the settings' list leave it out
	got, err = s.Sources(ctx, adult(), "movie", 438631)
	if err != nil || !slices.Equal(ids(got), []string{"alpha"}) {
		t.Fatalf("list after the answer %v %v", ids(got), err)
	}
	if _, err := s.Source(ctx, adult(), "movie", 438631, "delta"); !errors.Is(err, ErrNothing) {
		t.Fatalf("resume of delta: %v", err)
	}
	ls, err := s.LampacSources(ctx)
	if err != nil || len(ls) != 1 || ls[0].ID != "alpha" {
		t.Fatalf("settings' list %+v %v", ls, err)
	}
	if st, err := s.Status(ctx); err != nil || st.Sources != 1 {
		t.Fatalf("status %+v %v", st, err)
	}

	// a day later it is offered again (the Lampac's setup may have changed)
	now = now.Add(rchTTL + time.Minute)
	got, err = s.Sources(ctx, adult(), "movie", 438631)
	if err != nil || !slices.Equal(ids(got), []string{"alpha", "delta"}) {
		t.Fatalf("list a day later %v %v", ids(got), err)
	}
}

// The saved marks hide a source after a restart, until they are a day old;
// another error of a source marks nothing.
func TestSourceNeedingLampaClientSurvivesRestart(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 16, 20, 0, 0, 0, time.UTC)
	for name, c := range map[string]struct {
		age  time.Duration
		want []string
	}{
		"fresh":    {age: time.Hour, want: []string{"alpha"}},
		"day old":  {age: rchTTL + time.Second, want: []string{"alpha", "delta"}},
		"no marks": {want: []string{"alpha", "delta"}},
	} {
		t.Run(name, func(t *testing.T) {
			store := &fakeRchStore{saved: make(chan struct{}, 4)}
			if c.age > 0 {
				store.marks = map[string]time.Time{"delta": now.Add(-c.age)}
			}
			s := fakeService(t, rchLampac(t), dune)
			s.Now = func() time.Time { return now }
			store.attach(s)
			got, err := s.Sources(ctx, adult(), "movie", 438631)
			if err != nil || !slices.Equal(ids(got), c.want) {
				t.Fatalf("list %v %v, want %v", ids(got), err, c.want)
			}
		})
	}
	s := fakeService(t, rchLampac(t), dune)
	s.noteRch("alpha", ErrSourceFailed)
	s.noteRch("alpha", ErrNothing)
	if s.needsClient("alpha") {
		t.Fatal("an error other than rch marked the source")
	}
}
