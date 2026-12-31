package online

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"
)

// A source may answer its playlists and refuse the media they name (its CDN
// turns this server away, for a while or for good). Such a source looks fine
// until the player asks for the first segment, so a play checks one before it
// is answered, and what was refused is not offered for refusedTTL: longer each
// time it is refused again (refusedStep, up to refusedMax), until its media is
// given once. Nothing is closed to the person: the source stays in the lists
// and may be picked. The marks are kept across restarts.

const (
	refusedTTL = 30 * time.Minute
	// failedTTL is the same for a source that could not open its stream: it may
	// only have been slow.
	failedTTL = 10 * time.Minute
	// refusedStep is how many times longer the next refusal in a row counts,
	// up to refusedMax (failedMax for a stream that did not open: that may be
	// this server's own connection).
	refusedStep = 4
	refusedMax  = 24 * time.Hour
	failedMax   = 2 * time.Hour
	// refusedMemory: refusals further apart than this are not in a row.
	refusedMemory = 3 * 24 * time.Hour
	// maxRefused bounds the marks.
	maxRefused = 1000
	// refusedTitles is how many titles of a source must have been refused for
	// the source to be offered for none: one may only have lost its file.
	refusedTitles = 2
	// refusedEarly: a refusal later in a session is a link that grew old.
	refusedEarly = 10 * time.Minute

	mediaCheckTime  = 3 * time.Second
	mediaCheckDepth = 3 // master, media playlist, segment
	// mediaCheckSegments: a CDN that turns this server away may give the first
	// few segments and refuse the rest.
	mediaCheckSegments = 8
)

// refusal: the upstream status says the media is not given.
func refusal(status int) bool {
	switch status {
	case http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound, http.StatusGone:
		return true
	}
	return false
}

// RefusedMark is a source refused for one title (Kind and TMDBID), or for
// every title (both empty).
type RefusedMark struct {
	Kind   string `json:"kind,omitempty"`
	TMDBID int    `json:"tmdbId,omitempty"`
	Source string `json:"source"`
	// Until is when it is offered again; Times how many times in a row it was
	// refused.
	Until time.Time `json:"until"`
	Times int       `json:"times"`
}

func (m RefusedMark) key() offerKey { return offerKey{m.Kind, m.TMDBID, m.Source} }

// noteRefused remembers that the media of a title was refused by its source.
func (s *Service) noteRefused(rc RefContext) { s.noteFor(rc, refusedTTL, refusedMax) }

// noteFailed remembers a source that did not open the stream of a title: not a
// caller that went away, a stream no player here takes, nor Lampac refusing
// our account (that says nothing about the source).
func (s *Service) noteFailed(ctx context.Context, rc RefContext, err error) {
	if ctx.Err() == nil && errors.Is(err, ErrSourceFailed) && !errors.Is(err, ErrAuth) {
		s.noteFor(rc, failedTTL, failedMax)
	}
}

func (s *Service) noteFor(rc RefContext, ttl, most time.Duration) {
	if rc.Source == "" {
		return
	}
	now := s.clock()
	s.fmu.Lock()
	if s.refused == nil {
		s.refused = map[offerKey]RefusedMark{}
	}
	for k, m := range s.refused {
		if now.Sub(m.Until) >= refusedMemory {
			delete(s.refused, k)
		}
	}
	title, source := offerKey{rc.Kind, rc.TMDBID, rc.Source}, offerKey{source: rc.Source}
	s.mark(title, now, ttl, most)
	// the source itself: refused for several titles now, or again after it was
	_, again := s.refused[source]
	n := 0
	for k, m := range s.refused {
		if k.source == rc.Source && k != source && now.Before(m.Until) {
			n++
		}
	}
	if again || n >= refusedTitles {
		s.mark(source, now, ttl, most)
	}
	s.saveRefused()
}

// mark notes one more refusal of k (under fmu). One while the last still
// counts is the same refusal: it only keeps the mark from ending sooner than
// ttl from now.
func (s *Service) mark(k offerKey, now time.Time, ttl, most time.Duration) {
	m, have := s.refused[k]
	if !have && len(s.refused) >= maxRefused {
		return
	}
	if !now.Before(m.Until) {
		for range m.Times {
			ttl = min(ttl*refusedStep, most)
		}
		m.Times++
	}
	if until := now.Add(ttl); until.After(m.Until) {
		m.Until = until
	}
	m.Kind, m.TMDBID, m.Source = k.kind, k.tmdbID, k.source
	s.refused[k] = m
}

// noteGiven: the source gives the media of a title, so what was refused before
// counts no more, for this title and for the source.
func (s *Service) noteGiven(rc RefContext) {
	s.fmu.Lock()
	n := len(s.refused)
	delete(s.refused, offerKey{rc.Kind, rc.TMDBID, rc.Source})
	delete(s.refused, offerKey{source: rc.Source})
	if len(s.refused) == n {
		s.fmu.Unlock()
		return
	}
	s.saveRefused()
}

// isRefused: the source's media was refused lately for this title, or for so
// many others that the source is not offered at all.
func (s *Service) isRefused(k offerKey) bool {
	now := s.clock()
	s.fmu.Lock()
	defer s.fmu.Unlock()
	return now.Before(s.refused[k].Until) || now.Before(s.refused[offerKey{source: k.source}].Until)
}

// Refused: the source is not to be taken for the title by itself now.
func (s *Service) Refused(kind string, tmdbID int, source string) bool {
	s.init()
	return s.isRefused(offerKey{kind, tmdbID, source})
}

// loadRefused reads the saved marks (init).
func (s *Service) loadRefused() {
	if s.LoadRefused == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	marks, err := s.LoadRefused(ctx)
	if err != nil {
		s.log().Warn("online: saved refusals do not read; the next plays teach them again", "err", err)
		return
	}
	now := s.clock()
	s.fmu.Lock()
	defer s.fmu.Unlock()
	if s.refused == nil {
		s.refused = map[offerKey]RefusedMark{}
	}
	for _, m := range marks {
		if _, have := s.refused[m.key()]; have || m.Times < 1 || !balanserRe.MatchString(m.Source) ||
			now.Sub(m.Until) >= refusedMemory || m.Until.Sub(now) > refusedMax || len(s.refused) >= maxRefused {
			continue
		}
		s.refused[m.key()] = m
	}
}

// saveRefused saves the marks in the background and unlocks fmu, which the
// caller holds; a save older than the last one saved is dropped.
func (s *Service) saveRefused() {
	s.fver++
	ver, marks := s.fver, slices.Collect(maps.Values(s.refused))
	s.fmu.Unlock()
	if s.SaveRefused == nil {
		return
	}
	go func() {
		s.fsmu.Lock()
		defer s.fsmu.Unlock()
		if ver <= s.fsaved {
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := s.SaveRefused(ctx, marks); err != nil {
			s.log().Warn("online: refusals not saved", "err", err)
			return
		}
		s.fsaved = ver
	}()
}

// CheckMedia asks for the first bytes of the first segments of an HLS stream:
// one, then the next ones at once. A stream that is one file is checked for a
// substitute (checkFile).
// It fails, and remembers the refusal, only when the source refuses them; what
// it cannot learn in mediaCheckTime is the player's to find out.
func (s *Service) CheckMedia(ctx context.Context, r Resolved) error {
	s.init()
	if r.Kind != "hls" {
		return s.checkFile(ctx, r)
	}
	ctx, cancel := context.WithTimeout(ctx, mediaCheckTime)
	defer cancel()
	site := r.CookieSite
	if site == "" {
		site = siteOfURL(r.URL)
	}
	refused := func(status int) error {
		s.noteRefused(r.Ctx)
		s.log().Info("online: media refused", "source", r.Ctx.Source, "status", status)
		return fmt.Errorf("%w: the media is refused, HTTP %d", ErrSourceFailed, status)
	}
	raw := r.URL
	var more []*url.URL // the playlist's URIs after raw
	media := false      // raw is media, and it was given
	for depth := range mediaCheckDepth {
		body, base, status := s.checkRead(ctx, r, site, raw, depth == 0)
		if refusal(status) {
			return refused(status)
		}
		if body == nil {
			if status == 0 || depth == 0 {
				return nil
			}
			media = status < 300
			break // raw is media, or its server is in trouble
		}
		uris := firstURIs(body, base, mediaCheckSegments)
		if len(uris) == 0 || slices.ContainsFunc(uris, func(u *url.URL) bool { return s.up.isLampac(u) && !s.up.isLampac(base) }) {
			return nil // as the proxy: a source's playlist never reaches Lampac
		}
		raw, more = uris[0].String(), uris[1:]
	}
	given := media
	statuses := make(chan int, len(more))
	for _, u := range more {
		go func() {
			_, _, status := s.checkRead(ctx, r, site, u.String(), false)
			statuses <- status
		}()
	}
	for range more {
		status := <-statuses
		if refusal(status) {
			return refused(status)
		}
		given = given && status != 0 && status < 300
	}
	if given {
		s.noteGiven(r.Ctx)
	}
	return nil
}

// checkRead reads raw as the proxy would: a playlist whole, of anything else
// only the first bytes (body nil then). The root is the probe's read when it
// was kept. Status 0: no answer.
func (s *Service) checkRead(ctx context.Context, r Resolved, site, raw string, root bool) (body []byte, base *url.URL, status int) {
	if root && r.root != nil {
		select {
		case <-r.root.done:
			if r.root.b != nil {
				return r.root.b, r.root.base, http.StatusOK
			}
		case <-ctx.Done():
			return nil, nil, 0
		}
	}
	h := r.Headers.Clone()
	if h == nil {
		h = http.Header{}
	}
	h = forSite(h, site, raw).Clone()
	if !m3u8Path(raw) {
		h.Set("Range", fmt.Sprintf("bytes=0-%d", probeBytes-1))
	}
	resp, err := s.up.get(ctx, raw, h)
	if err != nil {
		return nil, nil, 0
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusPartialContent {
		return nil, nil, resp.StatusCode
	}
	head := make([]byte, probeBytes)
	n, _ := io.ReadFull(resp.Body, head)
	head = head[:n]
	if !isPlaylist(head) {
		return nil, nil, resp.StatusCode
	}
	// the first URI is near the top: no need of the rest
	rest, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	return append(head, rest...), resp.Request.URL, resp.StatusCode
}

// firstURIs are the first n lines of a playlist that are URIs.
func firstURIs(body []byte, base *url.URL, n int) []*url.URL {
	var out []*url.URL
	if base == nil {
		return nil
	}
	for line := range strings.Lines(string(body)) {
		if line = strings.TrimSpace(line); line == "" || line[0] == '#' {
			continue
		}
		u, _, ok := resolveURI(base, line)
		if !ok {
			break
		}
		if out = append(out, u); len(out) == n {
			break
		}
	}
	return out
}
