package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/antresol-app/antresol-addon-online/internal/online"
)

// nextEnv has film 438631 in the sources good, slow (good after `slow`), dead
// (its stream is 404) and down (503); ref names the film's file in one.
func nextEnv(t *testing.T) (e *env, f *playFake, slow *atomic.Int64, ref func(source string) string) {
	t.Helper()
	f = newPlayFake(t)
	slow = new(atomic.Int64)
	file := func(u string) string {
		return `{"type":"movie","data":[{"method":"play","translate":"Дубляж","url":"` + u + `","headers":{"Referer":"https://player.example/"}}]}`
	}
	h := func(w http.ResponseWriter, r *http.Request) bool {
		src, ok := strings.CutPrefix(r.URL.Path, "/lite/")
		if !ok || src == "events" || strings.HasPrefix(src, "alpha") {
			return false
		}
		switch src {
		case "good":
			fmt.Fprint(w, file("http://cdn.example/v720/index.m3u8"))
		case "slow":
			time.Sleep(time.Duration(slow.Load()))
			fmt.Fprint(w, file("http://cdn.example/v720/index.m3u8"))
		case "dead":
			fmt.Fprint(w, file("http://cdn.example/nope.m3u8")) // 404
		default:
			w.WriteHeader(503)
		}
		return true
	}
	f.extra.Store(&h)
	e = newEnv(t, f.svc)
	ref = func(source string) string {
		lv := f.svc.Refs.Mint("/lite/"+source+"?id=1", online.RefContext{Kind: "movie", TMDBID: 438631, Source: source})
		w := e.do("GET", "/api/addons/online/x/browse?ref="+queryEscape(lv), "", admin)
		var b struct{ Files []struct{ Ref string } }
		if json.Unmarshal(w.Body.Bytes(), &b); w.Code != 200 || len(b.Files) != 1 {
			t.Fatalf("browse %s: %d %s", source, w.Code, w.Body)
		}
		return b.Files[0].Ref
	}
	return e, f, slow, ref
}

func autoBody(ref string, next ...string) string {
	b, _ := json.Marshal(next)
	return playBody(ref, `,"auto":true,"next":`+string(b))
}

func playedOf(t *testing.T, body []byte) string {
	t.Helper()
	var a struct{ Played string }
	if err := json.Unmarshal(body, &a); err != nil {
		t.Fatal(err)
	}
	return a.Played
}

// The first source plays: the others are not asked and nothing says another plays.
func TestPlay_AutoFirstPlays(t *testing.T) {
	e, _, _, ref := nextEnv(t)
	good, slow := ref("good"), ref("slow")
	if _, w := e.play(t, admin, autoBody(good, slow)); w.Code != 200 || playedOf(t, w.Body.Bytes()) != "" {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
}

// A source that refuses gives way to one that plays, in one request; it is
// then passed over at once, and still asked when picked by hand.
func TestPlay_AutoGoesOn(t *testing.T) {
	e, f, _, ref := nextEnv(t)
	dead, good := ref("dead"), ref("good")
	for i := range 2 {
		a, w := e.play(t, admin, autoBody(dead, good))
		if w.Code != 200 || playedOf(t, w.Body.Bytes()) != good || a.Session == "" {
			t.Fatalf("play %d: %d %s", i, w.Code, w.Body)
		}
		if !f.svc.Refused("movie", 438631, "dead") {
			t.Fatal("the refusal is not remembered")
		}
	}
	before := f.cdn.Load()
	if _, w := e.play(t, admin, autoBody(dead)); w.Code != 502 || f.cdn.Load() != before {
		t.Fatalf("refused lately: %d, %d requests", w.Code, f.cdn.Load()-before)
	}
	if _, w := e.play(t, admin, playBody(dead, "")); w.Code != 502 || f.cdn.Load() == before {
		t.Fatalf("by hand it is asked: %d", w.Code)
	}
}

// The ones after the first are asked together: a slow one holds nobody up, and
// a better one that answers a little later wins.
func TestPlay_AutoAsksTogether(t *testing.T) {
	e, _, wait, ref := nextEnv(t)
	dead, slow, good := ref("dead"), ref("slow"), ref("good")
	// past the caches
	body := strings.TrimSuffix(autoBody(dead, slow, good), "}") + `,"refresh":true}`
	wait.Store(int64(300 * time.Millisecond))
	if _, w := e.play(t, admin, body); w.Code != 200 || playedOf(t, w.Body.Bytes()) != slow {
		t.Fatalf("the better one, a little later: %d %s", w.Code, w.Body)
	}
	wait.Store(int64(4 * time.Second))
	began := time.Now()
	if _, w := e.play(t, admin, body); w.Code != 200 || playedOf(t, w.Body.Bytes()) != good {
		t.Fatalf("a slow one: %d %s", w.Code, w.Body)
	}
	if took := time.Since(began); took > 3*time.Second {
		t.Fatalf("the slow one was waited for: %v", took)
	}
}

// Only the same film's or episode's files take the place.
func TestPlay_AutoTakesNoOtherTitle(t *testing.T) {
	e, f, _, ref := nextEnv(t)
	dead := ref("dead")
	lv := f.svc.Refs.Mint("/lite/good?id=3", online.RefContext{Kind: "movie", TMDBID: 3, Source: "good"})
	w := e.do("GET", "/api/addons/online/x/browse?ref="+queryEscape(lv), "", admin)
	var b struct{ Files []struct{ Ref string } }
	json.Unmarshal(w.Body.Bytes(), &b)
	if _, w := e.play(t, admin, autoBody(dead, b.Files[0].Ref, "rubbish")); w.Code != 502 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
}
