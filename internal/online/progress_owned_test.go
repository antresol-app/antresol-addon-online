package online

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/antresol-app/antresol/addonkit"
)

// slowCore counts the library calls and can hold them up or fail them.
type slowCore struct {
	progressCore
	mu    sync.Mutex
	calls int
	hold  chan struct{} // non-nil: every call waits for it
	fail  error
}

type progressCore interface {
	LibraryLookup
	LibraryProgress
}

func (c *slowCore) call(ctx context.Context) error {
	c.mu.Lock()
	c.calls++
	hold, fail := c.hold, c.fail
	c.mu.Unlock()
	if hold != nil {
		select {
		case <-hold:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return fail
}

func (c *slowCore) set(hold chan struct{}, fail error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.hold, c.fail, c.calls = hold, fail, 0
}

func (c *slowCore) count() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.calls
}

func (c *slowCore) ItemByTMDB(ctx context.Context, kind string, id int64) (addonkit.Item, bool, error) {
	if err := c.call(ctx); err != nil {
		return addonkit.Item{}, false, err
	}
	return c.progressCore.ItemByTMDB(ctx, kind, id)
}

func (c *slowCore) ItemIDsByTMDB(ctx context.Context, kind string, ids []int64) (map[int64]int64, error) {
	if err := c.call(ctx); err != nil {
		return nil, err
	}
	return c.progressCore.ItemIDsByTMDB(ctx, kind, ids)
}

func (c *slowCore) EpisodeItems(ctx context.Context, user, id int64) ([]addonkit.EpisodeItem, error) {
	if err := c.call(ctx); err != nil {
		return nil, err
	}
	return c.progressCore.EpisodeItems(ctx, user, id)
}

func (c *slowCore) Progress(ctx context.Context, user int64, ids []int64) (map[int64]addonkit.ProgressEntry, error) {
	if err := c.call(ctx); err != nil {
		return nil, err
	}
	return c.progressCore.Progress(ctx, user, ids)
}

// continueEnv has 30 movies and a series watched online, plus one movie that
// is in the library with its progress there.
func continueEnv(t *testing.T) (*progressEnv, *slowCore) {
	t.Helper()
	e := newProgressEnv(t)
	c := &slowCore{progressCore: e.core}
	e.ps.Lib, e.ps.Progress = c, c
	e.core.AddMovie(1000)
	e.core.AddEpisode(2000, 1, 1)
	save := func(en Entry) {
		t.Helper()
		e.tick()
		if err := e.ps.Save(context.Background(), e.u, en); err != nil {
			t.Fatal(err)
		}
	}
	for i := range 30 {
		save(Entry{Kind: "movie", TMDBID: 1 + i, PositionMs: 10, DurationMs: 100})
	}
	save(Entry{Kind: "series", TMDBID: 2000, Season: 1, Episode: 2, PositionMs: 10, DurationMs: 100})
	save(Entry{Kind: "movie", TMDBID: 1000, PositionMs: 10, DurationMs: 100})
	c.set(nil, nil)
	return e, c
}

// However many titles there are, the library is asked a few times in all.
func TestContinueAsksTheLibraryInBatches(t *testing.T) {
	t.Parallel()
	e, c := continueEnv(t)
	got, err := e.ps.Continue(context.Background(), e.u, 40)
	if err != nil || len(got) != 31 {
		t.Fatalf("%d %v", len(got), err)
	}
	// movies, series, the one series' episodes, progress
	if n := c.count(); n > 4 {
		t.Fatalf("%d calls to the core", n)
	}
}

// A core that does not answer, or fails, never fails or holds the answer, and
// a title known to be the library's stays out.
func TestContinueWithASlowOrFailingCore(t *testing.T) {
	t.Parallel()
	for _, warm := range []bool{true, false} {
		e, c := continueEnv(t)
		ctx := context.Background()
		if warm {
			if _, err := e.ps.Continue(ctx, e.u, 40); err != nil {
				t.Fatal(err)
			}
		}
		check := func(how string) {
			t.Helper()
			got, err := e.ps.Continue(ctx, e.u, 40)
			if err != nil || len(got) != 31 {
				t.Fatalf("warm %v, %s: %d cards, %v", warm, how, len(got), err)
			}
			for _, en := range got {
				if en.TMDBID == 1000 {
					t.Fatalf("warm %v, %s: the library's title is offered", warm, how)
				}
			}
		}
		c.set(nil, errors.New("database is locked"))
		check("failing")
		hold := make(chan struct{})
		c.set(hold, nil)
		e.ps.OwnedWait = 20 * time.Millisecond
		check("hung")
		check("hung again")
		if n := c.count(); n > 2 {
			t.Fatalf("a hung core was asked %d times", n)
		}
		close(hold)
	}
}
