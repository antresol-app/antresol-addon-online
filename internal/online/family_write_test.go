package online

import (
	"bytes"
	"context"
	"errors"
	"log"
	"os"
	"strings"
	"testing"
	"time"
)

// family is the Family profile of the fan-out tests: its members are the
// env's own profile (e.u, «Мама») and Anna.
var family = User{ID: 20, UID: "u-family", Name: "Семья"}

func newFanEnv(t *testing.T) *progressEnv {
	t.Helper()
	e := newFamilyEnv(t)
	e.core.Profiles = append(e.core.Profiles, family)
	e.core.SetFamily(family.ID, e.u, anna)
	e.ps.Targets = e.core
	return e
}

// saveIn stores en for u d after the last step.
func (e *progressEnv) saveIn(t *testing.T, d time.Duration, u User, en Entry) {
	t.Helper()
	e.now = e.now.Add(d)
	if err := e.ps.Save(context.Background(), u, en); err != nil {
		t.Fatal(err)
	}
}

// row is u's stored row of an episode (ok false: none).
func (e *progressEnv) row(t *testing.T, u User, kind string, tmdbID, season, episode int) (Entry, bool) {
	t.Helper()
	rows, err := e.ps.query(context.Background(), `WHERE user_uid=? AND kind=? AND tmdb_id=? AND season=? AND episode=?`,
		u.UID, kind, tmdbID, season, episode)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) == 0 {
		return Entry{}, false
	}
	return rows[0], true
}

// mark is u's own mark of an episode, as stored (ok false: none).
func (e *progressEnv) mark(t *testing.T, u User, kind string, tmdbID, season, episode int) (OwnMark, bool) {
	t.Helper()
	var m OwnMark
	var fin int
	var ts string
	err := e.ps.DB.QueryRow(`SELECT season, episode, position_ms, duration_ms, finished, updated_at FROM online_progress_own
	  WHERE user_uid=? AND kind=? AND tmdb_id=? AND season=? AND episode=?`, u.UID, kind, tmdbID, season, episode).
		Scan(&m.Season, &m.Episode, &m.PositionMs, &m.DurationMs, &fin, &ts)
	if err != nil {
		return OwnMark{}, false
	}
	m.Played = fin != 0
	m.UpdatedAt, _ = time.Parse(onlineTS, ts)
	return m, true
}

func (e *progressEnv) ownFor(t *testing.T, u User, kind string, tmdbID int) (OwnMark, bool) {
	t.Helper()
	m, ok, err := e.ps.OwnFor(context.Background(), u, kind, tmdbID)
	if err != nil {
		t.Fatal(err)
	}
	return m, ok
}

// What the Family watches reaches each member's online progress, tagged
// with the Family (Get names it); the library gets the Family's own save
// only, and a scan never seeds the members' carried rows into it.
func TestFamilySaveReachesMembers(t *testing.T) {
	e := newFanEnv(t)
	ctx := context.Background()
	e.core.AddMovie(7)
	e.saveAs(t, family, Entry{Kind: "movie", TMDBID: 7, PositionMs: 50_000, DurationMs: 100_000, Source: "alpha", Voice: "Дубляж",
		Title: "Фильм", Rating: "12+", Year: 2020, Poster: poster})
	for _, m := range []User{e.u, anna} {
		r, ok := e.row(t, m, "movie", 7, 0, 0)
		if !ok || r.PositionMs != 50_000 || r.ViaFamilyUID != family.UID || r.Source != "alpha" || r.Voice != "Дубляж" || r.Title != "Фильм" ||
			!r.UpdatedAt.Equal(e.now) {
			t.Fatalf("%s: %+v %v", m.Name, r, ok)
		}
		got, _, err := e.ps.Get(ctx, m, "movie", 7)
		if err != nil || len(got) != 1 || got[0].ViaFamily != "Семья" {
			t.Fatalf("%s Get: %+v %v", m.Name, got, err)
		}
	}
	if r, ok := e.row(t, boris, "movie", 7, 0, 0); ok {
		t.Fatalf("not a member, got %+v", r)
	}
	if f, ok := e.row(t, family, "movie", 7, 0, 0); !ok || f.ViaFamilyUID != "" {
		t.Fatalf("the Family's own row %+v %v", f, ok)
	}
	got, _, _ := e.ps.Get(ctx, family, "movie", 7)
	if len(got) != 1 || got[0].ViaFamily != "" {
		t.Fatalf("the Family's own row names a Family: %+v", got)
	}
	if len(e.core.Saves) != 1 || e.core.Saves[0].UserID != family.ID {
		t.Fatalf("library saves %+v", e.core.Saves)
	}
	if err := e.ps.SeedLibrary(ctx); err != nil {
		t.Fatal(err)
	}
	if len(e.core.Saves) != 1 {
		t.Fatalf("a scan seeded the carried rows: %+v", e.core.Saves)
	}
}

// The Family's writes never create, change or delete a member's own mark.
func TestFamilyNeverTouchesOwnMark(t *testing.T) {
	e := newFanEnv(t)
	e.saveAs(t, e.u, Entry{Kind: "movie", TMDBID: 7, PositionMs: 30_000, DurationMs: 100_000, Source: "alpha"})
	ownAt := e.now
	e.saveAs(t, family, Entry{Kind: "movie", TMDBID: 7, PositionMs: 50_000, DurationMs: 100_000})
	e.saveAs(t, family, Entry{Kind: "movie", TMDBID: 7, PositionMs: 60_000, DurationMs: 100_000})
	m, ok := e.ownFor(t, e.u, "movie", 7)
	if !ok || m.PositionMs != 30_000 || m.Played || !m.UpdatedAt.Equal(ownAt) {
		t.Fatalf("mama's mark %+v %v", m, ok)
	}
	// the Family finishes it: the mark is still mama's place
	e.saveAs(t, family, Entry{Kind: "movie", TMDBID: 7, PositionMs: 99_000, DurationMs: 100_000})
	if m, ok := e.ownFor(t, e.u, "movie", 7); !ok || m.PositionMs != 30_000 {
		t.Fatalf("after the Family's finish %+v %v", m, ok)
	}
	// Anna watched none of it herself: she has no mark
	if m, ok := e.mark(t, anna, "movie", 7, 0, 0); ok {
		t.Fatalf("anna got a mark %+v", m)
	}
	if _, ok := e.ownFor(t, anna, "movie", 7); ok {
		t.Fatal("anna is offered a mark")
	}
	// Anna finished movie 8 herself; the Family's write over it keeps her
	// completion as her mark
	e.saveAs(t, anna, Entry{Kind: "movie", TMDBID: 8, PositionMs: 95_000, DurationMs: 100_000})
	if _, ok := e.mark(t, anna, "movie", 8, 0, 0); ok {
		t.Fatal("anna's own completion left a mark")
	}
	e.saveAs(t, family, Entry{Kind: "movie", TMDBID: 8, PositionMs: 10_000, DurationMs: 100_000})
	if m, ok := e.ownFor(t, anna, "movie", 8); !ok || !m.Played || m.PositionMs != 95_000 {
		t.Fatalf("anna's completion as a mark %+v %v", m, ok)
	}
}

// Mama on her phone and the Family on the TV report in turn: the row is
// the last report, the mark mama's last own position.
func TestPingPongStableOnline(t *testing.T) {
	e := newFanEnv(t)
	var lastOwn int64
	for i := int64(1); i <= 6; i++ {
		u := e.u
		if i%2 == 0 {
			u = family
		}
		pos := i * 10_000
		e.saveIn(t, 5*time.Second, u, Entry{Kind: "series", TMDBID: 1396, Season: 1, Episode: 2, PositionMs: pos, DurationMs: 3_000_000})
		if u.UID == e.u.UID {
			lastOwn = pos
		}
		r, ok := e.row(t, e.u, "series", 1396, 1, 2)
		if !ok || r.PositionMs != pos {
			t.Fatalf("step %d: row %+v", i, r)
		}
		if (u.UID == family.UID) != (r.ViaFamilyUID == family.UID) {
			t.Fatalf("step %d: via %q", i, r.ViaFamilyUID)
		}
		if m, ok := e.mark(t, e.u, "series", 1396, 1, 2); !ok || m.PositionMs != lastOwn {
			t.Fatalf("step %d: mark %+v %v, want %d", i, m, ok, lastOwn)
		}
		if m, ok := e.ownFor(t, e.u, "series", 1396); ok != (u.UID == family.UID) || ok && m.PositionMs != lastOwn {
			t.Fatalf("step %d: OwnFor %+v %v", i, m, ok)
		}
	}
}

// An own save older than the Family's row (an offline queue replayed late)
// leaves the row to the Family but moves the mark when it is newer than
// the mark; one older than the mark changes nothing.
func TestStaleOwnSaveKeepsMark(t *testing.T) {
	e := newFanEnv(t)
	t0 := e.now
	e.saveIn(t, time.Minute, e.u, Entry{Kind: "movie", TMDBID: 7, PositionMs: 10_000, DurationMs: 100_000}) // t0+1m
	e.saveIn(t, 2*time.Minute, family, Entry{Kind: "movie", TMDBID: 7, PositionMs: 50_000, DurationMs: 100_000})
	// mama's phone reports t0+2m late
	e.saveIn(t, time.Minute, e.u, Entry{Kind: "movie", TMDBID: 7, PositionMs: 20_000, DurationMs: 100_000, At: t0.Add(2 * time.Minute)})
	if r, _ := e.row(t, e.u, "movie", 7, 0, 0); r.PositionMs != 50_000 || r.ViaFamilyUID != family.UID {
		t.Fatalf("row %+v", r)
	}
	m, ok := e.ownFor(t, e.u, "movie", 7)
	if !ok || m.PositionMs != 20_000 || !m.UpdatedAt.Equal(t0.Add(2*time.Minute)) {
		t.Fatalf("mark %+v %v", m, ok)
	}
	// an even older one: the mark stays
	e.saveIn(t, time.Minute, e.u, Entry{Kind: "movie", TMDBID: 7, PositionMs: 5_000, DurationMs: 100_000, At: t0.Add(30 * time.Second)})
	if m, ok := e.ownFor(t, e.u, "movie", 7); !ok || m.PositionMs != 20_000 {
		t.Fatalf("an older own save moved the mark: %+v %v", m, ok)
	}
	// a late finished report older than the Family's row: the mark stays
	// (the row is not mama's to finish)
	e.saveIn(t, time.Minute, e.u, Entry{Kind: "movie", TMDBID: 7, PositionMs: 99_000, DurationMs: 100_000, At: t0.Add(150 * time.Second)})
	if m, ok := e.ownFor(t, e.u, "movie", 7); !ok || m.PositionMs != 99_000 || !m.Played {
		t.Fatalf("a late own finish: %+v %v", m, ok)
	}
	// mama's own row wins; a report older than it writes no mark
	e.saveIn(t, time.Minute, e.u, Entry{Kind: "movie", TMDBID: 9, PositionMs: 70_000, DurationMs: 100_000})
	ownAt := e.now
	e.saveIn(t, time.Minute, e.u, Entry{Kind: "movie", TMDBID: 9, PositionMs: 1_000, DurationMs: 100_000, At: ownAt.Add(-time.Second)})
	if m, ok := e.mark(t, e.u, "movie", 9, 0, 0); !ok || m.PositionMs != 70_000 || !m.UpdatedAt.Equal(ownAt) {
		t.Fatalf("own row's mark %+v %v", m, ok)
	}
	if r, _ := e.row(t, e.u, "movie", 9, 0, 0); r.PositionMs != 70_000 {
		t.Fatalf("own row %+v", r)
	}
}

// The member's own completion that wins the row deletes the mark: the row
// is the record of it.
func TestOwnCompletionDeletesMark(t *testing.T) {
	e := newFanEnv(t)
	e.saveAs(t, e.u, Entry{Kind: "movie", TMDBID: 7, PositionMs: 30_000, DurationMs: 100_000})
	e.saveAs(t, family, Entry{Kind: "movie", TMDBID: 7, PositionMs: 50_000, DurationMs: 100_000})
	e.saveAs(t, e.u, Entry{Kind: "movie", TMDBID: 7, PositionMs: 95_000, DurationMs: 100_000})
	if m, ok := e.mark(t, e.u, "movie", 7, 0, 0); ok {
		t.Fatalf("mark left %+v", m)
	}
	if _, ok := e.ownFor(t, e.u, "movie", 7); ok {
		t.Fatal("offered after the own completion")
	}
	if r, _ := e.row(t, e.u, "movie", 7, 0, 0); !r.Finished || r.ViaFamilyUID != "" {
		t.Fatalf("row %+v", r)
	}
	// her other device reports late, from before the finish: no mark
	// comes back (the mark never goes back in time)
	e.saveIn(t, time.Minute, e.u, Entry{Kind: "movie", TMDBID: 7, PositionMs: 60_000, DurationMs: 100_000, At: e.now.Add(-30 * time.Second)})
	if m, ok := e.mark(t, e.u, "movie", 7, 0, 0); ok {
		t.Fatalf("a late own report wrote a mark %+v", m)
	}
	if r, _ := e.row(t, e.u, "movie", 7, 0, 0); !r.Finished {
		t.Fatalf("row %+v", r)
	}
}

// Mama stopped at S1E2 0:43; the Family finished E3–E5. Going back takes
// her to E2 0:43, E3–E5 are gone, her «Продолжить» resumes E2; a late
// report of the Family does not bring them back, a newer one is carried.
func TestRestoreOwnSeriesOnline(t *testing.T) {
	e := newFanEnv(t)
	ctx := context.Background()
	e.saveAs(t, e.u, Entry{Kind: "series", TMDBID: 1396, Season: 1, Episode: 2, PositionMs: 43_000, DurationMs: 3_000_000, Source: "alpha",
		Voice: "Дубляж", Title: "Сериал"})
	beforeE5 := e.now
	for ep := 3; ep <= 5; ep++ {
		e.saveAs(t, family, Entry{Kind: "series", TMDBID: 1396, Season: 1, Episode: ep, PositionMs: 2_990_000, DurationMs: 3_000_000, Source: "beta"})
	}
	m, ok := e.ownFor(t, e.u, "series", 1396)
	if !ok || m.Season != 1 || m.Episode != 2 || m.PositionMs != 43_000 {
		t.Fatalf("OwnFor %+v %v", m, ok)
	}
	e.tick()
	got, err := e.ps.RestoreOwn(ctx, e.u, "series", 1396)
	if err != nil || got.Season != 1 || got.Episode != 2 || got.PositionMs != 43_000 || got.Source != "alpha" || got.Voice != "Дубляж" {
		t.Fatalf("RestoreOwn %+v %v", got, err)
	}
	rows, _, err := e.ps.Get(ctx, e.u, "series", 1396)
	if err != nil || len(rows) != 1 || rows[0].Episode != 2 || rows[0].ViaFamilyUID != "" {
		t.Fatalf("rows %+v %v", rows, err)
	}
	cont, err := e.ps.Continue(ctx, e.u, 0)
	if err != nil || len(cont) != 1 || cont[0].Episode != 2 || cont[0].PositionMs != 43_000 {
		t.Fatalf("Continue %+v %v", cont, err)
	}
	if _, ok := e.ownFor(t, e.u, "series", 1396); ok {
		t.Fatal("the mark is offered after going back")
	}
	if _, err := e.ps.RestoreOwn(ctx, e.u, "series", 1396); !errors.Is(err, ErrNotFound) {
		t.Fatalf("second RestoreOwn: %v", err)
	}
	// Anna is untouched
	if r, ok := e.row(t, anna, "series", 1396, 1, 5); !ok || r.ViaFamilyUID != family.UID {
		t.Fatalf("anna %+v %v", r, ok)
	}
	// the Family's TV reports E5 late (as of before the restore): not
	// carried to mama again
	e.saveIn(t, time.Minute, family, Entry{Kind: "series", TMDBID: 1396, Season: 1, Episode: 5, PositionMs: 2_995_000, DurationMs: 3_000_000,
		At: beforeE5.Add(3*time.Minute + 30*time.Second)})
	if r, ok := e.row(t, e.u, "series", 1396, 1, 5); ok {
		t.Fatalf("a late report brought E5 back: %+v", r)
	}
	// a newer report of the Family is carried
	e.saveAs(t, family, Entry{Kind: "series", TMDBID: 1396, Season: 1, Episode: 6, PositionMs: 1_000, DurationMs: 3_000_000})
	if _, ok := e.row(t, e.u, "series", 1396, 1, 6); !ok {
		t.Fatal("a newer report was not carried")
	}
}

// Going back to a movie mama had finished herself brings her «watched»
// back.
func TestRestoreOwnBringsBackWatched(t *testing.T) {
	e := newFanEnv(t)
	ctx := context.Background()
	e.saveAs(t, e.u, Entry{Kind: "movie", TMDBID: 7, PositionMs: 95_000, DurationMs: 100_000})
	e.saveAs(t, family, Entry{Kind: "movie", TMDBID: 7, PositionMs: 10_000, DurationMs: 100_000})
	if r, _ := e.row(t, e.u, "movie", 7, 0, 0); r.Finished {
		t.Fatal("the Family's write kept the row finished")
	}
	e.tick()
	got, err := e.ps.RestoreOwn(ctx, e.u, "movie", 7)
	if err != nil || !got.Finished || got.PositionMs != 95_000 {
		t.Fatalf("%+v %v", got, err)
	}
	if r, _ := e.row(t, e.u, "movie", 7, 0, 0); !r.Finished || r.ViaFamilyUID != "" || !r.UpdatedAt.Equal(e.now) {
		t.Fatalf("row %+v", r)
	}
	if _, err := e.ps.RestoreOwn(ctx, anna, "movie", 7); !errors.Is(err, ErrNotFound) {
		t.Fatalf("anna has no mark: %v", err)
	}
}

// Review Focus 1: under the Family E3 ends and the player goes on to E4:
// the members get both rows with the next-episode hints, mama's mark (S1E2)
// stays.
func TestFamilyNextEpisodeFansOut(t *testing.T) {
	e := newFanEnv(t)
	ctx := context.Background()
	e.saveAs(t, e.u, Entry{Kind: "series", TMDBID: 1396, Season: 1, Episode: 2, PositionMs: 43_000, DurationMs: 3_000_000})
	e.saveAs(t, family, Entry{Kind: "series", TMDBID: 1396, Season: 1, Episode: 3, PositionMs: 2_990_000, DurationMs: 3_000_000,
		NextSeason: 1, NextEpisode: 4})
	e.saveIn(t, 10*time.Second, family, Entry{Kind: "series", TMDBID: 1396, Season: 1, Episode: 4, PositionMs: 0, DurationMs: 3_000_000})
	for _, m := range []User{e.u, anna} {
		e3, ok := e.row(t, m, "series", 1396, 1, 3)
		if !ok || !e3.Finished || e3.NextSeason != 1 || e3.NextEpisode != 4 || e3.ViaFamilyUID != family.UID {
			t.Fatalf("%s E3 %+v %v", m.Name, e3, ok)
		}
		if e4, ok := e.row(t, m, "series", 1396, 1, 4); !ok || e4.ViaFamilyUID != family.UID {
			t.Fatalf("%s E4 %+v %v", m.Name, e4, ok)
		}
	}
	if m, ok := e.ownFor(t, e.u, "series", 1396); !ok || m.Episode != 2 || m.PositionMs != 43_000 {
		t.Fatalf("mama's mark %+v %v", m, ok)
	}
	cont, err := e.ps.Continue(ctx, e.u, 0)
	if err != nil || len(cont) != 1 || cont[0].Episode != 4 {
		t.Fatalf("mama's Continue %+v %v", cont, err)
	}
}

// Review Focus 2: the core is down during the Family's save: its own row
// is stored, the fan-out is skipped and logged, the player gets no error.
func TestFamilySaveCoreDown(t *testing.T) {
	e := newFanEnv(t)
	var buf bytes.Buffer
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	e.core.TargetsFail = errors.New("core down")
	e.saveAs(t, family, Entry{Kind: "movie", TMDBID: 7, PositionMs: 50_000, DurationMs: 100_000})
	if _, ok := e.row(t, family, "movie", 7, 0, 0); !ok {
		t.Fatal("the Family's row is not stored")
	}
	if _, ok := e.row(t, e.u, "movie", 7, 0, 0); ok {
		t.Fatal("carried without targets")
	}
	if !strings.Contains(buf.String(), "core down") {
		t.Fatalf("not logged: %q", buf.String())
	}
	// the core is back: the next save is carried (the failure was not kept)
	e.core.TargetsFail = nil
	e.saveIn(t, 10*time.Second, family, Entry{Kind: "movie", TMDBID: 7, PositionMs: 60_000, DurationMs: 100_000})
	if r, ok := e.row(t, e.u, "movie", 7, 0, 0); !ok || r.PositionMs != 60_000 {
		t.Fatalf("after the core is back %+v %v", r, ok)
	}
}

// Review Focus 3: the write targets are kept 60 s by profile: a member who
// left the Family still gets its writes for at most that long.
func TestWriteTargetsCached60s(t *testing.T) {
	e := newFanEnv(t)
	e.saveIn(t, 0, family, Entry{Kind: "movie", TMDBID: 7, PositionMs: 10_000, DurationMs: 100_000})
	e.core.SetFamily(family.ID, e.u) // Anna left
	e.saveIn(t, 30*time.Second, family, Entry{Kind: "movie", TMDBID: 7, PositionMs: 20_000, DurationMs: 100_000})
	if r, _ := e.row(t, anna, "movie", 7, 0, 0); r.PositionMs != 20_000 {
		t.Fatalf("within 60 s: %+v", r)
	}
	if n := e.core.Calls(); n != 1 {
		t.Fatalf("%d calls within 60 s", n)
	}
	e.saveIn(t, 30*time.Second, family, Entry{Kind: "movie", TMDBID: 7, PositionMs: 30_000, DurationMs: 100_000})
	if r, _ := e.row(t, anna, "movie", 7, 0, 0); r.PositionMs != 20_000 {
		t.Fatalf("after 60 s Anna still gets it: %+v", r)
	}
	if r, _ := e.row(t, e.u, "movie", 7, 0, 0); r.PositionMs != 30_000 {
		t.Fatalf("mama %+v", r)
	}
	if n := e.core.Calls(); n != 2 {
		t.Fatalf("%d calls, want 2", n)
	}
}

// A profile that is not a Family asks the core once a minute at most.
func TestNonFamilyWriterNoRepeatCall(t *testing.T) {
	e := newFanEnv(t)
	for i := 0; i < 5; i++ {
		e.saveIn(t, 10*time.Second, boris, Entry{Kind: "movie", TMDBID: 7, PositionMs: int64(i+1) * 10_000, DurationMs: 100_000})
	}
	if n := e.core.Calls(); n != 1 {
		t.Fatalf("%d calls, want 1", n)
	}
	if r, ok := e.row(t, boris, "movie", 7, 0, 0); !ok || r.PositionMs != 50_000 || r.ViaFamilyUID != "" {
		t.Fatalf("%+v %v", r, ok)
	}
}

// The Family's name on a carried row is read from GET /users once in a while,
// not on every Get; a failing list is not kept.
func TestFamilyNamesAreCached(t *testing.T) {
	e := newFanEnv(t)
	ctx := context.Background()
	e.core.AddMovie(7)
	e.saveAs(t, family, Entry{Kind: "movie", TMDBID: 7, PositionMs: 50_000, DurationMs: 100_000, Title: "Фильм"})
	before := e.core.ProfileCalls()
	for i := 0; i < 3; i++ {
		got, _, err := e.ps.Get(ctx, anna, "movie", 7)
		if err != nil || len(got) != 1 || got[0].ViaFamily != "Семья" {
			t.Fatalf("Get %d: %+v %v", i, got, err)
		}
	}
	if n := e.core.ProfileCalls() - before; n != 1 {
		t.Fatalf("%d profile lists for 3 reads, want 1", n)
	}
	e.now = e.now.Add(namesTTL + time.Second)
	if got, _, _ := e.ps.Get(ctx, anna, "movie", 7); len(got) != 1 || got[0].ViaFamily != "Семья" {
		t.Fatalf("after the TTL: %+v", got)
	}
	if n := e.core.ProfileCalls() - before; n != 2 {
		t.Fatalf("%d profile lists after the TTL, want 2", n)
	}
	// a failing list gives no name and is asked again at the next read
	e.now = e.now.Add(namesTTL + time.Second)
	e.core.UsersFail = errors.New("core down")
	if got, _, _ := e.ps.Get(ctx, anna, "movie", 7); len(got) != 1 || got[0].ViaFamily != "" {
		t.Fatalf("failing list: %+v", got)
	}
	e.core.UsersFail = nil
	if got, _, _ := e.ps.Get(ctx, anna, "movie", 7); len(got) != 1 || got[0].ViaFamily != "Семья" {
		t.Fatalf("after the failure: %+v", got)
	}
}

// Taking a place over (family.adopt) never reaches the library's progress,
// from a profile (AdoptFrom) or from a TV (AdoptPlace); under the Family both
// are carried to the members, who are not mirrored.
func TestAdoptModesUnderFamily(t *testing.T) {
	e := newFanEnv(t)
	ctx := context.Background()
	e.core.AddMovie(7)
	e.saveAs(t, clara, Entry{Kind: "movie", TMDBID: 7, PositionMs: 40_000, DurationMs: 100_000, Source: "alpha"})
	saves := len(e.core.Saves)
	e.tick()
	if err := e.ps.AdoptFrom(ctx, family, clara.UID, "movie", 7); err != nil {
		t.Fatal(err)
	}
	if len(e.core.Saves) != saves {
		t.Fatalf("AdoptFrom mirrored %+v", e.core.Saves[saves:])
	}
	if r, ok := e.row(t, anna, "movie", 7, 0, 0); !ok || r.PositionMs != 40_000 || r.ViaFamilyUID != family.UID {
		t.Fatalf("anna %+v %v", r, ok)
	}
	e.tick()
	if err := e.ps.AdoptPlace(ctx, family, "movie", 7, 0, 0, 61_000, RefContext{Kind: "movie", TMDBID: 7, Source: "alpha"}, ""); err != nil {
		t.Fatal(err)
	}
	if len(e.core.Saves) != saves {
		t.Fatalf("AdoptPlace mirrored %+v", e.core.Saves[saves:])
	}
	if r, _ := e.row(t, anna, "movie", 7, 0, 0); r.PositionMs != 61_000 || r.ViaFamilyUID != family.UID {
		t.Fatalf("anna %+v", r)
	}
}

// A profile that is not a Family is kept with its empty list (the cache
// holds the empty answer, not "nothing cached").
func TestTargetsCacheKeepsEmpty(t *testing.T) {
	e := newFanEnv(t)
	ctx := context.Background()
	if ms := e.ps.targets(ctx, boris); len(ms) != 0 {
		t.Fatalf("%+v", ms)
	}
	ms, ok := e.ps.fam.get(ctx, boris.ID)
	if !ok || ms == nil || len(ms) != 0 {
		t.Fatalf("cached %+v %v", ms, ok)
	}
	e.ps.targets(ctx, boris)
	if n := e.core.Calls(); n != 1 {
		t.Fatalf("%d calls", n)
	}
}
