package online

import (
	"context"
	"errors"
	"log"
	"slices"
	"sync"
	"time"
)

const (
	// ownedWait is how long Continue waits for the library. The core gives
	// home.continue 500 ms in all and drops the addon's cards on a miss.
	ownedWait = 250 * time.Millisecond
	// lookupTimeout bounds a lookup that outlives its Continue: it goes on,
	// so that the next one has its answer.
	lookupTimeout = 10 * time.Second
	// lookupWorkers is how many series' episodes are listed at a time.
	lookupWorkers = 4
)

// What the library last said of an entry's movie or episode.
const (
	ownNoItem  = iota // not in the library (or hidden from the profile)
	ownItem           // there, without progress of the profile
	ownWatched        // there, with progress
)

type ownKey struct {
	user                  int64
	kind                  string
	tmdb, season, episode int
}

func ownKeyOf(userID int64, e Entry) ownKey {
	return ownKey{userID, e.Kind, e.TMDBID, e.Season, e.Episode}
}

// owned says, for each of the entries, whether its own movie or episode is in
// the library with library progress of the profile, or its position reached
// that progress before (cleared since by «Не просмотрено»). It waits for the
// library at most OwnedWait; an entry not answered by then, or whose call
// failed, keeps what the library said last, and one never answered counts as
// owned only when its position once reached the library.
func (p *ProgressStore) owned(ctx context.Context, userID int64, es []Entry) []bool {
	out := make([]bool, len(es))
	if p.Lib == nil || p.Progress == nil || len(es) == 0 {
		return out
	}
	p.caches()
	wait := p.OwnedWait
	if wait <= 0 {
		wait = ownedWait
	}
	t := time.NewTimer(wait)
	defer t.Stop()
	select {
	case <-p.startLookup(ctx, userID, es):
	case <-t.C:
	case <-ctx.Done():
	}
	for i, e := range es {
		state, known := p.owns.get(context.Background(), ownKeyOf(userID, e))
		out[i] = state == ownWatched && known || e.InLibrary && (state == ownItem || !known)
	}
	return out
}

// startLookup asks the library about the entries in the background and
// returns a channel closed when it is done. One lookup a profile at a time:
// a slow core is not asked again while it has not answered.
func (p *ProgressStore) startLookup(ctx context.Context, userID int64, es []Entry) <-chan struct{} {
	p.mu.Lock()
	defer p.mu.Unlock()
	if done := p.lookups[userID]; done != nil {
		return done
	}
	done := make(chan struct{})
	p.lookups[userID] = done
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), lookupTimeout)
	go func() {
		defer func() {
			cancel()
			p.mu.Lock()
			delete(p.lookups, userID)
			p.mu.Unlock()
			close(done)
		}()
		if err := p.lookup(ctx, userID, es); err != nil {
			log.Printf("online progress: library lookup: %v", err)
		}
	}()
	return done
}

// lookup records in owns what the library says of the entries: one call for
// the movies and one for the series it has, the episodes of each of those
// series (kept, as for a save) and one call for the progress of them all.
// What a failed call would have answered is left as it was.
func (p *ProgressStore) lookup(ctx context.Context, userID int64, es []Entry) error {
	var errs []error
	tmdb := map[string][]int64{}
	for _, e := range es {
		tmdb[e.Kind] = append(tmdb[e.Kind], int64(e.TMDBID))
	}
	has := map[string]map[int64]int64{} // no kind: its call failed
	for kind, ids := range tmdb {
		m, err := p.Lib.ItemIDsByTMDB(ctx, kind, ids)
		if err != nil && !refused(err) {
			errs = append(errs, err)
			continue
		}
		has[kind] = m
	}
	var series []int
	for id := range has["series"] {
		series = append(series, int(id))
	}
	slices.Sort(series)
	eps, err := p.seriesEpisodes(ctx, userID, series)
	errs = append(errs, err)

	var found []Entry
	var items []int64
	for _, e := range es {
		titles, ok := has[e.Kind]
		if !ok {
			continue
		}
		id, ok := titles[int64(e.TMDBID)]
		if ok && e.Kind == "series" {
			m, listed := eps[e.TMDBID]
			if !listed {
				continue
			}
			id, ok = m[[2]int{e.Season, e.Episode}]
		}
		if !ok {
			p.owns.put(ownKeyOf(userID, e), ownNoItem)
			continue
		}
		found, items = append(found, e), append(items, id)
	}
	if len(items) == 0 {
		return errors.Join(errs...)
	}
	prog, err := p.Progress.Progress(ctx, userID, items)
	if err != nil && !refused(err) {
		errs = append(errs, err)
		for _, e := range found {
			if e.InLibrary { // the item is there: enough for this one
				p.owns.put(ownKeyOf(userID, e), ownItem)
			}
		}
		return errors.Join(errs...)
	}
	for i, e := range found {
		state := ownItem
		if _, ok := prog[items[i]]; ok {
			state = ownWatched
		}
		p.owns.put(ownKeyOf(userID, e), state)
	}
	return errors.Join(errs...)
}

// seriesEpisodes is the episodes profile userID may see of each series, from
// the cache a save uses or listed now, lookupWorkers at a time; a series
// whose call failed is left out.
func (p *ProgressStore) seriesEpisodes(ctx context.Context, userID int64, series []int) (map[int]map[[2]int]int64, error) {
	var (
		mu   sync.Mutex
		wg   sync.WaitGroup
		errs []error
	)
	out := map[int]map[[2]int]int64{}
	slots := make(chan struct{}, lookupWorkers)
	for _, id := range series {
		k := epsKey{userID, id}
		if m, ok := p.eps.get(ctx, k); ok {
			mu.Lock()
			out[id] = m
			mu.Unlock()
			continue
		}
		slots <- struct{}{}
		wg.Add(1)
		go func() {
			defer func() { <-slots; wg.Done() }()
			m, err := p.episodes(ctx, userID, id, -1)
			if refused(err) {
				m, err = map[[2]int]int64{}, nil
			}
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				errs = append(errs, err)
				return
			}
			p.eps.put(k, m)
			out[id] = m
		}()
	}
	wg.Wait()
	return out, errors.Join(errs...)
}
