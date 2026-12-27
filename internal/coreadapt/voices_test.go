package coreadapt_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/antresol-app/antresol-addon-online/internal/coreadapt"
	"github.com/antresol-app/antresol-addon-online/internal/online"
	"github.com/antresol-app/antresol/addonkit"
)

func TestVoices(t *testing.T) {
	var got []string
	old := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		got = append(got, r.Method+" "+r.URL.Path+" "+r.Header.Get("Authorization")+" "+string(b))
		switch {
		case old:
			http.NotFound(w, r)
		case strings.HasSuffix(r.URL.Path, "/voices/match"):
			w.Write([]byte(`{"habit":{"voice":"LostFilm","lang":"ru","dub":"multi"},"index":1}`))
		default:
			w.WriteHeader(http.StatusNoContent)
		}
	}))
	defer srv.Close()
	v := coreadapt.NewVoices(addonkit.Env{CoreURL: srv.URL, Token: "tok"})
	ctx := context.Background()
	habit, i, err := v.MatchVoice(ctx, 2, 42, []online.VoiceName{online.VoiceOf("NewStudio"), online.VoiceOf("Дубляж")})
	if err != nil || habit != "LostFilm" || i != 1 {
		t.Fatal(habit, i, err)
	}
	if err := v.VoiceWatched(ctx, online.VoiceWatched{UserID: 2, Kind: "series", TMDBID: 42, VoiceName: online.VoiceOf("Оригинал"), PlayedMs: 5}); err != nil {
		t.Fatal(err)
	}
	want := []string{
		`POST /api/addon-core/v1/voices/match Bearer tok {"tmdbId":42,"userId":2,"voices":[{"voice":"NewStudio"},{"voice":"Дубляж","lang":"ru","dub":"dub"}]}`,
		`POST /api/addon-core/v1/voices/watched Bearer tok {"userId":2,"kind":"series","tmdbId":42,"season":0,"episode":0,"voice":"Оригинал","dub":"original","byHand":false,"playedMs":5}`,
	}
	if len(got) != 2 || got[0] != want[0] || got[1] != want[1] {
		t.Fatalf("%q", got)
	}
	// an older server
	old = true
	if habit, i, err := v.MatchVoice(ctx, 2, 42, nil); habit != "" || i != -1 || !addonkit.IsNotFound(err) {
		t.Fatal(habit, i, err)
	}
}
