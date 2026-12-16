package online

import (
	"context"
	"errors"
	"maps"
	"time"
)

// A source that answers {"rch": true} works only through a Lampa client's
// own connection (Lampac's remote client helper), which Antresol never
// has: every call to it fails. /lite/events does not always say so in
// advance (its "rch" names the sources configured for it, not the ones
// that turn to it on their own), so the answer itself is what tells: such
// a source is left out of every list of this Lampac for rchTTL, then
// offered again (a Lampac's setup may change).

// rchTTL is how long a source that needed a Lampa client stays hidden.
const rchTTL = 24 * time.Hour

// maxRch bounds the sources remembered as needing a Lampa client.
const maxRch = 1000

// needsClient: source id answered lately that it needs a Lampa client.
func (s *Service) needsClient(id string) bool {
	s.rmu.Lock()
	defer s.rmu.Unlock()
	at, ok := s.rch[id]
	return ok && s.since(at) < rchTTL
}

// noteRch remembers that source id needed a Lampa client when err says
// so, and saves the marks (in the background).
func (s *Service) noteRch(id string, err error) {
	if !errors.Is(err, errNeedsClient) || !balanserRe.MatchString(id) {
		return
	}
	s.rmu.Lock()
	if s.rch == nil {
		s.rch = map[string]time.Time{}
	}
	now := s.clock()
	for k, at := range s.rch {
		if s.since(at) >= rchTTL {
			delete(s.rch, k)
		}
	}
	if _, have := s.rch[id]; !have && len(s.rch) >= maxRch {
		s.rmu.Unlock()
		return
	}
	s.rch[id] = now
	s.rver++
	ver, snap := s.rver, maps.Clone(s.rch)
	s.rmu.Unlock()
	s.log().Info("online: source needs a Lampa client; hidden for a day", "source", id)
	s.saveRch(snap, ver)
}

// withoutRch is in without the sources that need a Lampa client (a new
// slice when one is dropped: in may be the cache's).
func (s *Service) withoutRch(in []Source) []Source {
	for i, src := range in {
		if s.needsClient(src.ID) {
			out := append([]Source{}, in[:i]...)
			for _, x := range in[i+1:] {
				if !s.needsClient(x.ID) {
					out = append(out, x)
				}
			}
			return out
		}
	}
	return in
}

// loadRch reads the saved marks (init): the fresh ones only, never over
// what this process learned already.
func (s *Service) loadRch() {
	if s.LoadRch == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	marks, err := s.LoadRch(ctx)
	if err != nil {
		s.log().Warn("online: saved Lampa-client sources do not read; their first answers teach them again", "err", err)
		return
	}
	s.rmu.Lock()
	defer s.rmu.Unlock()
	if s.rch == nil {
		s.rch = map[string]time.Time{}
	}
	for id, at := range marks {
		if _, have := s.rch[id]; !have && balanserRe.MatchString(id) && s.since(at) < rchTTL && len(s.rch) < maxRch {
			s.rch[id] = at
		}
	}
}

// saveRch saves the marks of revision ver, in the background; a save
// older than the last one saved is dropped.
func (s *Service) saveRch(marks map[string]time.Time, ver uint64) {
	if s.SaveRch == nil {
		return
	}
	go func() {
		s.rsmu.Lock()
		defer s.rsmu.Unlock()
		if ver <= s.rsaved {
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := s.SaveRch(ctx, marks); err != nil {
			s.log().Warn("online: Lampa-client sources not saved", "err", err)
			return
		}
		s.rsaved = ver
	}()
}

func (s *Service) clock() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

func (s *Service) since(t time.Time) time.Duration { return s.clock().Sub(t) }
