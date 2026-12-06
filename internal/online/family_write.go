package online

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"time"

	"github.com/antresol-app/antresol/addonkit"
)

// «Семья» in the online progress, by the core's rules (its progress
// family.go). What a Family profile watches is written into the
// online_progress of each of its members as well (the core names them:
// GET /family/write-targets), tagged with the Family's uid (via_family).
// Only the Family's own row reaches the library's progress: the core
// carries the library rows to the members itself, and an addon never
// writes a place the Family carried there.
//
// A member's own place is never lost to it: online_progress_own keeps its
// latest own place in a movie or an episode, written by its own watching
// only, and online_progress_own_last its latest own episode of a series,
// so that it can go back to them (OwnFor, RestoreOwn). The addon does not
// know who is a member, so every own save of any profile writes its mark.
//
// The rule of the own mark: only the profile's own saves touch it. Of
// those, the newest by its time is kept, even when the save is too old to
// change the row (an offline queue replayed after the Family's report). It
// is taken away only when the profile really moves on: its save wins the
// row (the mark is then the row, and is not offered), and its own
// completion deletes it (the row is the record of it). An own save older
// than the profile's own row writes no mark. When the Family writes over a
// member's own row, that row (a completion too) is kept as the mark first.
// Going back (RestoreOwn) leaves a tombstone against the Family's writes
// (online_family_cleared) where it took a carried row away: a Family's
// report as old that arrives later is not carried to the member again.

// WriteTargets names the profiles a Family's watching is written to
// (*addonkit.Client, permission progress).
type WriteTargets interface {
	// FamilyWriteTargets are the members of Family profile userID (empty
	// for a profile that is not a Family).
	FamilyWriteTargets(ctx context.Context, userID int64) ([]addonkit.User, error)
}

// targetsTTL is how long a profile's write targets are kept: a member who
// left a Family gets its writes for at most that long.
const targetsTTL = 60 * time.Second

// namesTTL is how long the profiles' names (for ViaFamily) are kept: a
// renamed Family shows its new name after at most that long, and a read
// that holds a carried row (every picker) does not list the profiles
// again each time.
const namesTTL = 30 * time.Second

// ErrNotFound: the profile has no own place in the title to go back to.
var ErrNotFound = errors.New("Своего места здесь нет")

// OwnMark is a profile's own place in a title: a movie, or an episode of
// a series.
type OwnMark struct {
	Season     int       `json:"season"`
	Episode    int       `json:"episode"`
	PositionMs int64     `json:"positionMs"`
	DurationMs int64     `json:"durationMs"`
	Played     bool      `json:"played"`
	UpdatedAt  time.Time `json:"updatedAt"`

	source, voice, quality string
	ts                     string // UpdatedAt as stored
}

// targets are the members profile u's saves are carried to (none when u
// is not a Family), kept targetsTTL by profile. A failing core is logged
// and nothing is carried: the save itself goes on.
func (p *ProgressStore) targets(ctx context.Context, u User) []addonkit.User {
	if p.Targets == nil || u.ID <= 0 {
		return nil
	}
	p.caches()
	if ms, ok := p.fam.get(ctx, u.ID); ok {
		return ms
	}
	ms, err := p.Targets.FamilyWriteTargets(ctx, u.ID)
	if err != nil {
		if ctx.Err() == nil {
			log.Printf("online progress: family write targets of profile %d: %v; not carried to its members", u.ID, err)
		}
		return nil
	}
	out := make([]addonkit.User, 0, len(ms))
	for _, m := range ms {
		if m.UID != "" && m.UID != u.UID {
			out = append(out, m)
		}
	}
	p.fam.put(u.ID, out)
	return out
}

// upsertRowSQL writes a row of the online progress (via: the Family that
// carried it, ” for the profile's own); a save older than the stored row
// changes nothing.
const upsertRowSQL = `INSERT INTO online_progress(user_uid,kind,tmdb_id,season,episode,position_ms,duration_ms,finished,source,voice,quality,updated_at,
  title,rating,year,poster,next_season,next_episode,last_listed,in_library,via_family)
  VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,0,?)
  ON CONFLICT(user_uid,kind,tmdb_id,season,episode) DO UPDATE SET position_ms=excluded.position_ms, duration_ms=excluded.duration_ms,
  finished=excluded.finished, source=excluded.source, voice=excluded.voice, quality=excluded.quality, updated_at=excluded.updated_at,
  title=CASE WHEN excluded.title<>'' THEN excluded.title ELSE online_progress.title END,
  rating=CASE WHEN excluded.title<>'' THEN excluded.rating ELSE online_progress.rating END,
  year=CASE WHEN excluded.title<>'' THEN excluded.year ELSE online_progress.year END,
  poster=CASE WHEN excluded.poster<>'' THEN excluded.poster ELSE online_progress.poster END,
  next_season=excluded.next_season, next_episode=excluded.next_episode, last_listed=excluded.last_listed, in_library=0,
  via_family=excluded.via_family
  WHERE excluded.updated_at >= online_progress.updated_at`

// The own mark and the series pointer: newer ones only.
const (
	ownSQL = `INSERT INTO online_progress_own(user_uid,kind,tmdb_id,season,episode,position_ms,duration_ms,finished,source,voice,quality,updated_at)
	  VALUES(?,?,?,?,?,?,?,?,?,?,?,?)
	  ON CONFLICT(user_uid,kind,tmdb_id,season,episode) DO UPDATE SET position_ms=excluded.position_ms, duration_ms=excluded.duration_ms,
	  finished=excluded.finished, source=excluded.source, voice=excluded.voice, quality=excluded.quality, updated_at=excluded.updated_at
	  WHERE excluded.updated_at > online_progress_own.updated_at`
	ownLastSQL = `INSERT INTO online_progress_own_last(user_uid,kind,tmdb_id,season,episode,updated_at) VALUES(?,?,?,?,?,?)
	  ON CONFLICT(user_uid,kind,tmdb_id) DO UPDATE SET season=excluded.season, episode=excluded.episode, updated_at=excluded.updated_at
	  WHERE excluded.updated_at > online_progress_own_last.updated_at`
)

const keyWhere = ` WHERE user_uid=? AND kind=? AND tmdb_id=? AND season=? AND episode=?`

// writeRow writes uid's row of e as of ts (via: the carrying Family, ”
// for an own save); the rows changed (0: the stored row is newer).
func writeRow(ctx context.Context, tx *sql.Tx, uid string, e Entry, ts, via string) (int64, error) {
	res, err := tx.ExecContext(ctx, upsertRowSQL, uid, e.Kind, e.TMDBID, e.Season, e.Episode, e.PositionMs, e.DurationMs, b2i(e.Finished),
		e.Source, e.Voice, e.Quality, ts, e.Title, e.Rating, e.Year, e.Poster, e.NextSeason, e.NextEpisode, b2i(e.LastListed), via)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// writeOwn records profile uid's own save of e (as of ts) in its mark, n
// being the rows the save of the row changed. The mark takes the save when
// it is newer than the mark, even one too old for a row a Family wrote
// (not one older than the profile's own row); a save that won the row and
// finished the movie or episode (the own completion) deletes it.
func writeOwn(ctx context.Context, tx *sql.Tx, uid string, e Entry, ts string, n int64) error {
	if n == 0 {
		// a stale save: when the row is the profile's own, it is newer:
		// the mark stays as it is
		var via string
		err := tx.QueryRowContext(ctx, `SELECT via_family FROM online_progress`+keyWhere, uid, e.Kind, e.TMDBID, e.Season, e.Episode).Scan(&via)
		if err == nil && via == "" {
			return nil
		}
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, ownSQL, uid, e.Kind, e.TMDBID, e.Season, e.Episode, e.PositionMs, e.DurationMs, b2i(e.Finished),
		e.Source, e.Voice, e.Quality, ts); err != nil {
		return err
	}
	if e.Kind == "series" {
		if _, err := tx.ExecContext(ctx, ownLastSQL, uid, e.Kind, e.TMDBID, e.Season, e.Episode, ts); err != nil {
			return err
		}
	}
	if n > 0 && e.Finished {
		_, err := tx.ExecContext(ctx, `DELETE FROM online_progress_own`+keyWhere, uid, e.Kind, e.TMDBID, e.Season, e.Episode)
		return err
	}
	return nil
}

// fanOut carries the Family's save of e (as of ts) to its members: each
// member's row is written, tagged with the Family, where it is older than
// the save and the member has no tombstone as new against the Family's
// writes. A member's own row it replaces (its completion too) is kept as
// its mark first; the members' marks are not otherwise touched.
func fanOut(ctx context.Context, tx *sql.Tx, familyUID string, members []addonkit.User, e Entry, ts string) error {
	for _, m := range members {
		var cleared bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM online_family_cleared`+keyWhere+` AND cleared_at>=?)`,
			m.UID, e.Kind, e.TMDBID, e.Season, e.Episode, ts).Scan(&cleared); err != nil {
			return err
		}
		if cleared {
			continue
		}
		row, via, had, err := rowOf(ctx, tx, m.UID, e.Kind, e.TMDBID, e.Season, e.Episode)
		if err != nil {
			return err
		}
		n, err := writeRow(ctx, tx, m.UID, e, ts, familyUID)
		if err != nil {
			return err
		}
		if n > 0 && had && via == "" {
			// the member's own row (its completion too) is its place
			if _, err := tx.ExecContext(ctx, ownSQL, m.UID, e.Kind, e.TMDBID, e.Season, e.Episode, row.PositionMs, row.DurationMs,
				b2i(row.Played), row.source, row.voice, row.quality, row.ts); err != nil {
				return err
			}
		}
	}
	return nil
}

type queryRower interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// rowOf is uid's row of an episode (a movie: 0, 0) as a mark, with its
// via_family.
func rowOf(ctx context.Context, q queryRower, uid, kind string, tmdbID, season, episode int) (OwnMark, string, bool, error) {
	m := OwnMark{Season: season, Episode: episode}
	var fin int
	var via string
	err := q.QueryRowContext(ctx, `SELECT position_ms, duration_ms, finished, source, voice, quality, updated_at, via_family FROM online_progress`+keyWhere,
		uid, kind, tmdbID, season, episode).Scan(&m.PositionMs, &m.DurationMs, &fin, &m.source, &m.voice, &m.quality, &m.ts, &via)
	if errors.Is(err, sql.ErrNoRows) {
		return m, "", false, nil
	}
	if err != nil {
		return m, "", false, err
	}
	m.Played = fin != 0
	if m.UpdatedAt, err = time.Parse(onlineTS, m.ts); err != nil {
		return m, "", false, fmt.Errorf("online progress: bad timestamp %q: %w", m.ts, err)
	}
	return m, via, true, nil
}

// readMark is uid's own mark of an episode (a movie: 0, 0).
func readMark(ctx context.Context, q queryRower, uid, kind string, tmdbID, season, episode int) (OwnMark, bool, error) {
	m := OwnMark{Season: season, Episode: episode}
	var fin int
	err := q.QueryRowContext(ctx, `SELECT position_ms, duration_ms, finished, source, voice, quality, updated_at FROM online_progress_own`+keyWhere,
		uid, kind, tmdbID, season, episode).Scan(&m.PositionMs, &m.DurationMs, &fin, &m.source, &m.voice, &m.quality, &m.ts)
	if errors.Is(err, sql.ErrNoRows) {
		return m, false, nil
	}
	if err != nil {
		return m, false, err
	}
	m.Played = fin != 0
	if m.UpdatedAt, err = time.Parse(onlineTS, m.ts); err != nil {
		return m, false, fmt.Errorf("online progress: bad timestamp %q: %w", m.ts, err)
	}
	return m, true, nil
}

// ownLast is uid's own last episode of a series (ok false: none).
func ownLast(ctx context.Context, q queryRower, uid, kind string, tmdbID int) (season, episode int, ok bool, err error) {
	err = q.QueryRowContext(ctx, `SELECT season, episode FROM online_progress_own_last WHERE user_uid=? AND kind=? AND tmdb_id=?`,
		uid, kind, tmdbID).Scan(&season, &episode)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, 0, false, nil
	}
	return season, episode, err == nil, err
}

// OwnFor is profile u's own place to offer going back to in a title: for
// a movie its mark; for a series the mark of its own last episode (or,
// when its own completion spent that mark, its own row there). ok is false
// when there is nothing to go back to: no mark, or the movie's row is the
// profile's own (not carried by a Family) or the same as the mark; for a
// series, neither a row of it a Family carried after the mark nor a mark
// of it whose row is gone.
func (p *ProgressStore) OwnFor(ctx context.Context, u User, kind string, tmdbID int) (OwnMark, bool, error) {
	if u.UID == "" {
		return OwnMark{}, false, ErrNoProfile
	}
	if !validKind(kind) || tmdbID <= 0 {
		return OwnMark{}, false, ErrUnknownTitle
	}
	if kind == "movie" {
		m, ok, err := readMark(ctx, p.DB, u.UID, kind, tmdbID, 0, 0)
		if err != nil || !ok {
			return OwnMark{}, false, err
		}
		row, via, had, err := rowOf(ctx, p.DB, u.UID, kind, tmdbID, 0, 0)
		if err != nil {
			return OwnMark{}, false, err
		}
		if !had {
			return m, true, nil
		}
		if via == "" || row.PositionMs == m.PositionMs && row.DurationMs == m.DurationMs && row.Played == m.Played {
			return OwnMark{}, false, nil
		}
		return m, true, nil
	}
	s, ep, ok, err := ownLast(ctx, p.DB, u.UID, kind, tmdbID)
	if err != nil || !ok {
		return OwnMark{}, false, err
	}
	m, ok, err := readMark(ctx, p.DB, u.UID, kind, tmdbID, s, ep)
	if err != nil {
		return OwnMark{}, false, err
	}
	if !ok {
		// its own completion spent the mark: its own row there is the
		// place, while it is its own
		row, via, had, err := rowOf(ctx, p.DB, u.UID, kind, tmdbID, s, ep)
		if err != nil || !had || via != "" {
			return OwnMark{}, false, err
		}
		m = row
	}
	var offer bool
	if err := p.DB.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM online_progress WHERE user_uid=?1 AND kind=?2 AND tmdb_id=?3
	    AND via_family<>'' AND updated_at>?4)
	  OR EXISTS(SELECT 1 FROM online_progress_own o WHERE o.user_uid=?1 AND o.kind=?2 AND o.tmdb_id=?3
	    AND NOT EXISTS (SELECT 1 FROM online_progress r WHERE r.user_uid=o.user_uid AND r.kind=o.kind AND r.tmdb_id=o.tmdb_id
	      AND r.season=o.season AND r.episode=o.episode))`,
		u.UID, kind, tmdbID, m.ts).Scan(&offer); err != nil {
		return OwnMark{}, false, err
	}
	if !offer {
		return OwnMark{}, false, nil
	}
	return m, true, nil
}

// RestoreOwn takes profile u back to its own place in a title (a whole
// series): each of its rows there that a Family carried goes back to its
// own mark (its own again, as of now) or, with no mark, is deleted (with a
// tombstone against the Family's writes, so a late report of the Family
// does not write it back); a mark whose row is gone writes the row back.
// The marks and the series pointer are spent. Nothing reaches the
// library's progress now: the restored rows are the profile's own watching
// as of now (in_library 0), so the next SeedLibrary after a library scan
// puts them there, which the contract allows (a profile's own place).
// Returns the row of the place (the movie, the series' own last episode). ErrNotFound when there is no mark (for a
// series: no own last episode).
func (p *ProgressStore) RestoreOwn(ctx context.Context, u User, kind string, tmdbID int) (Entry, error) {
	if u.UID == "" {
		return Entry{}, ErrNoProfile
	}
	if !validKind(kind) || tmdbID <= 0 {
		return Entry{}, ErrUnknownTitle
	}
	now := p.now().UTC().Format(onlineTS)
	tx, err := p.DB.BeginTx(ctx, nil)
	if err != nil {
		return Entry{}, err
	}
	defer tx.Rollback()
	var place [2]int
	var keys [][2]int
	if kind == "movie" {
		if _, ok, err := readMark(ctx, tx, u.UID, kind, tmdbID, 0, 0); err != nil {
			return Entry{}, err
		} else if !ok {
			return Entry{}, ErrNotFound
		}
		keys = [][2]int{{0, 0}}
	} else {
		s, ep, ok, err := ownLast(ctx, tx, u.UID, kind, tmdbID)
		if err != nil {
			return Entry{}, err
		}
		if !ok {
			return Entry{}, ErrNotFound
		}
		place = [2]int{s, ep}
		// the rows a Family carried, and the marks
		rows, err := tx.QueryContext(ctx, `SELECT season, episode FROM online_progress WHERE user_uid=?1 AND kind=?2 AND tmdb_id=?3 AND via_family<>''
		  UNION SELECT season, episode FROM online_progress_own WHERE user_uid=?1 AND kind=?2 AND tmdb_id=?3`, u.UID, kind, tmdbID)
		if err != nil {
			return Entry{}, err
		}
		for rows.Next() {
			var k [2]int
			if err := rows.Scan(&k[0], &k[1]); err != nil {
				rows.Close()
				return Entry{}, err
			}
			keys = append(keys, k)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return Entry{}, err
		}
	}
	for _, k := range keys {
		m, marked, err := readMark(ctx, tx, u.UID, kind, tmdbID, k[0], k[1])
		if err != nil {
			return Entry{}, err
		}
		_, via, had, err := rowOf(ctx, tx, u.UID, kind, tmdbID, k[0], k[1])
		if err != nil {
			return Entry{}, err
		}
		args := []any{u.UID, kind, tmdbID, k[0], k[1]}
		switch {
		case had && via == "": // its own already
		case had && marked:
			_, err = tx.ExecContext(ctx, `UPDATE online_progress SET position_ms=?, duration_ms=?, finished=?, source=?, voice=?, quality=?,
			  updated_at=?, via_family='', in_library=0`+keyWhere,
				append([]any{m.PositionMs, m.DurationMs, b2i(m.Played), m.source, m.voice, m.quality, now}, args...)...)
		case had:
			if _, err = tx.ExecContext(ctx, `DELETE FROM online_progress`+keyWhere, args...); err == nil {
				// a late report of the Family does not write it back
				_, err = tx.ExecContext(ctx, `INSERT INTO online_family_cleared(user_uid,kind,tmdb_id,season,episode,cleared_at) VALUES(?,?,?,?,?,?)
				  ON CONFLICT(user_uid,kind,tmdb_id,season,episode) DO UPDATE SET cleared_at=excluded.cleared_at
				  WHERE excluded.cleared_at > online_family_cleared.cleared_at`, append(args, now)...)
			}
		case marked:
			// the row is gone: written back with the title's newest snapshot,
			// of any profile's row (TMDB data only: title, rating, year, poster)
			_, err = tx.ExecContext(ctx, `INSERT INTO online_progress(user_uid,kind,tmdb_id,season,episode,position_ms,duration_ms,finished,
			  source,voice,quality,updated_at,title,rating,year,poster)
			  SELECT ?1,?2,?3,?4,?5,?6,?7,?8,?9,?10,?11,?12,
			    COALESCE(s.title,''), COALESCE(s.rating,''), COALESCE(s.year,0), COALESCE(s.poster,'')
			  FROM (SELECT 1) LEFT JOIN (SELECT title, rating, year, poster FROM online_progress WHERE kind=?2 AND tmdb_id=?3 AND title<>''
			    ORDER BY updated_at DESC, rowid DESC LIMIT 1) s ON 1=1
			  WHERE 1 ON CONFLICT(user_uid,kind,tmdb_id,season,episode) DO NOTHING`,
				u.UID, kind, tmdbID, k[0], k[1], m.PositionMs, m.DurationMs, b2i(m.Played), m.source, m.voice, m.quality, now)
		}
		if err != nil {
			return Entry{}, fmt.Errorf("online progress: %w", err)
		}
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM online_progress_own WHERE user_uid=? AND kind=? AND tmdb_id=?`, u.UID, kind, tmdbID); err != nil {
		return Entry{}, err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM online_progress_own_last WHERE user_uid=? AND kind=? AND tmdb_id=?`, u.UID, kind, tmdbID); err != nil {
		return Entry{}, err
	}
	if err := tx.Commit(); err != nil {
		return Entry{}, err
	}
	out, err := p.query(ctx, `WHERE user_uid=? AND kind=? AND tmdb_id=? AND season=? AND episode=?`, u.UID, kind, tmdbID, place[0], place[1])
	if err != nil {
		return Entry{}, err
	}
	if len(out) == 0 {
		return Entry{UID: u.UID, Kind: kind, TMDBID: tmdbID, Season: place[0], Episode: place[1]}, nil
	}
	return out[0], nil
}

// familyNames puts the name of the Family that carried each entry in it
// (ViaFamily), the profiles' names kept namesTTL. A failing profile list is
// logged and not kept: the names stay empty.
func (p *ProgressStore) familyNames(ctx context.Context, es []Entry) {
	carried := false
	for _, e := range es {
		carried = carried || e.ViaFamilyUID != ""
	}
	if !carried || p.Users == nil {
		return
	}
	p.caches()
	names, ok := p.names.get(ctx, struct{}{})
	if !ok {
		us, err := p.Users.Users(ctx)
		if err != nil {
			if ctx.Err() == nil {
				log.Printf("online progress: profiles: %v", err)
			}
			return
		}
		names = make(map[string]string, len(us))
		for _, u := range us {
			names[u.UID] = u.Name
		}
		p.names.put(struct{}{}, names)
	}
	for i, e := range es {
		if e.ViaFamilyUID != "" {
			es[i].ViaFamily = names[e.ViaFamilyUID]
		}
	}
}
