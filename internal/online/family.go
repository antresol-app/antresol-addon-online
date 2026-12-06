package online

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/antresol-app/antresol/addonkit"
)

// The Family hooks' part of the progress store: what the profiles the
// server names watched (family.of, family.recent) and the place a profile
// takes over (family.adopt). The reads take a profile's own records only:
// rows a Family's watching carried to it (via_family) are never read, or the
// Family would read its own writes back as a member's.

// ErrNoPlace: there is no place to continue from: the profile has none in the
// title, it is finished, or it is only the start of the next episode.
var ErrNoPlace = errors.New("Нет места, с которого можно продолжить")

// maxFamilyUIDs bounds the profiles one read looks at (a household has a few).
const maxFamilyUIDs = 200

// maxRecentRows bounds the rows one Recent looks at.
const maxRecentRows = 1000

// uidList is uids without the empty ones and the repeats, at most
// maxFamilyUIDs, as the "?, ?" marks of an IN list and its arguments.
func uidList(uids []string) (marks string, args []any) {
	seen := map[string]bool{}
	for _, u := range uids {
		if u == "" || seen[u] || len(args) >= maxFamilyUIDs {
			continue
		}
		seen[u] = true
		args = append(args, u)
	}
	return strings.TrimSuffix(strings.Repeat("?,", len(args)), ","), args
}

// pick is what the newest own entry e of a title offers to continue: e
// itself, or after a finished episode the next one (as Continue gives it:
// the one the source listed, else the next number, resumed where it was
// left if it was started). A finished movie, or the last listed episode
// finished, stays a finished place.
func (p *ProgressStore) pick(ctx context.Context, e Entry) (Entry, error) {
	if e.Finished && e.Kind == "series" && !e.LastListed {
		return p.next(ctx, e.UID, e, true)
	}
	return e, nil
}

// Of is where each of the profiles uids stopped in the title: one place
// each, the one Continue would resume at (the started episode, the next one
// after a finished one, a finished movie as finished), from the profile's own
// records only; a profile with none is left out. The newest first.
func (p *ProgressStore) Of(ctx context.Context, uids []string, kind string, tmdbID int) ([]addonkit.FamilyPlace, error) {
	if !validKind(kind) || tmdbID <= 0 {
		return nil, ErrUnknownTitle
	}
	marks, args := uidList(uids)
	if len(args) == 0 {
		return nil, nil
	}
	rows, err := p.query(ctx, `WHERE user_uid IN (`+marks+`) AND kind=? AND tmdb_id=? AND via_family='' ORDER BY updated_at DESC, rowid DESC`,
		append(args, kind, tmdbID)...)
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	var out []addonkit.FamilyPlace
	for _, e := range rows {
		if seen[e.UID] {
			continue
		}
		seen[e.UID] = true
		pe, err := p.pick(ctx, e)
		if err != nil {
			return nil, err
		}
		out = append(out, addonkit.FamilyPlace{UID: pe.UID, Season: pe.Season, Episode: pe.Episode, PositionMs: pe.PositionMs,
			DurationMs: pe.DurationMs, Finished: pe.Finished, Next: pe.Next && pe.PositionMs == 0, UpdatedAt: pe.UpdatedAt})
	}
	return out, nil
}

// Recent is the unfinished titles the profiles uids watched at or after
// since, the newest first, at most limit (<= 0: all): one entry a title (the
// newest of whoever watched it), as Continue offers it (after a finished
// episode the next one; a finished movie is none), with UID the profile it is
// of. Own records only; a title whose newest row reached the library is
// left out (the library's family view has it); the snapshot is what the entry
// carries (no outside call).
func (p *ProgressStore) Recent(ctx context.Context, uids []string, since time.Time, limit int) ([]Entry, error) {
	marks, args := uidList(uids)
	if len(args) == 0 {
		return nil, nil
	}
	rows, err := p.query(ctx, `WHERE user_uid IN (`+marks+`) AND via_family='' AND updated_at >= ? ORDER BY updated_at DESC, rowid DESC LIMIT ?`,
		append(args, since.UTC().Format(onlineTS), maxRecentRows)...)
	if err != nil {
		return nil, err
	}
	type title struct {
		kind string
		id   int
	}
	seen := map[title]bool{}
	var out []Entry
	for _, e := range rows {
		k := title{e.Kind, e.TMDBID}
		if seen[k] {
			continue
		}
		seen[k] = true
		if e.InLibrary {
			continue
		}
		pe, err := p.pick(ctx, e)
		if err != nil {
			return nil, err
		}
		if pe.Finished {
			continue
		}
		out = append(out, pe)
		if limit > 0 && len(out) >= limit {
			break
		}
	}
	return out, nil
}

// AdoptFrom takes over the place profile fromUID has in a title (Of's, from
// its own records): to gets a record of its own, as of now, with the
// position, the episode, the source, voice and quality and the title's
// snapshot. Nothing reaches the library's progress (the contract: a place got
// from the Family or asked for with family.adopt is never mirrored); to's first
// own save of the title does. The other profile's record is not touched.
// ErrNoPlace: nothing there to continue from.
func (p *ProgressStore) AdoptFrom(ctx context.Context, to User, fromUID, kind string, tmdbID int) error {
	if to.UID == "" {
		return ErrNoProfile
	}
	if !validKind(kind) || tmdbID <= 0 {
		return ErrUnknownTitle
	}
	if fromUID == "" || fromUID == to.UID {
		return ErrNoPlace
	}
	rows, err := p.query(ctx, `WHERE user_uid=? AND kind=? AND tmdb_id=? AND via_family='' ORDER BY updated_at DESC, rowid DESC LIMIT 1`,
		fromUID, kind, tmdbID)
	if err != nil {
		return err
	}
	if len(rows) == 0 {
		return ErrNoPlace
	}
	pe, err := p.pick(ctx, rows[0])
	if err != nil {
		return err
	}
	if pe.Finished || pe.PositionMs <= 0 {
		return ErrNoPlace
	}
	pe.UID, pe.At, pe.UpdatedAt = "", time.Time{}, time.Time{}
	return p.save(ctx, to, pe, mirrorNone)
}

// AdoptPlace takes over a place sent from elsewhere (a TV's «Продолжить на
// TV»): to gets a record of its own, as of now, at posMs. The ref's context rc
// (a ref of this title: Refs.Open of the play-ref's R) gives the source, the
// voice-over and, for a series, the season and episode (the call's are used
// where the ref has none); quality is the play-ref's. The title's snapshot
// (TMDB data only: title, rating, year, poster) is the newest one any record
// of the title carries, a Family's included; none when there is no record. Nothing reaches the library's
// progress: the sender may be the Family, whose places are not a profile's
// to write there.
func (p *ProgressStore) AdoptPlace(ctx context.Context, to User, kind string, tmdbID, season, episode int, posMs int64,
	rc RefContext, quality string) error {
	if to.UID == "" {
		return ErrNoProfile
	}
	if !validKind(kind) || tmdbID <= 0 {
		return ErrUnknownTitle
	}
	if rc.Kind != kind || rc.TMDBID != tmdbID {
		return ErrBadRef
	}
	if posMs < 0 {
		return errors.New("online progress: a negative position")
	}
	if kind == "movie" {
		season, episode = 0, 0
	} else if rc.Season > 0 || rc.Episode > 0 {
		season, episode = rc.Season, rc.Episode
	}
	if kind == "series" && season == 0 && episode == 0 {
		return ErrBadRef
	}
	e := Entry{Kind: kind, TMDBID: tmdbID, Season: season, Episode: episode, PositionMs: posMs,
		Source: rc.Source, Voice: rc.Voice, Quality: quality}
	snap, err := p.query(ctx, `WHERE kind=? AND tmdb_id=? AND title<>'' ORDER BY updated_at DESC, rowid DESC LIMIT 1`, kind, tmdbID)
	if err != nil {
		return err
	}
	if len(snap) > 0 {
		e.Title, e.Rating, e.Year, e.Poster = snap[0].Title, snap[0].Rating, snap[0].Year, snap[0].Poster
	}
	return p.save(ctx, to, e, mirrorNone)
}
