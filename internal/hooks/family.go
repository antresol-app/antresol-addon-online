package hooks

import (
	"context"
	"encoding/json"
	"errors"
	"math"

	"github.com/antresol-app/antresol-addon-online/internal/corecopy/i18n"
	"github.com/antresol-app/antresol-addon-online/internal/online"
	"github.com/antresol-app/antresol/addonkit"
)

// The Family's hooks (contract: «The Family: family.*»). The server names
// the profiles the viewer may read and checks the title against the
// viewer's limit; the addon answers from its own records of those profiles
// (never a row a Family's watching carried in), and takes a place over.

// Gate is the kid and rating gate of a title for a profile (*online.Service.Gate).
type Gate func(ctx context.Context, u online.User, kind string, tmdbID int) (online.TitleCtx, error)

var (
	// errNoGate: family.adopt without the title gate (a failure: the place is
	// never taken without checking the profile's limit).
	errNoGate = errors.New("online hooks: no title gate")
	// errNoRefs: family.adopt of a TV's place without the refs' signer.
	errNoRefs = errors.New("online hooks: no ref signer")
	// errMoved: the place the server named is not the profile's any more.
	errMoved = errors.New("Это место уже изменилось")
)

func (h *hooks) available() bool {
	return h.d.Progress != nil && (h.d.Available == nil || h.d.Available())
}

// refuse is a refusal of the hook, its reason in the profile's language.
func refuse(lang string, reason error) error {
	return addonkit.Refuse(i18n.TL(lang, reason.Error()))
}

// familyOf: family.of, {kind, tmdbId, uids} → {places}: where each of the
// profiles stopped in the title (online.ProgressStore.Of), from their own
// records. None while «Смотреть онлайн» is off.
func (h *hooks) familyOf(ctx context.Context, _ *addonkit.User, in json.RawMessage) (any, error) {
	var req addonkit.FamilyOfRequest
	if err := json.Unmarshal(in, &req); err != nil || (req.Kind != "movie" && req.Kind != "series") || req.TMDBID <= 0 {
		return nil, errBadBody
	}
	out := addonkit.FamilyOfAnswer{Places: []addonkit.FamilyPlace{}}
	if !h.available() {
		return out, nil
	}
	places, err := h.d.Progress.Of(ctx, req.UIDs, req.Kind, int(req.TMDBID))
	if err != nil {
		return nil, err
	}
	if places != nil {
		out.Places = places
	}
	return out, nil
}

// familyRecent: family.recent, {uids, since} → {cards}: the unfinished titles
// the profiles watched since, from the stored snapshot alone (the core's
// 500 ms): one card a title, each with the profile it is for. The viewer (the
// header) is gated as home.continue's: a card over its limit, or unrated for
// a limited profile, is left out; a kid, or none, gets none.
func (h *hooks) familyRecent(ctx context.Context, u *addonkit.User, in json.RawMessage) (any, error) {
	var req addonkit.FamilyRecentRequest
	if err := json.Unmarshal(in, &req); err != nil {
		return nil, errBadBody
	}
	out := addonkit.ContinueAnswer{Cards: []addonkit.ContinueCard{}}
	if u == nil || u.IsKid || u.UID == "" || !h.available() {
		return out, nil
	}
	es, err := h.d.Progress.Recent(ctx, req.UIDs, req.Since, continueCards)
	if err != nil {
		return nil, err
	}
	for _, e := range es {
		if e.Title == "" || online.Allowed(*u, e.Rating) != nil {
			continue
		}
		c := card(u.Lang, e)
		c.UID = e.UID
		out.Cards = append(out.Cards, c)
	}
	return out, nil
}

// familyAdopt: family.adopt, FamilyAdoptRequest → 204: the header's profile
// takes a place over. From a profile (fromUid): its own record of the title
// is copied (online.ProgressStore.AdoptFrom; the episode must still be the
// one the server named). Sent to a TV (no fromUid): the play-ref gives the
// source, voice-over and quality, positionSec the position
// (AdoptPlace). The profile is no kid and the title is within its limit
// (Gate). A refusal (409) is shown to the profile with its reason.
func (h *hooks) familyAdopt(ctx context.Context, u *addonkit.User, in json.RawMessage) (any, error) {
	var req addonkit.FamilyAdoptRequest
	if err := json.Unmarshal(in, &req); err != nil || (req.Kind != "movie" && req.Kind != "series") || req.TMDBID <= 0 ||
		req.Season < 0 || req.Episode < 0 {
		return nil, errBadBody
	}
	if req.FromUID == "" && (req.Ref == "" || req.PositionSec == nil || *req.PositionSec < 0 || math.IsNaN(*req.PositionSec) || math.IsInf(*req.PositionSec, 0)) {
		return nil, errBadBody
	}
	if u == nil || u.UID == "" {
		return nil, errBadBody
	}
	if u.IsKid {
		return nil, refuse(u.Lang, online.ErrKid)
	}
	if !h.available() {
		return nil, refuse(u.Lang, online.ErrUnavailable)
	}
	var (
		ref online.PlayRef
		rc  online.RefContext
	)
	if req.FromUID == "" {
		var err error
		if ref, err = online.ParsePlayRef(req.Ref); err != nil || ref.K != online.RefPlay {
			return nil, refuse(u.Lang, online.ErrBadRef)
		}
		if h.d.Refs == nil {
			return nil, errNoRefs
		}
		if _, rc, err = h.d.Refs.Open(ref.R); err != nil || rc.Kind != req.Kind || rc.TMDBID != int(req.TMDBID) {
			return nil, refuse(u.Lang, online.ErrBadRef)
		}
	}
	if h.d.Gate == nil {
		return nil, errNoGate
	}
	// the limits are the header profile's; the records are its history's (a
	// shared TV with a separate history keeps its own)
	if _, err := h.d.Gate(ctx, *u, req.Kind, int(req.TMDBID)); err != nil {
		if errors.Is(err, online.ErrKid) || errors.Is(err, online.ErrRating) || errors.Is(err, online.ErrUnknownTitle) {
			return nil, refuse(u.Lang, gateReason(err))
		}
		return nil, err
	}
	to := u.HistoryUser()
	var err error
	if req.FromUID != "" {
		err = h.adoptFrom(ctx, to, req)
	} else {
		pos := int64(math.Round(*req.PositionSec * 1000))
		err = h.d.Progress.AdoptPlace(ctx, to, req.Kind, int(req.TMDBID), req.Season, req.Episode, pos, rc, ref.Q)
	}
	switch {
	case errors.Is(err, online.ErrNoPlace), errors.Is(err, online.ErrBadRef), errors.Is(err, online.ErrUnknownTitle), errors.Is(err, errMoved):
		return nil, refuse(u.Lang, err)
	case err != nil:
		return nil, err
	}
	return nil, nil
}

// adoptFrom copies the place of req.FromUID, if it is still the episode the
// server named.
func (h *hooks) adoptFrom(ctx context.Context, to online.User, req addonkit.FamilyAdoptRequest) error {
	places, err := h.d.Progress.Of(ctx, []string{req.FromUID}, req.Kind, int(req.TMDBID))
	if err != nil {
		return err
	}
	if len(places) == 1 && (places[0].Season != req.Season || places[0].Episode != req.Episode) {
		return errMoved
	}
	return h.d.Progress.AdoptFrom(ctx, to, req.FromUID, req.Kind, int(req.TMDBID))
}

// gateReason is the reason a gate's error gives the profile.
func gateReason(err error) error {
	switch {
	case errors.Is(err, online.ErrKid):
		return online.ErrKid
	case errors.Is(err, online.ErrRating):
		return online.ErrRating
	}
	return online.ErrUnknownTitle
}
