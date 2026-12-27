package api

import (
	"context"
	"log"
	"net/http"
	"sync"
	"time"

	"github.com/antresol-app/antresol-addon-online/internal/online"
	"github.com/antresol-app/antresol/addonkit"
)

// The voice-over of a series (online.VoiceMemory): the positions a play saves
// say how long it has gone on in its voice, which the server takes as the
// profile's habit once long enough; a new episode starts in it.

const (
	// heardLife is how long a play is followed with no save.
	heardLife = 12 * time.Hour
	maxHeard  = 1000
	// maxHabitVoices bounds the names GET /api/habit takes.
	maxHabitVoices = 100
)

type heardKey struct {
	uid                   string
	tmdb, season, episode int
}

type heardPlay struct {
	voice  string
	byHand bool
	posMs  int64
	played time.Duration
	at     time.Time
}

type heardPlays struct {
	mu  sync.Mutex
	m   map[heardKey]*heardPlay
	now func() time.Time
}

// count adds a saved position: the time played so far in this voice, false
// when nothing was added. A change of voice starts anew; a way forward longer
// than could have played since the last save is a seek.
func (h *heardPlays) count(k heardKey, voice string, byHand bool, posMs int64) (heardPlay, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	now := time.Now()
	if h.now != nil {
		now = h.now()
	}
	p := h.m[k]
	if p == nil || p.voice != voice || now.Sub(p.at) >= heardLife {
		if h.m == nil || len(h.m) >= maxHeard {
			h.m = map[heardKey]*heardPlay{}
		}
		h.m[k] = &heardPlay{voice: voice, byHand: byHand, posMs: posMs, at: now}
		return heardPlay{}, false
	}
	delta := time.Duration(posMs-p.posMs) * time.Millisecond
	added := delta > 0 && delta <= 2*min(now.Sub(p.at), 30*time.Second)+5*time.Second
	if added {
		p.played += delta
	}
	p.posMs, p.at, p.byHand = posMs, now, p.byHand || byHand
	return *p, added
}

// keepVoice tells the server how long profile u's history has played the
// episode in its voice. A save kept on a device and sent later is not counted.
func (a *API) keepVoice(ctx context.Context, u online.User, in progressRequest) {
	if in.Kind != "series" || in.Voice == "" || a.d.Online == nil || a.d.Online.Voices == nil || u.ID <= 0 ||
		(in.UpdatedAt != nil && time.Since(*in.UpdatedAt) > time.Minute) {
		return
	}
	p, ok := a.heard.count(heardKey{u.UID, in.TMDBID, in.Season, in.Episode}, in.Voice, in.ByHand, in.PositionMs)
	if !ok {
		return
	}
	err := a.d.Online.Voices.VoiceWatched(ctx, online.VoiceWatched{UserID: u.ID, Kind: in.Kind, TMDBID: in.TMDBID, Season: in.Season,
		Episode: in.Episode, VoiceName: online.VoiceOf(in.Voice), ByHand: p.byHand, Options: in.Voices, PlayedMs: p.played.Milliseconds()})
	if err != nil && !addonkit.IsNotFound(err) && ctx.Err() == nil { // 404: a server without the memory
		log.Printf("online: voice of series %d: %v", in.TMDBID, err)
	}
}

// habit: GET /api/habit?kind=series&tmdbId=N&voice=…&voice=… → {"voice"}: the one of the
// voices a source lists that the profile goes on with in the series ("": none
// of them, no habit, or a server without it), behind the gate of the title.
func (a *API) habit(w http.ResponseWriter, r *http.Request) {
	kind, id, ok := titleOf(w, r)
	if !ok {
		return
	}
	names := r.URL.Query()["voice"]
	if kind != "series" || len(names) > maxHabitVoices {
		writeErr(w, r, http.StatusBadRequest, msgBadRequest)
		return
	}
	u := userOf(r).HistoryUser()
	if _, err := a.d.Online.Gate(r.Context(), u, "series", id); err != nil {
		onlineErr(w, r, err)
		return
	}
	out := ""
	if _, i := a.d.Online.Habit(r.Context(), u.ID, id, names); i >= 0 {
		out = names[i]
	}
	addonkit.WriteJSON(w, http.StatusOK, map[string]string{"voice": out})
}
