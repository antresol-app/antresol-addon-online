package online

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/antresol-app/antresol/addonkit"
)

// The offers of ways.offers: per source of a title, the file it would play —
// a film's or the asked episode — with a play ref x/app/run takes as it is.
// Asking walks the sources' levels (cached as for the sheet) and resolves no
// stream: nothing is probed, opened or written.

const (
	wayID     = "watch" // the way of x/app (internal/api/app.go)
	maxOffers = 5
	// maxWaySources is how many sources one lookup asks, the remembered one
	// first: a title has a dozen or more.
	maxWaySources = 6
	// waySlotsPerUser: one profile's offers walk so many sources at a time, of
	// its callsPerUser: a source that never answers does not hold up the rest,
	// and what the person clicks has a slot left.
	waySlotsPerUser = callsPerUser - 1
	// wayHeadStart is how long the remembered source is asked alone: the
	// quickest of the others would else be what Play starts.
	wayHeadStart   = 3 * time.Second
	wayBudget      = 45 * time.Second
	defaultWayWait = 1200 * time.Millisecond

	wayTTL     = 5 * time.Minute
	wayNoneTTL = time.Minute
	wayFailTTL = 30 * time.Second
	maxWayKept = 500
)

// WayQuery is what WayOffers asks about.
type WayQuery struct {
	Kind   string
	TMDBID int
	// Season and Episode are a series' episode (0, 0: a film).
	Season, Episode int
	// Advance: go on to the episode a source lists after it (it was watched
	// to the end).
	Advance bool
	// Source and Voice are the profile's remembered choices of the title.
	Source, Voice string
	// Langs are the profile's audio languages, best first.
	Langs []string
	// New: a series' episode the profile has not begun: it starts in the voice
	// the profile goes on with (Habit, which WayOffers asks the server for).
	New   bool
	Habit string
}

// wayKey is one profile's question: what its limits and choices lead the walk
// to is part of it.
type wayKey struct {
	user                 int64
	maxRating            string
	kind                 string
	tmdbID               int
	season, episode      int
	advance              bool
	source, voice, langs string
	habit                string
}

// wayItem is a file or episode a source would play, before the viewer's
// limits.
type wayItem struct {
	order        int // the source's place in the lookup
	source, name string
	label        string // the quality the source's name claims
	ref          string // the signed ref of the file
	voice        string
	qualities    []string
	maxQuality   string
	ns, ne       int
	last         bool // the source lists no episode after it
	recalled     bool // its file is in the remembered voice-over
	habit        bool // it is in the voice the profile goes on with
}

type wayLook struct {
	done chan struct{}

	mu      sync.Mutex
	items   []wayItem
	expires time.Time // zero while it goes on
}

// WayOffers is what the sources of a title offer u, at most maxOffers. It
// waits at most `wait` (0: 1.2 s) and returns what is found by then; more: the
// lookup, one per question, goes on after the call and keeps what it finds.
func (s *Service) WayOffers(ctx context.Context, u User, q WayQuery, wait time.Duration) (offers []addonkit.Offer, more bool) {
	if !s.on() || u.IsKid || !validKind(q.Kind) || q.TMDBID <= 0 {
		return nil, false
	}
	s.init()
	if wait <= 0 {
		wait = defaultWayWait
	}
	if q.Kind == "series" && q.New {
		// asked with no names: only whether there is one, and which
		q.Habit = s.habitName(ctx, u.HistoryUser().ID, q.TMDBID)
	}
	look := s.wayLook(ctx, u, q)
	t := time.NewTimer(wait)
	defer t.Stop()
	select {
	case <-look.done:
	case <-t.C:
	case <-ctx.Done():
	}
	more = true
	select {
	case <-look.done:
		more = false
	default:
	}
	look.mu.Lock()
	items := slices.Clone(look.items)
	look.mu.Unlock()
	items = slices.DeleteFunc(items, func(it wayItem) bool { return s.isRefused(offerKey{q.Kind, q.TMDBID, it.source}) })
	return shapeOffers(q, u.MaxHeight, items), more
}

// wayLook is the lookup of u's question: the one going on or kept, else a new
// one.
func (s *Service) wayLook(ctx context.Context, u User, q WayQuery) *wayLook {
	k := wayKey{u.ID, u.MaxRating, q.Kind, q.TMDBID, q.Season, q.Episode, q.Advance, q.Source, q.Voice, strings.Join(q.Langs, ","), q.Habit}
	now := time.Now()
	s.wmu.Lock()
	defer s.wmu.Unlock()
	if l := s.ways[k]; l != nil {
		l.mu.Lock()
		stale := !l.expires.IsZero() && !now.Before(l.expires)
		l.mu.Unlock()
		if !stale {
			return l
		}
	}
	if s.ways == nil || len(s.ways) >= maxWayKept {
		s.ways = map[wayKey]*wayLook{}
	}
	l := &wayLook{done: make(chan struct{})}
	s.ways[k] = l
	q.Langs = slices.Clone(q.Langs)
	s.offerWG.Add(1)
	go s.runWays(context.WithoutCancel(ctx), u, q, l)
	return l
}

func (s *Service) runWays(ctx context.Context, u User, q WayQuery, l *wayLook) {
	defer s.offerWG.Done()
	ctx, cancel := context.WithTimeout(ctx, wayBudget)
	defer cancel()
	err := s.findWays(ctx, u, q, l)
	l.mu.Lock()
	ttl := wayTTL
	switch {
	case len(l.items) > 0:
	case err != nil:
		ttl = wayFailTTL
	default:
		ttl = wayNoneTTL
	}
	l.expires = time.Now().Add(ttl)
	l.mu.Unlock()
	close(l.done)
}

// findWays asks the title's sources into l, waySlotsPerUser at a time, the
// remembered one ahead of the rest; an error says nothing was learnt for want
// of an answer.
func (s *Service) findWays(ctx context.Context, u User, q WayQuery, l *wayLook) error {
	// slot runs fn as one of this profile's offers walks
	slot := func(fn func() error) error {
		release, err := s.waySlots.acquire(ctx, u.ID)
		if err != nil {
			return err
		}
		defer release()
		return fn()
	}
	var srcs []Source
	if err := slot(func() (err error) {
		srcs, err = s.Sources(ctx, u, q.Kind, q.TMDBID)
		return err
	}); err != nil {
		return err
	}
	srcs = slices.DeleteFunc(slices.Clone(srcs), func(x Source) bool { return s.isRefused(offerKey{q.Kind, q.TMDBID, x.ID}) })
	slices.SortStableFunc(srcs, func(a, b Source) int {
		switch {
		case a.ID == q.Source && b.ID != q.Source:
			return -1
		case b.ID == q.Source && a.ID != q.Source:
			return 1
		}
		return 0
	})
	var (
		wg     sync.WaitGroup
		mu     sync.Mutex
		failed error
	)
	ask := func(i int, src Source) {
		k := offerKey{q.Kind, q.TMDBID, src.ID}
		if _, miss := s.offerMiss.get(ctx, k); miss {
			return
		}
		var items []wayItem
		err := slot(func() (err error) {
			items, err = s.wayItems(ctx, u, q, src)
			return err
		})
		if err != nil {
			if ctx.Err() == nil && (errors.Is(err, errBusy) || errors.Is(err, ErrNothing)) {
				return
			}
			if ctx.Err() == nil {
				s.offerMiss.putFor(k, struct{}{}, offerMissTTL)
			}
			mu.Lock()
			failed = err
			mu.Unlock()
			return
		}
		for j := range items {
			items[j].order, items[j].source, items[j].name, items[j].label = i, src.ID, src.Name, src.Quality
		}
		l.mu.Lock()
		l.items = append(l.items, items...)
		l.mu.Unlock()
	}
	for i, src := range srcs[:min(len(srcs), maxWaySources)] {
		done := make(chan struct{})
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer close(done)
			ask(i, src)
		}()
		if i == 0 && src.ID == q.Source {
			select {
			case <-done:
			case <-time.After(wayHeadStart):
			case <-ctx.Done():
			}
		}
	}
	wg.Wait()
	return failed
}

// langRank: the profile's languages in their order, then an unknown one, then
// a foreign one.
func langRank(lang string, langs []string) int {
	if lang == "" {
		return len(langs)
	}
	if i := slices.Index(langs, lang); i >= 0 {
		return i
	}
	return len(langs) + 1
}

// wayVoice is the voice-over tab to look at: the remembered one, else one in a
// better language of the profile's than the tab the source opens.
func wayVoice(voices []Choice, q WayQuery) (Choice, bool) {
	active := len(q.Langs)
	for _, v := range voices {
		if q.Voice != "" && v.Name == q.Voice {
			return v, true
		}
		if v.Active {
			active = langRank(readVoice(v.Name).Lang, q.Langs)
		}
	}
	var best Choice
	found := false
	for _, v := range voices {
		if r := langRank(readVoice(v.Name).Lang, q.Langs); r < active {
			best, active, found = v, r, true
		}
	}
	return best, found
}

// wayItems walks one source down to what it would play: the film's files, or
// the asked episode, in the voice the profile goes on with where that one has
// the episode.
func (s *Service) wayItems(ctx context.Context, u User, q WayQuery, src Source) ([]wayItem, error) {
	if q.Habit != "" {
		items, taken, err := s.walkSource(ctx, u, q, src, true)
		if err != nil || !taken || len(items) > 0 {
			return items, err
		}
	}
	items, _, err := s.walkSource(ctx, u, q, src, false)
	return items, err
}

// walkSource goes down one source. useHabit: its habitual voice's tab, when
// it has one, is the one taken (habit says it was).
func (s *Service) walkSource(ctx context.Context, u User, q WayQuery, src Source, useHabit bool) (_ []wayItem, habit bool, _ error) {
	lv, err := s.Browse(ctx, u, src.Ref)
	if err != nil {
		return nil, false, err
	}
	switched := false
	for range 4 { // voice, season, and the voice of a season
		if lv.Level == "pick" {
			return nil, habit, nil // the person picks the match
		}
		if !switched {
			v, ok := wayVoice(lv.Voices, q)
			if useHabit && len(lv.Voices) > 0 {
				if _, i := s.Habit(ctx, u.HistoryUser().ID, q.TMDBID, ChoiceNames(lv.Voices)); i >= 0 {
					v, ok, habit = lv.Voices[i], true, true
				}
			}
			if ok {
				switched = true
				if !v.Active {
					if lv, err = s.Browse(ctx, u, v.Ref); err != nil {
						return nil, habit, err
					}
					continue
				}
			}
		}
		if lv.Level != "seasons" {
			break
		}
		at := slices.IndexFunc(lv.Seasons, func(se Season) bool { return se.Number == q.Season })
		if q.Kind != "series" || at < 0 {
			return nil, habit, nil
		}
		if lv, err = s.Browse(ctx, u, lv.Seasons[at].Ref); err != nil {
			return nil, habit, err
		}
	}
	switch {
	case lv.Level == "episodes" && q.Kind == "series":
		at := slices.IndexFunc(lv.Episodes, func(e Episode) bool {
			return e.Episode == q.Episode && (e.Season == q.Season || e.Season == 0)
		})
		if at < 0 || (habit && q.Advance && at+1 >= len(lv.Episodes)) {
			return nil, habit, nil
		}
		if q.Advance && at+1 < len(lv.Episodes) {
			at++
		}
		e := lv.Episodes[at]
		if e.Unsupported {
			return nil, habit, nil
		}
		it := wayItem{ref: e.Ref, qualities: e.Qualities, maxQuality: e.MaxQuality, habit: habit}
		if _, rc, err := s.Refs.Open(e.Ref); err == nil {
			it.voice = rc.Voice
		}
		if at+1 < len(lv.Episodes) {
			it.ns, it.ne = lv.Episodes[at+1].Season, lv.Episodes[at+1].Episode
		} else {
			it.last = true
		}
		return []wayItem{it}, habit, nil
	case lv.Level == "movie" && q.Kind == "movie":
		tab := ""
		if i := slices.IndexFunc(lv.Voices, func(v Choice) bool { return v.Active }); i >= 0 {
			tab = lv.Voices[i].Name
		}
		var out []wayItem
		for _, f := range lv.Files {
			if f.Unsupported {
				continue
			}
			voice := cmp.Or(f.Voice, tab)
			// a file's name is its voice-over only when it reads as one (else
			// it may be the film's title)
			if i := readVoice(f.Name); voice == "" && (i.Dub != "" || i.Original) {
				voice = f.Name
			}
			// recalled: matched by the name a remembered choice is kept by
			out = append(out, wayItem{ref: f.Ref, voice: voice, qualities: f.Qualities, maxQuality: f.MaxQuality,
				recalled: q.Voice != "" && FileVoice(f) == q.Voice})
		}
		return out, habit, nil
	}
	return nil, habit, nil
}

// picture is a quality as a label names it: «1080p», «4K», «2160p HDR».
type picture struct {
	name   string // the source's own name of it ("": the file lists none)
	height int
	hdr    bool
}

func readQuality(label string) picture {
	p := picture{hdr: strings.Contains(strings.ToLower(label), "hdr")}
	if f := strings.Fields(label); len(f) > 0 {
		if h := qualityHeight(f[0]); h > 0 && h <= 4320 {
			p.height = h
		}
	}
	return p
}

// pictures are the qualities of an item within maxHeight (0: any); when all
// are taller, the lowest.
func (it wayItem) pictures(maxHeight int) []picture {
	var all []picture
	for _, name := range it.qualities {
		p := readQuality(name)
		if len(name) <= MaxQualityName {
			p.name = name
		}
		all = append(all, p)
	}
	if len(all) == 0 {
		p := readQuality(it.maxQuality)
		if p.height == 0 {
			p = readQuality(it.label)
		}
		all = []picture{p}
	}
	if maxHeight <= 0 {
		return all
	}
	low := slices.MinFunc(all, func(a, b picture) int { return cmp.Compare(a.height, b.height) }).height
	return slices.DeleteFunc(all, func(p picture) bool { return p.height > max(maxHeight, low) })
}

// wayClass is the server's resolution class of a height.
func wayClass(height int) int {
	switch {
	case height <= 0:
		return 0
	case height >= 1700:
		return 2160
	case height >= 1260:
		return 1440
	case height >= 900:
		return 1080
	case height >= 600:
		return 720
	}
	return 480
}

type wayOffer struct {
	addonkit.Offer
	source                 string
	rem, lang, kind, order int
	class                  int
}

var kindRank = map[string]int{addonkit.OfferDub: 0, addonkit.OfferMultiVoice: 1, addonkit.OfferSingleVoice: 2, "": 3}

// shapeOffers is at most maxOffers of items: the remembered source and voice
// first, then the profile's languages, then the better picture, then the
// sources' order; one of every resolution class there is, then other sources.
func shapeOffers(q WayQuery, maxHeight int, items []wayItem) []addonkit.Offer {
	var all []wayOffer
	for _, it := range items {
		v := readVoice(it.voice)
		sameSource := q.Source != "" && it.source == q.Source
		sameVoice := q.Voice != "" && (it.recalled || it.voice == q.Voice)
		rem := 3
		switch {
		case it.habit:
			rem = -1
		case sameSource && (sameVoice || q.Voice == ""):
			rem = 0
		case sameSource:
			rem = 1
		case sameVoice:
			rem = 2
		}
		for _, p := range it.pictures(maxHeight) {
			ref := PlayRef{K: RefPlay, R: it.ref, Q: p.name, NS: it.ns, NE: it.ne, L: it.last}.Encode()
			if len(ref) > MaxPlayRef {
				continue
			}
			all = append(all, wayOffer{
				Offer: addonkit.Offer{Way: wayID, Ref: ref, Height: p.height, HDR: p.hdr, Voice: it.voice, VoiceLang: v.Lang,
					Dub: v.Dub, Original: v.Original, Start: addonkit.OfferNow, Note: it.name},
				source: it.source, rem: rem, lang: langRank(v.Lang, q.Langs), kind: kindRank[v.Dub], order: it.order, class: wayClass(p.height),
			})
		}
	}
	better := func(a, b wayOffer) int {
		return cmp.Or(cmp.Compare(a.rem, b.rem), cmp.Compare(a.lang, b.lang), cmp.Compare(a.kind, b.kind), cmp.Compare(a.order, b.order),
			cmp.Compare(b.class, a.class))
	}
	slices.SortStableFunc(all, better)
	var picked []wayOffer
	classes, sources := map[int]bool{}, map[string]bool{}
	for _, o := range all {
		if len(picked) < maxOffers && !classes[o.class] {
			classes[o.class], sources[o.source] = true, true
			picked = append(picked, o)
		}
	}
	// then other sources, each with its best picture
	rest := slices.Clone(all)
	slices.SortStableFunc(rest, func(a, b wayOffer) int { return cmp.Or(cmp.Compare(b.class, a.class), better(a, b)) })
	for _, o := range rest {
		if len(picked) < maxOffers && !sources[o.source] {
			sources[o.source] = true
			picked = append(picked, o)
		}
	}
	slices.SortStableFunc(picked, func(a, b wayOffer) int {
		return cmp.Or(cmp.Compare(a.rem, b.rem), cmp.Compare(a.lang, b.lang), cmp.Compare(b.class, a.class), better(a, b))
	})
	out := make([]addonkit.Offer, len(picked))
	for i, o := range picked {
		out[i] = o.Offer
	}
	return out
}
