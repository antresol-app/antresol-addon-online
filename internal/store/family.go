package store

import (
	"context"
	"database/sql"
	"fmt"
)

// The keys of an online_progress row and of a mark (or a pointer: by title).
const (
	sameKey   = `o.user_uid=p.user_uid AND o.kind=p.kind AND o.tmdb_id=p.tmdb_id AND o.season=p.season AND o.episode=p.episode`
	sameTitle = `p.user_uid=l.user_uid AND p.kind=l.kind AND p.tmdb_id=l.tmdb_id`
)

// releaseFamily is what becomes of the rows a deleted Family profile
// (familyUID) carried into its members' online progress, by the core's
// rule (its auth releaseFamily): they stay, as the members' own (via_family
// ”), except that a row the member has an own mark for goes back to the
// mark (with the mark's time), and the mark, which has been returned to,
// is spent. A member's series pointers of titles the Family wrote into, and
// no other Family did, are stale and dropped. A member's marks with no row
// (nothing is left to restore them from) are written back as its own rows,
// with its pointers to them dropped; not for a profile another Family wrote
// to as well (the addon does not know the Families: one that still carries
// rows to it may be its Family too). Another divergence from the core: it takes
// the members from the Family's memberships, the addon only the profiles that
// had a row the Family carried; with no «unwatched» here, a mark without a row
// hardly arises for the rest.
func releaseFamily(ctx context.Context, tx *sql.Tx, familyUID string) error {
	// the profiles it carried rows to, and of those the ones no other
	// Family carries any to
	members, err := strs(ctx, tx, `SELECT DISTINCT user_uid FROM online_progress p WHERE via_family=?1
	  AND NOT EXISTS (SELECT 1 FROM online_progress q WHERE q.user_uid=p.user_uid AND q.via_family NOT IN ('', ?1))`, familyUID)
	if err != nil {
		return err
	}
	for _, q := range []string{
		`UPDATE online_progress AS p SET position_ms=o.position_ms, duration_ms=o.duration_ms, finished=o.finished, source=o.source,
		   voice=o.voice, quality=o.quality, updated_at=o.updated_at, in_library=0
		   FROM online_progress_own o WHERE p.via_family=?1 AND ` + sameKey,
		`DELETE FROM online_progress_own AS o WHERE EXISTS (SELECT 1 FROM online_progress p WHERE p.via_family=?1 AND ` + sameKey + `)`,
		`DELETE FROM online_progress_own_last AS l WHERE EXISTS (SELECT 1 FROM online_progress p WHERE p.via_family=?1 AND ` + sameTitle + `)
		   AND NOT EXISTS (SELECT 1 FROM online_progress p WHERE p.via_family NOT IN ('', ?1) AND ` + sameTitle + `)`,
		`UPDATE online_progress SET via_family='' WHERE via_family=?1`,
	} {
		if _, err := tx.ExecContext(ctx, q, familyUID); err != nil {
			return fmt.Errorf("release %s: %w", familyUID, err)
		}
	}
	for _, m := range members {
		// its marks with no row
		rows, err := tx.QueryContext(ctx, `SELECT kind, tmdb_id, season, episode FROM online_progress_own o WHERE o.user_uid=?1
		  AND NOT EXISTS (SELECT 1 FROM online_progress p WHERE `+sameKey+`)`, m)
		if err != nil {
			return fmt.Errorf("release %s: %w", familyUID, err)
		}
		type key struct {
			kind               string
			tmdb, season, epis int
		}
		var orphans []key
		for rows.Next() {
			var k key
			if err := rows.Scan(&k.kind, &k.tmdb, &k.season, &k.epis); err != nil {
				rows.Close()
				return err
			}
			orphans = append(orphans, k)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		for _, k := range orphans {
			for _, q := range []string{
				// its pointer of the title goes
				`DELETE FROM online_progress_own_last WHERE user_uid=?1 AND kind=?2 AND tmdb_id=?3`,
				// the mark becomes its own row, with the title's newest snapshot,
				// of any profile's row (TMDB data only: title, rating, year, poster)
				`INSERT INTO online_progress(user_uid,kind,tmdb_id,season,episode,position_ms,duration_ms,finished,source,voice,quality,updated_at,
				   title,rating,year,poster)
				 SELECT o.user_uid, o.kind, o.tmdb_id, o.season, o.episode, o.position_ms, o.duration_ms, o.finished, o.source, o.voice, o.quality,
				   o.updated_at, COALESCE(s.title, ''), COALESCE(s.rating, ''), COALESCE(s.year, 0), COALESCE(s.poster, '')
				 FROM online_progress_own o LEFT JOIN (SELECT title, rating, year, poster FROM online_progress
				   WHERE kind=?2 AND tmdb_id=?3 AND title<>'' ORDER BY updated_at DESC, rowid DESC LIMIT 1) s ON 1=1
				 WHERE o.user_uid=?1 AND o.kind=?2 AND o.tmdb_id=?3 AND o.season=?4 AND o.episode=?5
				 ON CONFLICT(user_uid,kind,tmdb_id,season,episode) DO NOTHING`,
				`DELETE FROM online_progress_own WHERE user_uid=?1 AND kind=?2 AND tmdb_id=?3 AND season=?4 AND episode=?5`,
			} {
				if _, err := tx.ExecContext(ctx, q, m, k.kind, k.tmdb, k.season, k.epis); err != nil {
					return fmt.Errorf("release %s: %w", familyUID, err)
				}
			}
		}
	}
	return nil
}

func strs(ctx context.Context, tx *sql.Tx, q string, args ...any) ([]string, error) {
	rows, err := tx.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}
