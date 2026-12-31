package online

import (
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
)

// A source may answer for a video with a substitute: one and the same MP4 for
// every episode, and for the films it may not show. Nothing fails, so it is
// told by the file itself: its size and the hash of its first bytes (the
// fingerprint). A file the source gave for two episodes of a title far apart,
// or for three titles, is a substitute. Two titles may share one honestly (a
// search that matched the wrong film, an entry listed twice).
// A play of an episode is compared with another one of its season, unless the
// source proved good lately; the substitutes found are remembered, so that a
// film, which has nothing to be compared with, is caught as well. The play
// then fails as a refused source does (refused.go), for a shorter time: such a
// source is often good again in some hours. An HLS stream is not looked at.

const (
	fingerprintBytes = 64 << 10
	// printReadTime bounds reading those bytes once the probe answered.
	printReadTime = 3 * time.Second

	substituteTTL = 30 * time.Minute
	substituteMax = 2 * time.Hour
	// provenTTL: how long after a source's file differed from another
	// episode's no other episode is asked about.
	provenTTL = 30 * time.Minute
	// printMemory: a file not met for this long is forgotten.
	printMemory = 30 * 24 * time.Hour
	// maxPrints bounds the files remembered.
	maxPrints = 1000
	// sharedTitles is how many titles make a file a substitute, and
	// maxVideos how many videos of one that is not are kept: those of the
	// titles short of it, two neighbouring episodes each.
	sharedTitles = 3
	maxVideos    = 2 * (sharedTitles - 1)
)

// Video is what a file was given for: a film (no season and episode) or an
// episode. Its voice-overs are the same video.
type Video struct {
	Kind    string `json:"kind"`
	TMDBID  int    `json:"tmdbId"`
	Season  int    `json:"season,omitempty"`
	Episode int    `json:"episode,omitempty"`
}

// sameTitle: v and w are videos of one title.
func (v Video) sameTitle(w Video) bool { return v.Kind == w.Kind && v.TMDBID == w.TMDBID }

// substituteFor: a file given for the videos in was and now for v is a
// substitute: two episodes of one title in different seasons, or two or more
// apart (neighbours may be one double episode), or sharedTitles titles.
func substituteFor(was []Video, v Video) bool {
	titles := []Video{v}
	for _, w := range was {
		if w.sameTitle(v) && (w.Season != v.Season || max(w.Episode-v.Episode, v.Episode-w.Episode) >= 2) {
			return true
		}
		if !slices.ContainsFunc(titles, w.sameTitle) {
			titles = append(titles, w)
		}
	}
	return len(titles) >= sharedTitles
}

// PrintMark is what is remembered of a file a source gave.
type PrintMark struct {
	Source string `json:"source"`
	Print  string `json:"print"`
	// Videos it was given for, at most maxVideos (none once it is a
	// substitute).
	Videos []Video `json:"videos,omitempty"`
	// Good: it differed from another episode's file (of each title in
	// Videos: a title new to it clears this).
	Good       bool      `json:"good,omitempty"`
	Substitute bool      `json:"substitute,omitempty"`
	At         time.Time `json:"at"`
}

type printKey struct{ source, print string }

// printRead is the fingerprint of a file being read after its probe
// answered: v ("": none) once done is closed.
type printRead struct {
	done chan struct{}
	v    string
	// keep detaches the read from the probe's context, as rootRead's.
	keep func() bool
}

func (p *printRead) wait(ctx context.Context) string {
	if p == nil {
		return ""
	}
	select {
	case <-p.done:
		return p.v
	case <-ctx.Done():
		return ""
	}
}

// streamSize is the whole size of the file resp answers from its start (0:
// not said).
func streamSize(resp *http.Response) int64 {
	if resp.StatusCode == http.StatusOK {
		return max(resp.ContentLength, 0)
	}
	span, total, ok := strings.Cut(strings.TrimPrefix(resp.Header.Get("Content-Range"), "bytes "), "/")
	if !ok || !strings.HasPrefix(span, "0-") {
		return 0
	}
	n, err := strconv.ParseInt(total, 10, 64)
	if err != nil {
		return 0
	}
	return max(n, 0)
}

// readPrint reads the rest of the fingerprinted bytes after head ("": they
// did not all come).
func readPrint(body io.Reader, head []byte, size int64) string {
	b := make([]byte, min(size, fingerprintBytes))
	n := copy(b, head)
	if _, err := io.ReadFull(body, b[n:]); err != nil {
		return ""
	}
	return fmt.Sprintf("%d-%x", size, sha256.Sum256(b))
}

// otherEpisode reads the fingerprint of another episode of the season lv
// lists, two or more away from rc's, in the same quality: the nearest, the
// earlier of two (nil: the season has none).
func (s *Service) otherEpisode(lv Level, rc RefContext, user int64, quality string) func(context.Context) (string, Video, bool) {
	best, far := -1, 0
	for i, e := range lv.Episodes {
		d := max(e.Episode-rc.Episode, rc.Episode-e.Episode)
		if e.Season != rc.Season || e.Unsupported || d < 2 {
			continue
		}
		if best < 0 || d < far || (d == far && e.Episode < rc.Episode) {
			best, far = i, d
		}
	}
	if rc.Episode <= 0 || best < 0 {
		return nil
	}
	item := lv.play[best]
	v := Video{Kind: rc.Kind, TMDBID: rc.TMDBID, Season: rc.Season, Episode: lv.Episodes[best].Episode}
	return func(ctx context.Context) (string, Video, bool) {
		p := s.printOf(ForUser(ctx, user), rc, item, quality)
		return p, v, p != ""
	}
}

// printOf resolves an entry far enough to read the fingerprint of its MP4 in
// quality, within ctx ("": not learnt).
func (s *Service) printOf(ctx context.Context, rc RefContext, item PlayItem, quality string) string {
	if item.Method == "call" {
		type answer struct {
			item PlayItem
			err  error
		}
		ch := make(chan answer, 1)
		// not ended with ctx: Lampac would be taken for unreachable, and
		// the answer is kept for the play of that episode
		go func(link string) {
			v, err := s.call(context.WithoutCancel(ctx), link, rc)
			ch <- answer{v, err}
		}(item.URLs[0])
		select {
		case a := <-ch:
			if a.err != nil {
				return ""
			}
			if len(a.item.Headers) == 0 {
				a.item.Headers = item.Headers
			}
			item = a.item
		case <-ctx.Done():
			return ""
		}
	}
	urls := item.URLs
	if quality != "" || len(item.Qualities) > 0 {
		i := indexOf(item.Qualities, quality)
		if i < 0 {
			return ""
		}
		urls = item.Qualities[i].URLs
	}
	h, site := sanitizeHeaders(item.Headers), itemSite(item)
	for _, raw := range urls {
		if isMPD(raw) || len(s.up.clean(raw)) > maxLongURL {
			continue
		}
		pr, err := s.probe(ctx, raw, forSite(s.withReferer(h, raw), site, raw))
		if err != nil {
			continue
		}
		return pr.print.wait(ctx)
	}
	return ""
}

// itemSite is the source's own site, that of its default stream: its Cookie
// goes there only.
func itemSite(item PlayItem) string {
	switch {
	case len(item.URLs) > 0:
		return siteOfURL(item.URLs[0])
	case len(item.Qualities) > 0 && len(item.Qualities[0].URLs) > 0:
		return siteOfURL(item.Qualities[0].URLs[0])
	}
	return ""
}

// checkFile is CheckMedia of a stream that is one file (its probe read media
// already): it fails when the file is a substitute, and what it cannot learn
// in mediaCheckTime is taken for good.
func (s *Service) checkFile(ctx context.Context, r Resolved) error {
	ctx, cancel := context.WithTimeout(ctx, mediaCheckTime)
	defer cancel()
	rc := r.Ctx
	if p := r.print.wait(ctx); p != "" && rc.Source != "" {
		v := Video{Kind: rc.Kind, TMDBID: rc.TMDBID, Season: rc.Season, Episode: rc.Episode}
		substitute, good := s.seePrint(rc.Source, p, v)
		doubt := false // the other episode's file is a substitute
		if !substitute && !good && r.other != nil && !s.provenLately(rc.Source) {
			if op, ov, ok := r.other(ctx); ok {
				otherSubstitute, _ := s.seePrint(rc.Source, op, ov)
				switch {
				case op == p:
					substitute = true
				case otherSubstitute:
					doubt = true
				default:
					s.noteProven(rc.Source, p)
					good = true
				}
			}
		}
		if substitute {
			s.noteSubstitute(rc)
			return fmt.Errorf("%w: a substitute video", ErrSourceFailed)
		}
		if !good && (doubt || s.substitutedLately(rc.Source)) {
			return nil // nothing says it is good again: the marks stay
		}
	}
	s.noteGiven(rc)
	return nil
}

// seePrint remembers that source gave the file p for v, and says whether it is
// a substitute, else whether it is known good for v.
func (s *Service) seePrint(source, p string, v Video) (substitute, good bool) {
	now := s.clock()
	k := printKey{source, p}
	s.pmu.Lock()
	m, have := s.prints[k]
	if !have || now.Sub(m.At) >= printMemory {
		m = PrintMark{Source: source, Print: p}
	}
	changed := now.Sub(m.At) >= 24*time.Hour // so that a file still met is not forgotten
	switch {
	case m.Substitute:
	case substituteFor(m.Videos, v):
		m.Substitute, m.Good, m.Videos, changed = true, false, nil, true
	case !slices.Contains(m.Videos, v):
		// what told it good of one title says nothing of the next
		m.Good = m.Good && slices.ContainsFunc(m.Videos, v.sameTitle)
		m.Videos, changed = append(slices.Clip(m.Videos), v), true
	}
	substitute, good = m.Substitute, m.Good && slices.Contains(m.Videos, v)
	if !changed {
		s.pmu.Unlock()
		return substitute, good
	}
	m.At = now
	if s.prints == nil {
		s.prints = map[printKey]PrintMark{}
	}
	if _, have := s.prints[k]; !have && len(s.prints) >= maxPrints {
		s.evictPrint()
	}
	s.prints[k] = m
	s.savePrints()
	return substitute, good
}

// evictPrint forgets the file not met the longest, a substitute only when
// all are (under pmu).
func (s *Service) evictPrint() {
	var out printKey
	var was PrintMark
	for k, m := range s.prints {
		if was.Source == "" || (was.Substitute && !m.Substitute) || (was.Substitute == m.Substitute && m.At.Before(was.At)) {
			out, was = k, m
		}
	}
	delete(s.prints, out)
}

// noteProven: the file p of source differed from another episode's.
func (s *Service) noteProven(source, p string) {
	now := s.clock()
	s.pmu.Lock()
	if s.proven == nil {
		s.proven = map[string]time.Time{}
	}
	s.proven[source] = now
	k := printKey{source, p}
	m, have := s.prints[k]
	if !have || m.Good || m.Substitute {
		s.pmu.Unlock()
		return
	}
	m.Good = true
	s.prints[k] = m
	s.savePrints()
}

func (s *Service) provenLately(source string) bool {
	now := s.clock()
	s.pmu.Lock()
	defer s.pmu.Unlock()
	t, ok := s.proven[source]
	return ok && now.Sub(t) < provenTTL
}

// substitutedLately: the source gave a substitute, and nothing has proved it
// good since.
func (s *Service) substitutedLately(source string) bool {
	now := s.clock()
	s.pmu.Lock()
	defer s.pmu.Unlock()
	t, ok := s.substituted[source]
	_, proven := s.proven[source]
	return ok && !proven && now.Sub(t) < substituteMax
}

// noteSubstitute marks the source that gave a substitute for rc.
func (s *Service) noteSubstitute(rc RefContext) {
	now := s.clock()
	s.pmu.Lock()
	if s.substituted == nil {
		s.substituted = map[string]time.Time{}
	}
	s.substituted[rc.Source] = now
	delete(s.proven, rc.Source)
	s.pmu.Unlock()
	s.log().Info("online: a substitute video", "source", rc.Source)
	s.noteFor(rc, substituteTTL, substituteMax)
}

// loadPrints reads the saved files (init).
func (s *Service) loadPrints() {
	if s.LoadPrints == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	marks, err := s.LoadPrints(ctx)
	if err != nil {
		s.log().Warn("online: saved fingerprints do not read; the next plays teach them again", "err", err)
		return
	}
	now := s.clock()
	s.pmu.Lock()
	defer s.pmu.Unlock()
	if s.prints == nil {
		s.prints, s.substituted = map[printKey]PrintMark{}, map[string]time.Time{}
	}
	for _, m := range marks {
		if !balanserRe.MatchString(m.Source) || m.Print == "" || len(m.Print) > 100 || len(m.Videos) > maxVideos ||
			now.Sub(m.At) >= printMemory || len(s.prints) >= maxPrints {
			continue
		}
		s.prints[printKey{m.Source, m.Print}] = m
		if m.Substitute && m.At.After(s.substituted[m.Source]) {
			s.substituted[m.Source] = m.At
		}
	}
}

// savePrints saves the files in the background and unlocks pmu, which the
// caller holds; a save older than the last one saved is dropped.
func (s *Service) savePrints() {
	if s.SavePrints == nil {
		s.pmu.Unlock()
		return
	}
	s.pver++
	ver, marks := s.pver, slices.Collect(maps.Values(s.prints))
	s.pmu.Unlock()
	go func() {
		s.psmu.Lock()
		defer s.psmu.Unlock()
		if ver <= s.psaved {
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := s.SavePrints(ctx, marks); err != nil {
			s.log().Warn("online: fingerprints not saved", "err", err)
			return
		}
		s.psaved = ver
	}()
}
