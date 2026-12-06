package online

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/antresol-app/antresol/addonkit"
)

// The profiles of the Family tests.
var (
	anna  = User{ID: 11, UID: "u-anna", Name: "Anna"}
	boris = User{ID: 12, UID: "u-boris", Name: "Boris", MaxRating: "12+"}
	clara = User{ID: 13, UID: "u-clara", Name: "Clara"}
)

const poster = "0123456789abcdef0123456789abcdef01234567.jpg"

func newFamilyEnv(t *testing.T) *progressEnv {
	t.Helper()
	e := newProgressEnv(t)
	e.core.Profiles = append(e.core.Profiles, anna, boris, clara)
	return e
}

// saveAs stores en for u one minute after the last step.
func (e *progressEnv) saveAs(t *testing.T, u User, en Entry) {
	t.Helper()
	e.tick()
	if err := e.ps.Save(context.Background(), u, en); err != nil {
		t.Fatal(err)
	}
}

// fan marks a stored row as the one a Family's watching carried to its profile
// (what the fan-out of a later step writes; here set by hand).
func (e *progressEnv) fan(t *testing.T, u User, kind string, tmdbID, season, episode int, family string) {
	t.Helper()
	res, err := e.ps.DB.Exec(`UPDATE online_progress SET via_family=? WHERE user_uid=? AND kind=? AND tmdb_id=? AND season=? AND episode=?`,
		family, u.UID, kind, tmdbID, season, episode)
	if err != nil {
		t.Fatal(err)
	}
	if n, _ := res.RowsAffected(); n != 1 {
		t.Fatalf("fan: %d rows", n)
	}
}

func placeOf(ps []addonkit.FamilyPlace, uid string) (addonkit.FamilyPlace, bool) {
	for _, p := range ps {
		if p.UID == uid {
			return p, true
		}
	}
	return addonkit.FamilyPlace{}, false
}

// Of gives each profile the place Continue would resume at: the started
// episode, the next one after a finished one, the finished movie as finished;
// a profile with no rows has none.
func TestOfPicksContinuePlace(t *testing.T) {
	e := newFamilyEnv(t)
	ctx := context.Background()
	// Anna stopped at S1E2 after finishing S1E1
	e.saveAs(t, anna, Entry{Kind: "series", TMDBID: 1396, Season: 1, Episode: 1, PositionMs: 95, DurationMs: 100})
	e.saveAs(t, anna, Entry{Kind: "series", TMDBID: 1396, Season: 1, Episode: 2, PositionMs: 43_000, DurationMs: 3_000_000, Source: "alpha"})
	annaAt := e.now
	// Boris finished S1E2, the source lists S1E3 after it
	e.saveAs(t, boris, Entry{Kind: "series", TMDBID: 1396, Season: 1, Episode: 2, PositionMs: 99, DurationMs: 100, NextSeason: 1, NextEpisode: 3})
	// Clara has nothing of this title

	got, err := e.ps.Of(ctx, []string{anna.UID, boris.UID, clara.UID}, "series", 1396)
	if err != nil || len(got) != 2 {
		t.Fatalf("%+v %v", got, err)
	}
	a, _ := placeOf(got, anna.UID)
	if a.Season != 1 || a.Episode != 2 || a.PositionMs != 43_000 || a.DurationMs != 3_000_000 || a.Finished || a.Next || !a.UpdatedAt.Equal(annaAt) {
		t.Fatalf("anna %+v", a)
	}
	b, _ := placeOf(got, boris.UID)
	if b.Season != 1 || b.Episode != 3 || b.PositionMs != 0 || b.Finished || !b.Next {
		t.Fatalf("boris %+v", b)
	}
	if _, ok := placeOf(got, clara.UID); ok {
		t.Fatalf("clara has a place: %+v", got)
	}

	// the next episode was started before: that position, no longer «just the next»
	e.saveAs(t, boris, Entry{Kind: "series", TMDBID: 1396, Season: 1, Episode: 3, PositionMs: 40, DurationMs: 100})
	e.saveAs(t, boris, Entry{Kind: "series", TMDBID: 1396, Season: 1, Episode: 2, PositionMs: 99, DurationMs: 100, NextSeason: 1, NextEpisode: 3})
	got, _ = e.ps.Of(ctx, []string{boris.UID}, "series", 1396)
	if b, _ := placeOf(got, boris.UID); b.Episode != 3 || b.PositionMs != 40 || b.Next || b.Finished {
		t.Fatalf("boris started next %+v", b)
	}

	// a finished movie is a finished place; the last listed episode finished too
	e.saveAs(t, anna, Entry{Kind: "movie", TMDBID: 7, PositionMs: 95, DurationMs: 100})
	if got, _ := e.ps.Of(ctx, []string{anna.UID}, "movie", 7); len(got) != 1 || !got[0].Finished || got[0].Next || got[0].Season != 0 {
		t.Fatalf("movie %+v", got)
	}
	e.saveAs(t, anna, Entry{Kind: "series", TMDBID: 9, Season: 2, Episode: 5, PositionMs: 99, DurationMs: 100, LastListed: true})
	if got, _ := e.ps.Of(ctx, []string{anna.UID}, "series", 9); len(got) != 1 || !got[0].Finished || got[0].Season != 2 || got[0].Episode != 5 {
		t.Fatalf("last listed %+v", got)
	}

	// no uids, a profile not asked about, a bad title
	if got, err := e.ps.Of(ctx, nil, "series", 1396); err != nil || len(got) != 0 {
		t.Fatalf("no uids %+v %v", got, err)
	}
	if got, _ := e.ps.Of(ctx, []string{clara.UID}, "series", 1396); len(got) != 0 {
		t.Fatalf("clara asked %+v", got)
	}
	if _, err := e.ps.Of(ctx, []string{anna.UID}, "album", 1); !errors.Is(err, ErrUnknownTitle) {
		t.Fatalf("kind: %v", err)
	}
	if _, err := e.ps.Of(ctx, []string{anna.UID}, "movie", 0); !errors.Is(err, ErrUnknownTitle) {
		t.Fatalf("id: %v", err)
	}
}

// The rows a Family's watching carried to a profile are not the profile's own
// records: Of and Recent leave them out (the Family would read its own writes
// back as a member's).
func TestOfSkipsFannedRows(t *testing.T) {
	e := newFamilyEnv(t)
	ctx := context.Background()
	since := e.now
	e.saveAs(t, boris, Entry{Kind: "series", TMDBID: 1396, Season: 1, Episode: 1, PositionMs: 10_000, DurationMs: 100_000, Title: "Series", Rating: "12+"})
	e.saveAs(t, boris, Entry{Kind: "series", TMDBID: 1396, Season: 1, Episode: 2, PositionMs: 20_000, DurationMs: 100_000, Title: "Series", Rating: "12+"})
	e.saveAs(t, boris, Entry{Kind: "movie", TMDBID: 7, PositionMs: 5_000, DurationMs: 100_000, Title: "Movie", Rating: "12+"})
	e.fan(t, boris, "series", 1396, 1, 2, "u-family")
	e.fan(t, boris, "movie", 7, 0, 0, "u-family")

	// the newest row of the title is the Family's: the own one before it is Boris's place
	got, err := e.ps.Of(ctx, []string{boris.UID}, "series", 1396)
	if err != nil || len(got) != 1 || got[0].Episode != 1 || got[0].PositionMs != 10_000 {
		t.Fatalf("series %+v %v", got, err)
	}
	// nothing but the Family's row: no place
	if got, _ := e.ps.Of(ctx, []string{boris.UID}, "movie", 7); len(got) != 0 {
		t.Fatalf("movie %+v", got)
	}
	rec, err := e.ps.Recent(ctx, []string{boris.UID}, since, 10)
	if err != nil || len(rec) != 1 || rec[0].Kind != "series" || rec[0].Episode != 1 {
		t.Fatalf("recent %+v %v", rec, err)
	}
	// every row fanned: nothing
	e.fan(t, boris, "series", 1396, 1, 1, "u-family")
	if rec, _ := e.ps.Recent(ctx, []string{boris.UID}, since, 10); len(rec) != 0 {
		t.Fatalf("all fanned %+v", rec)
	}
	if got, _ := e.ps.Of(ctx, []string{boris.UID}, "series", 1396); len(got) != 0 {
		t.Fatalf("all fanned %+v", got)
	}
}

func adoptSource(t *testing.T, e *progressEnv) {
	t.Helper()
	e.saveAs(t, anna, Entry{Kind: "series", TMDBID: 1396, Season: 1, Episode: 2, PositionMs: 43_000, DurationMs: 3_000_000,
		Source: "alpha", Voice: "Дубляж", Quality: "1080p", Title: "Series", Rating: "12+", Year: 2020, Poster: poster,
		NextSeason: 1, NextEpisode: 3})
}

// An adopted place is the adopter's own record: the position, the episode, the
// source, voice and quality and the title's snapshot copied, as of now; the
// other profile's row is not touched.
func TestAdoptFromCopiesHints(t *testing.T) {
	e := newFamilyEnv(t)
	ctx := context.Background()
	adoptSource(t, e)
	annaAt := e.now
	e.tick()
	e.tick()
	if err := e.ps.AdoptFrom(ctx, boris, anna.UID, "series", 1396); err != nil {
		t.Fatal(err)
	}
	got, last, err := e.ps.Get(ctx, boris, "series", 1396)
	if err != nil || len(got) != 1 {
		t.Fatalf("%+v %v", got, err)
	}
	g := got[0]
	if g.Season != 1 || g.Episode != 2 || g.PositionMs != 43_000 || g.DurationMs != 3_000_000 || g.Finished ||
		g.Source != "alpha" || g.Voice != "Дубляж" || g.Quality != "1080p" || !g.UpdatedAt.Equal(e.now) {
		t.Fatalf("copy %+v", g)
	}
	if last != (Last{Source: "alpha", Voice: "Дубляж", Quality: "1080p", Season: 1, Episode: 2}) {
		t.Fatalf("last %+v", last)
	}
	// the snapshot came along: «Продолжить» needs no TMDB call
	cont, err := e.ps.Continue(ctx, boris, 10)
	if err != nil || len(cont) != 1 || cont[0].Title != "Series" || cont[0].Rating != "12+" || cont[0].Year != 2020 || cont[0].Poster != poster ||
		cont[0].NextSeason != 1 || cont[0].NextEpisode != 3 {
		t.Fatalf("continue %+v %v", cont, err)
	}
	// the copy is Boris's own row, not marked as a Family's
	var via string
	if err := e.ps.DB.QueryRow(`SELECT via_family FROM online_progress WHERE user_uid=?`, boris.UID).Scan(&via); err != nil || via != "" {
		t.Fatalf("via_family %q %v", via, err)
	}
	// Anna's record is as it was
	ag, _, _ := e.ps.Get(ctx, anna, "series", 1396)
	if len(ag) != 1 || ag[0].PositionMs != 43_000 || !ag[0].UpdatedAt.Equal(annaAt) {
		t.Fatalf("anna %+v", ag)
	}
}

// Only a place that can be continued is adopted: not nothing, not a finished
// movie, not just the next episode, not one's own.
func TestAdoptFromNeedsAPlace(t *testing.T) {
	e := newFamilyEnv(t)
	ctx := context.Background()
	if err := e.ps.AdoptFrom(ctx, boris, anna.UID, "series", 1396); !errors.Is(err, ErrNoPlace) {
		t.Fatalf("none: %v", err)
	}
	e.saveAs(t, anna, Entry{Kind: "movie", TMDBID: 7, PositionMs: 95, DurationMs: 100, Title: "Movie"})
	if err := e.ps.AdoptFrom(ctx, boris, anna.UID, "movie", 7); !errors.Is(err, ErrNoPlace) {
		t.Fatalf("finished: %v", err)
	}
	e.saveAs(t, anna, Entry{Kind: "series", TMDBID: 1396, Season: 1, Episode: 2, PositionMs: 99, DurationMs: 100, Title: "Series"})
	if err := e.ps.AdoptFrom(ctx, boris, anna.UID, "series", 1396); !errors.Is(err, ErrNoPlace) {
		t.Fatalf("just the next episode: %v", err)
	}
	e.saveAs(t, anna, Entry{Kind: "series", TMDBID: 5, Season: 1, Episode: 1, PositionMs: 10, DurationMs: 100, Title: "Show"})
	if err := e.ps.AdoptFrom(ctx, anna, anna.UID, "series", 5); !errors.Is(err, ErrNoPlace) {
		t.Fatalf("one's own: %v", err)
	}
	if got, _, _ := e.ps.Get(ctx, boris, "series", 1396); len(got) != 0 {
		t.Fatalf("copied anyway %+v", got)
	}
	if err := e.ps.AdoptFrom(ctx, boris, "", "series", 5); err == nil {
		t.Fatal("no source profile")
	}
	if err := e.ps.AdoptFrom(ctx, User{}, anna.UID, "series", 5); !errors.Is(err, ErrNoProfile) {
		t.Fatalf("no profile: %v", err)
	}
}

// A place taken over does not reach the library's progress: the contract
// (v0.8.44) has the addon never mirror into PUT /progress a place it got from
// elsewhere, a family.adopt it was asked for included. The adopter's first own
// save mirrors the place anyway.
func TestAdoptFromDoesNotMirror(t *testing.T) {
	e := newFamilyEnv(t)
	ctx := context.Background()
	item := e.core.AddEpisode(1396, 1, 2)
	adoptSource(t, e)
	e.core.Saves = nil // Anna's own save mirrored; only the adoption is looked at
	e.tick()
	if err := e.ps.AdoptFrom(ctx, boris, anna.UID, "series", 1396); err != nil {
		t.Fatal(err)
	}
	if len(e.core.Saves) != 0 {
		t.Fatalf("mirrored %+v", e.core.Saves)
	}
	if p, ok := e.core.Get(boris.ID, item); ok {
		t.Fatalf("library %+v", p)
	}
	// the adoption is Boris's own record all the same
	got, _, err := e.ps.Get(ctx, boris, "series", 1396)
	if err != nil || len(got) != 1 || got[0].PositionMs != 43_000 {
		t.Fatalf("record %+v %v", got, err)
	}
}

// A place taken from a TV's offer: the source and voice are those of the ref's
// context, the quality is the ref's, the episode is the ref's; nothing reaches
// the library (the sender may be the Family).
func TestAdoptPlace(t *testing.T) {
	e := newFamilyEnv(t)
	ctx := context.Background()
	e.core.AddEpisode(1396, 1, 2)
	// the sender's row has the title's snapshot
	adoptSource(t, e)
	e.core.Saves = nil
	rc := RefContext{Kind: "series", TMDBID: 1396, Season: 1, Episode: 2, Source: "beta", Voice: "Многоголосый", File: 2, ID: "x"}
	e.tick()
	if err := e.ps.AdoptPlace(ctx, boris, "series", 1396, 1, 2, 61_000, rc, "720p"); err != nil {
		t.Fatal(err)
	}
	got, _, err := e.ps.Get(ctx, boris, "series", 1396)
	if err != nil || len(got) != 1 {
		t.Fatalf("%+v %v", got, err)
	}
	g := got[0]
	if g.Season != 1 || g.Episode != 2 || g.PositionMs != 61_000 || g.Source != "beta" || g.Voice != "Многоголосый" || g.Quality != "720p" ||
		!g.UpdatedAt.Equal(e.now) {
		t.Fatalf("place %+v", g)
	}
	cont, _ := e.ps.Continue(ctx, boris, 10)
	if len(cont) != 1 || cont[0].Title != "Series" || cont[0].Rating != "12+" {
		t.Fatalf("snapshot %+v", cont)
	}
	if len(e.core.Saves) != 0 {
		t.Fatalf("mirrored %+v", e.core.Saves)
	}

	// the episode is the ref's, whatever the call says
	rc.Episode = 4
	if err := e.ps.AdoptPlace(ctx, boris, "series", 1396, 1, 2, 5_000, rc, ""); err != nil {
		t.Fatal(err)
	}
	if got, _, _ := e.ps.Get(ctx, boris, "series", 1396); len(got) != 2 || got[0].Episode != 4 || got[0].Quality != "" {
		t.Fatalf("ref's episode %+v", got)
	}
	// a movie has no episode
	mrc := RefContext{Kind: "movie", TMDBID: 7, Voice: "Дубляж", Source: "alpha", File: 1, ID: "m"}
	if err := e.ps.AdoptPlace(ctx, boris, "movie", 7, 3, 4, 9_000, mrc, "1080p"); err != nil {
		t.Fatal(err)
	}
	if got, _, _ := e.ps.Get(ctx, boris, "movie", 7); len(got) != 1 || got[0].Season != 0 || got[0].Episode != 0 || got[0].PositionMs != 9_000 {
		t.Fatalf("movie %+v", got)
	}
	// a ref of another title, or a negative position, is refused
	if err := e.ps.AdoptPlace(ctx, boris, "series", 9999, 1, 2, 1, rc, ""); !errors.Is(err, ErrBadRef) {
		t.Fatalf("another title: %v", err)
	}
	if err := e.ps.AdoptPlace(ctx, boris, "movie", 1396, 0, 0, 1, rc, ""); !errors.Is(err, ErrBadRef) {
		t.Fatalf("another kind: %v", err)
	}
	if err := e.ps.AdoptPlace(ctx, boris, "series", 1396, 1, 2, -1, rc, ""); err == nil {
		t.Fatal("negative position")
	}
	if err := e.ps.AdoptPlace(ctx, User{}, "series", 1396, 1, 2, 1, rc, ""); !errors.Is(err, ErrNoProfile) {
		t.Fatalf("no profile: %v", err)
	}
}

// Recent: the profiles' unfinished titles since a time, one entry a title (the
// newest of whoever watched it), newest first, with the profile it is for.
func TestRecentOnePerTitleNewest(t *testing.T) {
	e := newFamilyEnv(t)
	ctx := context.Background()
	snap := func(en Entry) Entry { en.Title, en.Rating, en.Year = "T", "12+", 2020; return en }
	e.saveAs(t, anna, snap(Entry{Kind: "movie", TMDBID: 9, PositionMs: 10, DurationMs: 100})) // before since
	since := e.now.Add(30 * time.Second)
	e.saveAs(t, anna, snap(Entry{Kind: "series", TMDBID: 1396, Season: 1, Episode: 1, PositionMs: 10, DurationMs: 100}))
	e.saveAs(t, boris, snap(Entry{Kind: "series", TMDBID: 1396, Season: 1, Episode: 3, PositionMs: 20, DurationMs: 100}))
	e.saveAs(t, anna, snap(Entry{Kind: "movie", TMDBID: 7, PositionMs: 30, DurationMs: 100}))
	e.saveAs(t, boris, snap(Entry{Kind: "movie", TMDBID: 8, PositionMs: 95, DurationMs: 100})) // finished
	e.saveAs(t, clara, snap(Entry{Kind: "movie", TMDBID: 6, PositionMs: 30, DurationMs: 100})) // not asked
	// Boris finished S1E4 of a show; the next one is offered
	e.saveAs(t, boris, snap(Entry{Kind: "series", TMDBID: 5, Season: 1, Episode: 4, PositionMs: 99, DurationMs: 100, NextSeason: 1, NextEpisode: 5}))

	got, err := e.ps.Recent(ctx, []string{anna.UID, boris.UID}, since, 10)
	if err != nil {
		t.Fatal(err)
	}
	type k struct {
		uid, kind string
		id, s, e  int
	}
	var have []k
	for _, en := range got {
		have = append(have, k{en.UID, en.Kind, en.TMDBID, en.Season, en.Episode})
	}
	want := []k{{boris.UID, "series", 5, 1, 5}, {anna.UID, "movie", 7, 0, 0}, {boris.UID, "series", 1396, 1, 3}}
	if len(have) != len(want) {
		t.Fatalf("%+v", have)
	}
	for i := range want {
		if have[i] != want[i] {
			t.Fatalf("%d: %+v, want %+v (all %+v)", i, have[i], want[i], have)
		}
	}
	if got[0].Title != "T" || got[0].Rating != "12+" || !got[0].Next {
		t.Fatalf("snapshot %+v", got[0])
	}
	// the limit keeps the newest; a zero «since» bounds nothing; no profiles, none
	if got, _ := e.ps.Recent(ctx, []string{anna.UID, boris.UID}, since, 2); len(got) != 2 || got[0].TMDBID != 5 || got[1].TMDBID != 7 {
		t.Fatalf("limit %+v", got)
	}
	if got, _ := e.ps.Recent(ctx, []string{anna.UID}, time.Time{}, 10); len(got) != 3 {
		t.Fatalf("unbounded %+v", got)
	}
	if got, err := e.ps.Recent(ctx, nil, since, 10); err != nil || len(got) != 0 {
		t.Fatalf("no profiles %+v %v", got, err)
	}
}

// A title in the library is the library's family view's, not the addon's: Recent
// leaves it out (its newest row reached the library), whatever older rows of the
// title did not.
func TestRecentSkipsLibraryTitles(t *testing.T) {
	e := newFamilyEnv(t)
	ctx := context.Background()
	since := e.now
	snap := func(en Entry) Entry { en.Title, en.Rating, en.Year = "T", "12+", 2020; return en }
	e.core.AddMovie(7)
	e.core.AddEpisode(1396, 1, 2)
	e.saveAs(t, boris, snap(Entry{Kind: "series", TMDBID: 1396, Season: 1, Episode: 1, PositionMs: 10, DurationMs: 100})) // not in the library
	e.saveAs(t, boris, snap(Entry{Kind: "series", TMDBID: 1396, Season: 1, Episode: 2, PositionMs: 10, DurationMs: 100})) // in it, the newest
	e.saveAs(t, boris, snap(Entry{Kind: "movie", TMDBID: 7, PositionMs: 10, DurationMs: 100}))                            // in the library
	e.saveAs(t, anna, snap(Entry{Kind: "movie", TMDBID: 8, PositionMs: 10, DurationMs: 100}))                             // online only
	got, err := e.ps.Recent(ctx, []string{anna.UID, boris.UID}, since, 10)
	if err != nil || len(got) != 1 || got[0].TMDBID != 8 || got[0].UID != anna.UID {
		t.Fatalf("%+v %v", got, err)
	}
	// Of is not asked for library titles by the core, and answers as before
	if got, _ := e.ps.Of(ctx, []string{boris.UID}, "movie", 7); len(got) != 1 {
		t.Fatalf("of %+v", got)
	}
}
