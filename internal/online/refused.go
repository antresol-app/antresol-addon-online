package online

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"
)

// A source may answer its playlists and refuse the media they name (its CDN
// turns this server away, for a while or for good). Such a source looks fine
// until the player asks for the first segment, so a play checks one before it
// is answered, and what was refused is not offered for refusedTTL. Nothing is
// closed to the person: the source stays in the lists and may be picked.

const (
	refusedTTL = 30 * time.Minute
	// failedTTL is the same for a source that could not open its stream: it may
	// only have been slow.
	failedTTL = 10 * time.Minute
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

// noteRefused remembers that the media of a title was refused by its source.
func (s *Service) noteRefused(rc RefContext) { s.noteFor(rc, refusedTTL) }

// noteFailed remembers a source that did not open the stream of a title: not a
// caller that went away, nor a stream no player here takes.
func (s *Service) noteFailed(ctx context.Context, rc RefContext, err error) {
	if ctx.Err() == nil && errors.Is(err, ErrSourceFailed) {
		s.noteFor(rc, failedTTL)
	}
}

func (s *Service) noteFor(rc RefContext, ttl time.Duration) {
	if rc.Source == "" {
		return
	}
	now := time.Now()
	s.fmu.Lock()
	defer s.fmu.Unlock()
	if s.refused == nil {
		s.refused = map[offerKey]time.Time{}
	}
	for k, until := range s.refused {
		if !now.Before(until) {
			delete(s.refused, k)
		}
	}
	k, until := offerKey{rc.Kind, rc.TMDBID, rc.Source}, now.Add(ttl)
	if until.After(s.refused[k]) {
		s.refused[k] = until
	}
}

// isRefused: the source's media was refused lately for this title, or for
// refusedTitles others.
func (s *Service) isRefused(k offerKey) bool {
	now := time.Now()
	s.fmu.Lock()
	defer s.fmu.Unlock()
	n := 0
	for x, until := range s.refused {
		if x.source != k.source || !now.Before(until) {
			continue
		}
		if x == k {
			return true
		}
		n++
	}
	return n >= refusedTitles
}

// CheckMedia asks for the first bytes of the first segments of an HLS stream:
// one, then the next ones at once.
// It fails, and remembers the refusal, only when the source refuses them; what
// it cannot learn in mediaCheckTime is the player's to find out.
func (s *Service) CheckMedia(ctx context.Context, r Resolved) error {
	if r.Kind != "hls" {
		return nil // its probe read media already
	}
	s.init()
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
	for depth := range mediaCheckDepth {
		body, base, status := s.checkRead(ctx, r, site, raw, depth == 0)
		if refusal(status) {
			return refused(status)
		}
		if body == nil {
			if status == 0 || depth == 0 {
				return nil
			}
			break // raw is media, and it is given
		}
		uris := firstURIs(body, base, mediaCheckSegments)
		if len(uris) == 0 || slices.ContainsFunc(uris, func(u *url.URL) bool { return s.up.isLampac(u) && !s.up.isLampac(base) }) {
			return nil // as the proxy: a source's playlist never reaches Lampac
		}
		raw, more = uris[0].String(), uris[1:]
	}
	statuses := make(chan int, len(more))
	for _, u := range more {
		go func() {
			_, _, status := s.checkRead(ctx, r, site, u.String(), false)
			statuses <- status
		}()
	}
	for range more {
		if status := <-statuses; refusal(status) {
			return refused(status)
		}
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
