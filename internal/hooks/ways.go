package hooks

import (
	"context"
	"encoding/json"
	"time"

	"github.com/antresol-app/antresol-addon-online/internal/online"
	"github.com/antresol-app/antresol/addonkit"
)

// Ways is what the sources offer of a title (*online.Service).
type Ways interface {
	WayOffers(ctx context.Context, u online.User, q online.WayQuery, wait time.Duration) ([]addonkit.Offer, bool)
}

// waysOffers: ways.offers, OffersRequest → OffersAnswer (204: nothing to
// offer): what the sources would play, the profile's remembered source and
// voice first. It reads the profile's place in the addon's own database and
// writes nothing.
func (h *hooks) waysOffers(ctx context.Context, u *addonkit.User, body json.RawMessage) (any, error) {
	var in addonkit.OffersRequest
	if err := json.Unmarshal(body, &in); err != nil {
		return nil, errBadBody
	}
	if u == nil || u.IsKid || u.UID == "" || h.d.Ways == nil || (h.d.Available != nil && !h.d.Available()) ||
		(in.Kind != "movie" && in.Kind != "series") || in.TMDBID <= 0 || in.Season < 0 || in.Episode < 0 {
		return nil, nil
	}
	offers, more := h.d.Ways.WayOffers(ctx, *u, h.wayQuery(ctx, *u, in), h.d.OfferWait)
	if len(offers) == 0 {
		if !more {
			return nil, nil
		}
		offers = []addonkit.Offer{}
	}
	return addonkit.OffersAnswer{Offers: offers, More: more}, nil
}

// wayQuery adds to what the server asks the profile's choices of the title,
// and for a series with no episode named the one «Сразу» goes on with (the
// first one of a series not watched).
func (h *hooks) wayQuery(ctx context.Context, u addonkit.User, in addonkit.OffersRequest) (q online.WayQuery) {
	q = online.WayQuery{Kind: in.Kind, TMDBID: int(in.TMDBID), Season: in.Season, Episode: in.Episode, Langs: in.Langs}
	var entries []online.Entry
	var last online.Last
	if h.d.Progress != nil {
		// the addon's own rows only: the server's library is not asked. A
		// failed read only loses the choices.
		own := &online.ProgressStore{DB: h.d.Progress.DB}
		entries, last, _ = own.Get(ctx, u.HistoryUser(), q.Kind, q.TMDBID)
	}
	q.Source, q.Voice = last.Source, last.Voice
	defer func() { q.New = newEpisode(q, entries) }()
	if q.Kind == "movie" {
		q.Season, q.Episode = 0, 0
		return q
	}
	if q.Season > 0 && q.Episode > 0 {
		return q
	}
	if last.Season <= 0 || last.Episode <= 0 || (in.Season > 0 && in.Season != last.Season) {
		q.Season, q.Episode = max(in.Season, 1), 1
		return q
	}
	q.Season, q.Episode = last.Season, last.Episode
	for _, e := range entries {
		if e.Season != last.Season || e.Episode != last.Episode || !e.Finished {
			continue
		}
		switch {
		case e.NextSeason > 0 && e.NextEpisode > 0 && (in.Season == 0 || e.NextSeason == in.Season):
			q.Season, q.Episode = e.NextSeason, e.NextEpisode
		default:
			q.Advance = true
		}
		break
	}
	return q
}

// newEpisode: the asked episode of a series has not been begun (or the one
// after the episode watched to the end is asked for).
func newEpisode(q online.WayQuery, entries []online.Entry) bool {
	if q.Kind != "series" {
		return false
	}
	for _, e := range entries {
		if e.Season == q.Season && e.Episode == q.Episode {
			return e.Finished
		}
	}
	return true
}
